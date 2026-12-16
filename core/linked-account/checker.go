/*

Warpnet - Decentralized Social Network
Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
<github.com.mecdy@passmail.net>

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package linked_account

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/hashicorp/golang-lru/v2/expirable"
)

const (
	BoostyPlatform   = "boosty"
	FanslyPlatform   = "fansly"
	TelegramPlatform = "telegram"

	boostyBlogURL    = "https://api.boosty.to/v1/blog/"
	fanslyAccountURL = "https://apiv3.fansly.com/api/v1/account"
	// Only a channel has a preview page: users, bots and groups redirect away from it.
	telegramChannelURL = "https://t.me/s/"

	requestTimeout  = 10 * time.Second
	maxResponseSize = 1 << 20
	verifiedTTL     = 24 * time.Hour
	verifiedSize    = 1024
)

const (
	ErrUnknownPlatform  warpnet.WarpError = "linked account: unknown platform"
	ErrInvalidUsername  warpnet.WarpError = "linked account: invalid username"
	ErrAccountNotFound  warpnet.WarpError = "linked account: account not found"
	ErrUnexpectedStatus warpnet.WarpError = "linked account: unexpected response status"
	ErrTooManyRequests  warpnet.WarpError = "linked account: the platform asks to wait, try again later"
)

var (
	usernamePattern            = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	telegramTitlePattern       = regexp.MustCompile(`(?s)class="tgme_channel_info_header_title"[^>]*>(.*?)</div>`)
	telegramDescriptionPattern = regexp.MustCompile(`(?s)class="tgme_channel_info_description"[^>]*>(.*?)</div>`)
	htmlTagPattern             = regexp.MustCompile(`<[^>]*>`)
)

// Checker reads the name and bio of a linked account and looks for its code there.
type Checker struct {
	client             *http.Client
	boostyBlogURL      string
	fanslyAccountURL   string
	telegramChannelURL string
	verified           *expirable.LRU[string, struct{}]
}

func NewChecker() *Checker {
	return &Checker{
		client:             &http.Client{Timeout: requestTimeout},
		boostyBlogURL:      boostyBlogURL,
		fanslyAccountURL:   fanslyAccountURL,
		telegramChannelURL: telegramChannelURL,
		verified:           expirable.NewLRU[string, struct{}](verifiedSize, nil, verifiedTTL),
	}
}

// IsVerified reports whether the account's name or bio holds the code of the node.
// Only a success is cached: a user who has just added the code checks again.
func (c *Checker) IsVerified(nodeId string, account domain.LinkedAccount) (bool, error) {
	if !usernamePattern.MatchString(account.Username) {
		return false, ErrInvalidUsername
	}
	code := BuildCode(nodeId, account)
	if _, ok := c.verified.Get(code); ok {
		return true, nil
	}

	var (
		profile string
		err     error
	)
	switch account.Platform {
	case BoostyPlatform:
		profile, err = c.getBoostyProfile(account.Username)
	case FanslyPlatform:
		profile, err = c.getFanslyProfile(account.Username)
	case TelegramPlatform:
		profile, err = c.getTelegramChannel(account.Username)
	default:
		return false, ErrUnknownPlatform
	}
	if err != nil {
		return false, err
	}
	if !strings.Contains(profile, code) {
		return false, nil
	}
	c.verified.Add(code, struct{}{})
	return true, nil
}

func (c *Checker) getBoostyProfile(username string) (string, error) {
	var blog struct {
		Title       string `json:"title"`
		Description []struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		} `json:"description"`
	}
	if err := c.getJSON(c.boostyBlogURL+url.PathEscape(username), &blog); err != nil {
		return "", err
	}

	var sb strings.Builder
	sb.WriteString(blog.Title)
	sb.WriteString("\n")
	for _, block := range blog.Description {
		if block.Type != "text" || block.Content == "" {
			continue
		}
		var parts []any
		if err := json.Unmarshal([]byte(block.Content), &parts); err != nil || len(parts) == 0 {
			continue
		}
		if text, ok := parts[0].(string); ok {
			sb.WriteString(text)
		}
	}
	return sb.String(), nil
}

func (c *Checker) getFanslyProfile(username string) (string, error) {
	var accounts struct {
		Response []struct {
			Username    string `json:"username"`
			DisplayName string `json:"displayName"`
			About       string `json:"about"`
		} `json:"response"`
	}
	if err := c.getJSON(c.fanslyAccountURL+"?usernames="+url.QueryEscape(username), &accounts); err != nil {
		return "", err
	}
	for _, a := range accounts.Response {
		if strings.EqualFold(a.Username, username) {
			return a.DisplayName + "\n" + a.About, nil
		}
	}
	return "", ErrAccountNotFound
}

func (c *Checker) getTelegramChannel(username string) (string, error) {
	link := c.telegramChannelURL + url.PathEscape(username)
	body, finalURL, err := c.get(link)
	if err != nil {
		return "", err
	}
	if finalURL != link {
		return "", ErrAccountNotFound
	}

	var sb strings.Builder
	for _, pattern := range []*regexp.Regexp{telegramTitlePattern, telegramDescriptionPattern} {
		if m := pattern.FindSubmatch(body); m != nil {
			sb.WriteString(html.UnescapeString(htmlTagPattern.ReplaceAllString(string(m[1]), "")))
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

func (c *Checker) getJSON(link string, v any) error {
	body, _, err := c.get(link)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

// get returns the body and the URL it came from after redirects.
func (c *Checker) get(link string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, link, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, "", ErrAccountNotFound
	case http.StatusTooManyRequests:
		return nil, "", ErrTooManyRequests
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w: %d", ErrUnexpectedStatus, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, "", err
	}
	return body, resp.Request.URL.String(), nil
}
