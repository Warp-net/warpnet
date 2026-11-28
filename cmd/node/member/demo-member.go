//go:build demo && !echo && !remote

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

// The public demo node: the remote node where any browser enters without a
// password and the rules of package demo apply. Built by Dockerfile.demo.
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"github.com/Warp-net/warpnet/cmd/node/member/demo"
	"github.com/Warp-net/warpnet/cmd/node/member/node"
	"github.com/Warp-net/warpnet/cmd/node/member/remote"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/member/auth"
	"github.com/Warp-net/warpnet/config"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	localstore "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/security"
	log "github.com/sirupsen/logrus"
)

func main() {
	port := config.Config().Node.Server.Port
	network := config.Config().Node.Network
	version := config.Config().Version

	lvl, err := log.ParseLevel(config.Config().Logging.Level)
	if err != nil {
		lvl = log.InfoLevel
	}
	log.SetLevel(lvl)
	if config.Config().Logging.Format == config.TextFormat {
		log.SetFormatter(&log.TextFormatter{FullTimestamp: true, TimestampFormat: time.DateTime})
	} else {
		log.SetFormatter(&log.JSONFormatter{TimestampFormat: time.DateTime})
	}
	log.SetOutput(os.Stdout)

	log.Infof("network: %s", network)

	username, password := os.Getenv("DEMO_USERNAME"), os.Getenv("DEMO_PASSWORD")
	if username == "" || password == "" {
		log.Errorln("demo: DEMO_USERNAME and DEMO_PASSWORD must be set")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	interruptChan := make(chan os.Signal, 1)
	signal.Notify(interruptChan, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

	psk, err := security.GeneratePSK(network, version)
	if err != nil {
		log.Errorf("demo: generate PSK: %v", err)
		return
	}

	// Nothing a guest does outlives the process: the account starts empty on
	// every start and signs in from DEMO_USERNAME/DEMO_PASSWORD.
	db, err := localstore.New("", localstore.DefaultOptions().WithInMemory(true))
	if err != nil {
		log.Errorf("demo: open db: %v", err)
		return
	}
	defer db.Close()

	readyChan := make(chan domain.AuthNodeInfo, 1)
	userRepo := database.NewUserRepo(db)
	authRepo := database.NewAuthRepo(db, network)
	authService := demo.NewAuth(auth.NewAuthService(ctx, authRepo, userRepo, readyChan), username, password)

	staticHandler, err := remote.NewStaticHandler()
	if err != nil {
		log.Errorf("demo: static handler load: %v", err)
		return
	}

	staticKey, err := security.LoadOrCreateNoiseStaticKey(
		filepath.Join(filepath.Dir(config.Config().Database.Path), "ws-noise.key"),
	)
	if err != nil {
		log.Errorf("demo: noise static key: %v", err)
		return
	}

	bridgeHandler := remote.NewBridgeHandler(
		func(read func() ([]byte, error), write func([]byte) error) (remote.Channel, error) {
			return security.NoiseHandshake(staticKey, read, write)
		},
		authService,
		psk,
		func() bool { return false }, // the node signs itself in; there is no sign-up form
	)

	mux := http.NewServeMux()
	mux.Handle("/ws", bridgeHandler.Handle())
	mux.Handle("/", staticHandler)
	mux.HandleFunc(demo.PathIsDemo, demo.ServeIsDemo)

	srv := &http.Server{
		Addr:              net.JoinHostPort(config.Config().Node.Server.Host, port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	defer srv.Shutdown(ctx) //nolint:errcheck
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Errorf("demo: serve http: %v", err)
		}
	}()

	if host := config.Config().Node.Server.Host; host == "" || host == "0.0.0.0" || host == "::" {
		fmt.Printf(
			"\033[1mNODE IS LISTENING ON EVERY INTERFACE, PORT %s. OPEN 'http://<this-host>:%s' IN A BROWSER \033[0m\n",
			port, port,
		)
	} else {
		fmt.Printf("\033[1mNODE IS LISTENING ON 'http://%s'. PUT THIS ADDRESS INTO A BROWSER \033[0m\n", srv.Addr)
	}
	fmt.Printf(
		"\033[1mNODE KEY FINGERPRINT: %s — THE BROWSER PINS IT ON FIRST CONNECT, COMPARE IF ASKED\033[0m\n",
		security.NoiseFingerprint(staticKey.Public),
	)

	go func() {
		if err := authService.Start(psk); err != nil {
			log.Errorf("demo: sign-in: %v", err)
			return
		}
		log.Infoln("demo: signed in, guests need no password")
	}()

	var (
		n              *node.MemberNode
		bootstrapPeers []string
	)
	defer func() {
		if n != nil {
			bridgeHandler.AttachNode(nil)
			n.Stop()
		}
	}()

	for {
		var info domain.AuthNodeInfo
		select {
		case <-ctx.Done():
			return
		case <-interruptChan:
			log.Infoln("demo node interrupted...")
			return
		case info = <-readyChan:
			log.Infoln("demo: database authentication passed")
		}

		if n == nil {
			privateKey := authService.PrivateKey()
			ownNodeId, err := warpnet.IDFromPublicKey(privateKey.Public().(ed25519.PublicKey))
			if err != nil {
				log.Errorf("demo: node ID: %v", err)
				return
			}

			networkSettings, err := database.NewSettingsRepo(db).GetNetworkSettings()
			if err != nil {
				log.Errorf("demo: network settings: %v", err)
				return
			}

			if len(networkSettings.Bootstrap) == 0 {
				networkSettings.Bootstrap = config.Config().Node.Bootstrap
			}

			infos, err := warpnet.AddrInfosFromStrings(networkSettings.Bootstrap)
			if err != nil {
				log.Errorf("demo: bootstrap infos: %v", err)
				return
			}
			bootstrapPeers = networkSettings.Bootstrap

			n, err = node.NewMemberNode(
				ctx,
				privateKey,
				psk,
				ownNodeId,
				authRepo,
				db,
				infos,
			)
			if err != nil {
				log.Errorf("demo: init node: %v", err)
				return
			}

			if err := n.Start(); err != nil {
				log.Errorf("demo: start node: %v", err)
				return
			}

			bridgeHandler.AttachNode(demo.NewNode(n))
		}

		ni := n.NodeInfo()
		info.ID = ni.ID.String()
		info.Network = network
		info.Addresses = ni.Addresses
		info.BootstrapPeers = bootstrapPeers
		readyChan <- info
	}
}
