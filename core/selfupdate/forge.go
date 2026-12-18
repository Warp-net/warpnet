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

package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	codebergReleaseAPI = "https://codeberg.org/api/v1/repos/Warpnet/warpnet/releases/latest"
	githubReleaseAPI   = "https://api.github.com/repos/Warp-net/warpnet/releases/latest"

	downloadTimeout = 10 * time.Minute

	maxMetadataSize = 1 << 20   // release JSON and checksum listings
	maxArchiveSize  = 128 << 20 // compressed release asset
)

// Release is a published release with the assets attached to it.
type Release struct {
	Version *semver.Version
	URL     string            // page a human downloads it from
	assets  map[string]string // asset name -> download URL
	mirrors []Release         // the same version on the other forges
}

// forges returns r and its mirrors, in the order they are downloaded from.
func (r Release) forges() []Release {
	primary := r
	primary.mirrors = nil
	return append([]Release{primary}, r.mirrors...)
}

// AssetURL returns the download URL of the named asset.
func (r Release) AssetURL(name string) (string, error) {
	url, ok := r.assets[name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrAssetNotFound, name)
	}
	return url, nil
}

type assetClient struct {
	ctx       context.Context
	client    *http.Client
	userAgent string
}

func newAssetClient(ctx context.Context, current *semver.Version) *assetClient {
	userAgent := warpnet.WarpnetName
	if current != nil {
		userAgent += "/" + current.String()
	}
	return &assetClient{
		ctx:       ctx,
		client:    &http.Client{Timeout: downloadTimeout},
		userAgent: userAgent,
	}
}

type forgeReleases struct {
	*assetClient

	apiURL string
}

func newForgeReleases(assets *assetClient, apiURL string) *forgeReleases {
	return &forgeReleases{assetClient: assets, apiURL: apiURL}
}

type forgeSources []ReleaseSource

func (f forgeSources) Latest() (Release, error) {
	var newest Release
	var lastErr error

	for _, source := range f {
		release, err := source.Latest()
		if err != nil {
			log.Debugf("selfupdate: %v", err)
			lastErr = err
			continue
		}
		switch {
		case newest.Version == nil || release.Version.GreaterThan(newest.Version):
			newest = release
		case release.Version.Equal(newest.Version):
			newest.mirrors = append(newest.mirrors, release)
		}
	}

	if newest.Version == nil {
		if lastErr == nil {
			return Release{}, ErrNoReleaseSource
		}
		return Release{}, lastErr
	}
	return newest, nil
}

func (g *forgeReleases) Latest() (Release, error) {
	body, err := g.Read(g.apiURL)
	if err != nil {
		return Release{}, err
	}

	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Release{}, fmt.Errorf("decoding release: %w", err)
	}
	if strings.TrimSpace(payload.TagName) == "" {
		return Release{}, fmt.Errorf("%w: %s", ErrNoReleaseTag, g.apiURL)
	}

	version, err := semver.NewVersion(strings.TrimSpace(payload.TagName))
	if err != nil {
		return Release{}, fmt.Errorf("parsing release tag %s: %w", payload.TagName, err)
	}

	assets := make(map[string]string, len(payload.Assets))
	for _, a := range payload.Assets {
		assets[a.Name] = a.URL
	}
	return Release{Version: version, URL: payload.HTMLURL, assets: assets}, nil
}

func (g *assetClient) Read(url string) ([]byte, error) {
	resp, err := g.get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataSize))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", url, err)
	}
	if int64(len(data)) == maxMetadataSize {
		return nil, fmt.Errorf("%w: %s", ErrTooLarge, url)
	}
	return data, nil
}

func (g *assetClient) Download(url, dstPath string) (_ string, err error) {
	resp, err := g.get(url)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	dst, err := os.Create(dstPath) //nolint:gosec // path sits next to the running executable
	if err != nil {
		return "", fmt.Errorf("creating %s: %w", dstPath, err)
	}
	defer func() {
		if closeErr := dst.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("closing %s: %w", dstPath, closeErr)
		}
	}()

	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, maxArchiveSize))
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", url, err)
	}
	if written == maxArchiveSize {
		return "", fmt.Errorf("%w: %s", ErrTooLarge, url)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (g *assetClient) get(url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(g.ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building request %s: %w", url, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", g.userAgent)

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: %s: %s", ErrUnexpectedStatus, url, resp.Status)
	}
	return resp, nil
}
