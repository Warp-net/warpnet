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

package handler

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

// SettingsStorer is the narrow surface the notification-settings handlers need.
type SettingsStorer interface {
	GetNotificationSettings(userId string) (domain.NotificationSettings, error)
	SetNotificationSettings(userId string, s domain.NotificationSettings) error
}

// GatewaySettingsStorer is the narrow surface the gateway-settings handlers need.
type GatewaySettingsStorer interface {
	GetGatewaySettings() (domain.GatewaySettings, error)
	SetGatewaySettings(s domain.GatewaySettings) error
}

type SponsoredSettingsStorer interface {
	GetSponsoredSettings() (domain.SponsoredSettings, error)
	SetSponsoredSettings(s domain.SponsoredSettings) error
}

type RateLimitSettingsStorer interface {
	GetRateLimitSettings() (domain.RateLimitSettings, error)
	SetRateLimitSettings(s domain.RateLimitSettings) error
}

type NetworkSettingsStorer interface {
	GetNetworkSettings() (domain.NetworkSettings, error)
	SetNetworkSettings(s domain.NetworkSettings) error
}

type WalletSettingsStorer interface {
	GetWalletSettings() (domain.WalletSettings, error)
	SetWalletSettings(s domain.WalletSettings) error
}

type MeshtasticSettingsStorer interface {
	GetMeshtasticSettings() (domain.MeshtasticSettings, error)
	SetMeshtasticSettings(s domain.MeshtasticSettings) error
}

type WalletEnabler interface {
	IsEnabled() bool
	Enable()
}

// SettingsAuthStorer resolves the local node owner.
type SettingsAuthStorer interface {
	GetOwner() domain.Owner
}

func StreamGetNotificationSettingsHandler(
	repo SettingsStorer,
	authRepo SettingsAuthStorer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		owner := authRepo.GetOwner()
		settings, err := repo.GetNotificationSettings(owner.UserId)
		if err != nil {
			return nil, err
		}
		return event.GetNotificationSettingsResponse(settings), nil
	}
}

func StreamUpdateNotificationSettingsHandler(
	repo SettingsStorer,
	authRepo SettingsAuthStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateNotificationSettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		owner := authRepo.GetOwner()
		if owner.UserId == "" {
			return nil, warpnet.WarpError("update notification settings: empty owner")
		}
		if err := repo.SetNotificationSettings(owner.UserId, *ev); err != nil {
			return nil, err
		}
		return event.GetNotificationSettingsResponse(*ev), nil
	}
}

func StreamGetGatewaySettingsHandler(
	repo GatewaySettingsStorer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetGatewaySettings()
		if err != nil {
			return nil, err
		}
		if settings.NodeID == "" {
			settings.NodeID = bridge.DefaultGatewayNodeID
		}
		return event.GetGatewaySettingsResponse(settings), nil
	}
}

func StreamUpdateGatewaySettingsHandler(
	repo GatewaySettingsStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateGatewaySettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.NodeID == "" {
			ev.NodeID = bridge.DefaultGatewayNodeID
		}
		if err := repo.SetGatewaySettings(*ev); err != nil {
			return nil, err
		}
		return event.GetGatewaySettingsResponse(*ev), nil
	}
}

func StreamGetSponsoredSettingsHandler(
	repo SponsoredSettingsStorer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetSponsoredSettings()
		if err != nil {
			return nil, err
		}
		return event.GetSponsoredSettingsResponse(settings), nil
	}
}

func StreamUpdateSponsoredSettingsHandler(
	repo SponsoredSettingsStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateSponsoredSettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		current, err := repo.GetSponsoredSettings()
		if err != nil {
			return nil, err
		}
		settings := current
		if ev.MinStakeTRX != current.MinStakeTRX {
			now := time.Now()
			settings = domain.SponsoredSettings{
				MinStakeTRX:         ev.MinStakeTRX,
				PreviousMinStakeTRX: current.ClaimMinStakeTRX(now),
				ChangedAt:           now,
			}
		}
		if err := repo.SetSponsoredSettings(settings); err != nil {
			return nil, err
		}
		return event.GetSponsoredSettingsResponse(settings), nil
	}
}

func StreamGetRateLimitSettingsHandler(
	repo RateLimitSettingsStorer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetRateLimitSettings()
		if err != nil {
			return nil, err
		}
		return ratelimit.ApplyDefaults(settings), nil
	}
}

func StreamUpdateRateLimitSettingsHandler(
	repo RateLimitSettingsStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[domain.RateLimitSettings]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		settings := ratelimit.ApplyDefaults(*ev)
		if settings.NetworkLowWater >= settings.NetworkHighWater {
			return nil, warpnet.WarpError("update rate limit settings: network low water must be below high water")
		}
		if err := repo.SetRateLimitSettings(settings); err != nil {
			return nil, err
		}
		return settings, nil
	}
}

func StreamGetNetworkSettingsHandler(
	repo NetworkSettingsStorer,
	defaults domain.NetworkSettings,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetNetworkSettings()
		if err != nil {
			return nil, err
		}
		if settings.HostV4 == "" {
			settings.HostV4 = defaults.HostV4
		}
		if settings.HostV6 == "" {
			settings.HostV6 = defaults.HostV6
		}
		if settings.Port == "" {
			settings.Port = defaults.Port
		}
		if len(settings.Bootstrap) == 0 {
			settings.Bootstrap = defaults.Bootstrap
		}
		return event.GetNetworkSettingsResponse(settings), nil
	}
}

func StreamUpdateNetworkSettingsHandler(
	repo NetworkSettingsStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateNetworkSettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ip := net.ParseIP(ev.HostV4); ev.HostV4 != "" && (ip == nil || ip.To4() == nil) {
			return nil, warpnet.WarpError("update network settings: invalid IPv4 host")
		}
		if ip := net.ParseIP(ev.HostV6); ev.HostV6 != "" && (ip == nil || ip.To4() != nil) {
			return nil, warpnet.WarpError("update network settings: invalid IPv6 host")
		}
		if port, err := strconv.Atoi(ev.Port); ev.Port != "" && (err != nil || port < 1 || port > 65535) {
			return nil, warpnet.WarpError("update network settings: port must be between 1 and 65535")
		}
		for _, addr := range ev.Bootstrap {
			if _, err := warpnet.AddrInfoFromString(addr); err != nil {
				return nil, warpnet.WarpError("update network settings: invalid bootstrap peer " + addr)
			}
		}
		if err := repo.SetNetworkSettings(*ev); err != nil {
			return nil, err
		}
		return event.GetNetworkSettingsResponse(*ev), nil
	}
}

func StreamGetWalletSettingsHandler(
	repo WalletSettingsStorer,
	defaults domain.WalletSettings,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetWalletSettings()
		if err != nil {
			return nil, err
		}
		if settings.Endpoint == "" {
			settings.Endpoint = defaults.Endpoint
		}
		if settings.BinaryPath == "" {
			settings.BinaryPath = defaults.BinaryPath
		}
		return event.GetWalletSettingsResponse(settings), nil
	}
}

func StreamUpdateWalletSettingsHandler(
	repo WalletSettingsStorer,
	engine WalletEnabler,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateWalletSettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if u, err := url.Parse(ev.Endpoint); ev.Endpoint != "" && (err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https")) {
			return nil, warpnet.WarpError("update wallet settings: endpoint must be an http(s) URL")
		}
		ev.Enabled = ev.Enabled || engine.IsEnabled()
		if err := repo.SetWalletSettings(*ev); err != nil {
			return nil, err
		}
		if ev.Enabled {
			engine.Enable()
		}
		return event.GetWalletSettingsResponse(*ev), nil
	}
}

func StreamGetMeshtasticSettingsHandler(
	repo MeshtasticSettingsStorer,
	defaults domain.MeshtasticSettings,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		settings, err := repo.GetMeshtasticSettings()
		if err != nil {
			return nil, err
		}
		if settings.Device == "" {
			settings.Device = defaults.Device
		}
		if settings.Channel == 0 {
			settings.Channel = defaults.Channel
		}
		return event.GetMeshtasticSettingsResponse(settings), nil
	}
}

func StreamUpdateMeshtasticSettingsHandler(
	repo MeshtasticSettingsStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UpdateMeshtasticSettingsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		ev.Device = strings.TrimSpace(ev.Device)
		if addr, isTCP := strings.CutPrefix(ev.Device, "tcp://"); isTCP && strings.TrimSpace(addr) == "" {
			return nil, warpnet.WarpError("update meshtastic settings: tcp:// needs a host")
		}
		if ev.Channel > 7 {
			return nil, warpnet.WarpError("update meshtastic settings: channel must be between 1 and 7")
		}
		if err := repo.SetMeshtasticSettings(*ev); err != nil {
			return nil, err
		}
		return event.GetMeshtasticSettingsResponse(*ev), nil
	}
}
