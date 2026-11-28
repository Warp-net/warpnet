//go:build !echo && remote && demo

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The public demo node: remote-member.go plus this file, built by Dockerfile.demo.
package main

import (
	"net/http"

	"github.com/Warp-net/warpnet/cmd/node/member/demo"
	"github.com/Warp-net/warpnet/cmd/node/member/remote"
	"github.com/Warp-net/warpnet/security"
	log "github.com/sirupsen/logrus"
)

func init() {
	variant = func(mux *http.ServeMux, bridge *remote.BridgeHandler, auth remote.Authenticator, psk security.PSK) {
		d := demo.NewFromEnv()
		if d == nil {
			log.Warnln("demo: DEMO_USERNAME and DEMO_PASSWORD are not set, running as a plain remote node")
			return
		}
		bridge.SetGate(d)
		mux.HandleFunc(demo.PathIsDemo, demo.ServeIsDemo)
		go d.Start(auth, psk)
	}
}
