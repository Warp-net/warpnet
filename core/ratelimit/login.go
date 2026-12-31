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

package ratelimit

import (
	"net/netip"
	"time"

	lru "github.com/hashicorp/golang-lru/v2/expirable"
)

const (
	loginFailuresLimit = 10
	loginFailuresSize  = 4096
	loginFailuresTTL   = time.Minute
	ipv6SubnetBits     = 64
)

// LoginLimiter counts failed logins per IPv4 address or IPv6 subnet.
type LoginLimiter struct {
	failures *lru.LRU[string, int]
}

func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{failures: lru.NewLRU[string, int](loginFailuresSize, nil, loginFailuresTTL)}
}

func (l *LoginLimiter) IsAllowed(remoteAddr string) bool {
	failures, _ := l.failures.Get(l.parseSubnet(remoteAddr))
	return failures < loginFailuresLimit
}

func (l *LoginLimiter) AddFailure(remoteAddr string) {
	subnet := l.parseSubnet(remoteAddr)
	failures, _ := l.failures.Get(subnet)
	l.failures.Add(subnet, failures+1)
}

func (l *LoginLimiter) parseSubnet(remoteAddr string) string {
	addrPort, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	addr := addrPort.Addr().Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	subnet, err := addr.Prefix(ipv6SubnetBits)
	if err != nil {
		return remoteAddr
	}
	return subnet.String()
}
