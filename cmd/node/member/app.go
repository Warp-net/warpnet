package main

import (
	"context"
	"crypto/ed25519"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/cmd/node/member/auth"
	member "github.com/Warp-net/warpnet/cmd/node/member/node"
	"github.com/Warp-net/warpnet/cmd/node/member/notifications"
	"github.com/Warp-net/warpnet/config"
	"github.com/Warp-net/warpnet/core/selfupdate"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	jsoniter "github.com/json-iterator/go"
	log "github.com/sirupsen/logrus"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type AppStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
	Get(key local_store.DatabaseKey) ([]byte, error)
	GetExpiration(key local_store.DatabaseKey) (uint64, error)
	GetSize(key local_store.DatabaseKey) (int64, error)
	Sync() error
	IsClosed() bool
	InnerDB() *local_store.WarpDB
	SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error
	Set(key local_store.DatabaseKey, value []byte) error
	Delete(key local_store.DatabaseKey) error
	Path() string
	Stats() map[string]string
	IsFirstRun() bool
	Export(w io.Writer) error
	Import(archivePath string) error
	Erase() error
	Close()
}

type AppAuthServicer interface {
	AuthLogin(message event.LoginEvent, psk security.PSK) (authInfo event.LoginResponse, err error)
	AuthLogout()
	Reset()
	IsAuthenticated() bool
	PrivateKey() ed25519.PrivateKey
	Storage() auth.AuthPersistencyLayer
}

type NodeServer interface {
	SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
	Stop()
	Start() error
}

type NodeUpdater interface {
	Run(shutdownF func())
	GetPendingUpdate() (currentVersion, newVersion, releaseURL string)
	IsInstallable() bool
	AnswerUpdate(isAllowed bool) error
	Close()
}

type OSNotifier interface {
	Show(id, title, body, link string) error
	Close()
}

type App struct {
	ctx       context.Context
	auth      AppAuthServicer
	node      NodeServer
	db        AppStorer
	psk       security.PSK
	readyChan chan domain.AuthNodeInfo
	updater   NodeUpdater
	mx        *sync.RWMutex

	bootstrapPeers []string

	// deepLink: latest pending warpnet:// payload for the frontend. Guarded by mx.
	deepLink string

	notifier OSNotifier
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{}
}

func (a *App) IsFirstRun() bool {
	if a == nil || a.mx == nil {
		return false
	}
	a.mx.RLock()
	defer a.mx.RUnlock()
	if a.db == nil {
		return false
	}
	return a.db.IsFirstRun()
}

// Network returns the node's active network.
func (a *App) Network() string {
	return config.Config().Node.Network
}

const (
	mainNetwork = "warpnet"
	testNetwork = "testnet"
)

var errUnknownNetwork = errors.New("unknown network")

// SelectNetwork relaunches the app on the chosen network. After the first
// login the choice sticks by itself: config picks the network that already
// has a database.
// TODO remove
func (a *App) SelectNetwork(network string) error {
	if network != mainNetwork && network != testNetwork {
		return fmt.Errorf("%w: %s", errUnknownNetwork, network)
	}
	// context.Background: the child must outlive this process.
	//#nosec
	cmd := exec.CommandContext(context.Background(), os.Args[0], os.Args[1:]...)
	cmd.Env = append(os.Environ(), "NODE_NETWORK="+network)
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0) // release the single-instance lock before the child claims it
	return nil
}

var errAppNotReady = errors.New("app is not ready")

var dataArchiveFilter = []wailsruntime.FileFilter{{DisplayName: "Warpnet data (*.zip)", Pattern: "*.zip"}}

func (a *App) DataLocation() string {
	if a == nil || a.mx == nil {
		return ""
	}
	a.mx.RLock()
	defer a.mx.RUnlock()
	if a.db == nil {
		return ""
	}
	return a.db.Path()
}

func (a *App) ExportData() (string, error) {
	if a == nil || a.mx == nil || a.ctx == nil {
		return "", errAppNotReady
	}
	a.mx.RLock()
	db := a.db
	a.mx.RUnlock()
	if db == nil {
		return "", errAppNotReady
	}
	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		DefaultFilename: "warpnet-data-" + time.Now().Format(time.DateOnly) + ".zip",
		Filters:         dataArchiveFilter,
	})
	if err != nil || path == "" {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //#nosec
	if err != nil {
		return "", err
	}
	if err := db.Export(f); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	return path, f.Close()
}

func (a *App) ImportData() error {
	if a == nil || a.mx == nil || a.ctx == nil || a.db == nil {
		return errAppNotReady
	}
	path, err := wailsruntime.OpenFileDialog(a.ctx, wailsruntime.OpenDialogOptions{Filters: dataArchiveFilter})
	if err != nil || path == "" {
		return err
	}
	a.shutdown()
	if err := a.db.Import(path); err != nil {
		log.Errorf("app: import data: %v", err)
		_, _ = wailsruntime.MessageDialog(a.ctx, wailsruntime.MessageDialogOptions{
			Type:    wailsruntime.ErrorDialog,
			Title:   "Import failed",
			Message: err.Error(),
		})
	}
	//#nosec
	cmd := exec.CommandContext(context.Background(), os.Args[0], os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

func (a *App) DeleteData() error {
	if a == nil || a.mx == nil || a.ctx == nil || a.db == nil {
		return errAppNotReady
	}
	a.shutdown()
	if err := a.db.Erase(); err != nil {
		log.Errorf("app: delete data: %v", err)
		_, _ = wailsruntime.MessageDialog(a.ctx, wailsruntime.MessageDialogOptions{
			Type:    wailsruntime.ErrorDialog,
			Title:   "Deleting data failed",
			Message: err.Error(),
		})
	}
	//#nosec
	cmd := exec.CommandContext(context.Background(), os.Args[0], os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

// SetPendingDeepLink stashes a warpnet:// payload for the frontend. Pre-startup safe (a.mx may be nil).
func (a *App) SetPendingDeepLink(raw string) {
	if a == nil {
		return
	}
	if a.mx == nil {
		a.deepLink = raw
		return
	}
	a.mx.Lock()
	a.deepLink = raw
	a.mx.Unlock()
}

func (a *App) ConsumePendingDeepLink() string {
	if a == nil || a.mx == nil {
		return ""
	}
	a.mx.Lock()
	defer a.mx.Unlock()
	raw := a.deepLink
	a.deepLink = ""
	return raw
}

func (a *App) NotifyDeepLink(raw string) {
	if a == nil || raw == "" {
		return
	}
	a.SetPendingDeepLink(raw)
	if a.ctx == nil {
		return
	}
	wailsruntime.WindowUnminimise(a.ctx)
	wailsruntime.WindowShow(a.ctx)
	wailsruntime.EventsEmit(a.ctx, "deeplink:open")
}

// ShowNotification raises an OS notification. The frontend calls it for a
// message or reply that arrives while the window is out of sight; link is
// the route a click on it opens.
func (a *App) ShowNotification(id, title, body, link string) error {
	if a == nil || a.mx == nil {
		return nil
	}
	a.mx.RLock()
	notifier := a.notifier
	a.mx.RUnlock()
	if notifier == nil {
		return nil
	}
	return notifier.Show(id, title, body, link)
}

func (a *App) startup(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("app: startup panic: %v", r)
		}
	}()
	a.ctx = ctx
	a.mx = new(sync.RWMutex)
	version := config.Config().Version
	network := config.Config().Node.Network

	db, err := local_store.New(config.Config().Database.Path, local_store.DefaultOptions())
	if err != nil {
		log.Errorf("failed to init db: %v \n", err)
		return
	}

	authRepo := database.NewAuthRepo(db, network)
	userRepo := database.NewUserRepo(db)
	a.db = db
	a.readyChan = make(chan domain.AuthNodeInfo, 1)
	a.auth = auth.NewAuthService(ctx, authRepo, userRepo, a.readyChan)

	psk, err := security.GeneratePSK(network, version)
	if err != nil {
		log.Errorf("failed to generate PSK: %v", err)
		return
	}
	a.psk = psk
	go a.serveLogins(network, a.startMemberNode)
	a.startSelfUpdate(version)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("app: notifications panic: %v", r)
			}
		}()
		notifier, err := notifications.New(ctx)
		if err != nil {
			log.Warnf("app: OS notifications are off: %v", err)
			return
		}
		a.mx.Lock()
		a.notifier = notifier
		a.mx.Unlock()
	}()
}

func (a *App) startSelfUpdate(version *semver.Version) {
	if !config.Config().Node.IsSelfUpdate {
		return
	}
	if os.Getenv("SNAP") != "" {
		log.Infoln("app: snap package, self-update is disabled")
		return
	}

	a.updater = selfupdate.NewSelfUpdater(a.ctx, version, selfupdate.MemberArtifact(), true)
	a.updater.Run(a.shutdown)
}

func (a *App) shutdown() {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("app: shutdown panic: %v", r)
		}
	}()

	log.Infoln("app: shutting down...")

	a.mx.Lock()
	node := a.node
	a.node = nil
	notifier := a.notifier
	a.notifier = nil
	a.mx.Unlock()

	if node != nil {
		node.Stop() // close node first
	}
	a.auth.AuthLogout()
	if notifier != nil {
		notifier.Close()
	}
}

// serveLogins answers the login handshake for as long as the app lives: logout
// stops the node and closes the database, so the next login raises a new one.
// startNode is a parameter so a test can stand in for libp2p.
func (a *App) serveLogins(network string, startNode func() (NodeServer, error)) {
	for {
		select {
		case <-a.ctx.Done():
			log.Infoln("interrupted...")
			return
		case info, ok := <-a.readyChan: // wait DB auth
			if !ok { // the app is closing
				return
			}
			log.Infoln("database authentication passed")

			node, err := startNode()
			if err != nil {
				log.Errorf("failed to start member node: %v \n", err)
				continue
			}

			// attach only a node that really started: a dead one panics in Call
			a.mx.Lock()
			a.node = node
			a.mx.Unlock()

			// report to auth handler - Node set up and running
			nodeInfo := node.NodeInfo()
			info.ID = nodeInfo.ID.String()
			info.Network = network
			info.Addresses = nodeInfo.Addresses
			info.BootstrapPeers = a.bootstrapPeers
			a.readyChan <- info
		}
	}
}

func (a *App) startMemberNode() (NodeServer, error) {
	ownNodeId, err := warpnet.IDFromPublicKey(a.auth.PrivateKey().Public().(ed25519.PublicKey))
	if err != nil {
		return nil, fmt.Errorf("current node ID: %w", err)
	}

	networkSettings, err := database.NewSettingsRepo(a.db).GetNetworkSettings()
	if err != nil {
		return nil, fmt.Errorf("network settings: %w", err)
	}

	if len(networkSettings.Bootstrap) == 0 {
		networkSettings.Bootstrap = config.Config().Node.Bootstrap
	}

	infos, err := warpnet.AddrInfosFromStrings(networkSettings.Bootstrap)
	if err != nil {
		return nil, fmt.Errorf("bootstrap nodes infos: %w", err)
	}
	a.bootstrapPeers = networkSettings.Bootstrap

	node, err := member.NewMemberNode(
		a.ctx,
		a.auth.PrivateKey(),
		a.psk,
		ownNodeId,
		a.auth.Storage(),
		a.db,
		infos,
	)
	if err != nil {
		return nil, err
	}
	if err := node.Start(); err != nil {
		return nil, err
	}
	return node, nil
}

type AppMessage struct {
	Body      stdjson.RawMessage `json:"body"`
	MessageId string             `json:"message_id"`
	NodeId    string             `json:"node_id"`
	Path      string             `json:"path"`
	Timestamp string             `json:"timestamp,omitempty"`
	Version   string             `json:"version"`
	Signature string             `json:"signature"`
}

// Call calls a JS/Go mapped method
func (a *App) Call(request AppMessage) (response AppMessage) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("app: call panic: %v", r)
		}
	}()
	if a == nil || a.auth == nil {
		log.Errorln("app not initialized")
		response.Body = newErrorResp("internal app not ready")
		return response
	}

	response.MessageId = request.MessageId
	response.Path = request.Path
	response.Timestamp = time.Now().String()
	response.Version = "0.0.0"

	if request.MessageId == "" {
		log.Errorln("message id is empty")
		response.Body = newErrorResp("message id is empty")
		return response
	}
	if request.Body == nil {
		log.Errorln("message body is empty")
		response.Body = newErrorResp("message body is empty")
		return response
	}

	switch request.Path {
	case event.PRIVATE_POST_LOGIN:
		if a.auth.IsAuthenticated() {
			response.Body = newErrorResp("already authenticated")
			return response
		}
		var ev event.LoginEvent
		err := json.Unmarshal(request.Body, &ev)
		if err != nil {
			log.Errorf("message body as login event: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}

		var loginResp event.LoginResponse
		loginResp, err = a.auth.AuthLogin(ev, a.psk)
		if err != nil {
			log.Errorf("auth: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}

		bt, err := json.Marshal(loginResp)
		if err != nil {
			log.Errorf("login resp marshal: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}
		response.Body = bt
	case event.PRIVATE_POST_LOGOUT:
		a.shutdown()
		a.auth.Reset() // the next login raises a new node
		response.Body = []byte(`["logged_out"]`)
		return response
	case event.PRIVATE_GET_UPDATE:
		var pending event.UpdateResponse
		if a.updater != nil {
			pending.CurrentVersion, pending.NewVersion, pending.ReleaseURL = a.updater.GetPendingUpdate()
			pending.IsInstallable = a.updater.IsInstallable()
		}
		bt, err := json.Marshal(pending)
		if err != nil {
			log.Errorf("pending update marshal: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}
		response.Body = bt
	case event.PRIVATE_POST_UPDATE:
		var ev event.UpdateEvent
		if err := json.Unmarshal(request.Body, &ev); err != nil {
			log.Errorf("message body as update event: %v %s \n", err, request.Body)
			response.Body = newErrorResp(err.Error())
			return response
		}
		if a.updater == nil {
			log.Errorln("app: self-update is disabled")
			response.Body = newErrorResp("self-update is disabled on this node")
			return response
		}
		if err := a.updater.AnswerUpdate(ev.IsAllowed); err != nil {
			log.Errorf("update answer: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}
		response.Body = []byte(event.Accepted)
		return response
	default:
		a.mx.RLock()
		node := a.node
		if node == nil {
			a.mx.RUnlock()
			log.Errorf("app: node is not attached, event: %s %s", request.Path, string(request.Body))
			response.Body = newErrorResp("not attached server node")
			return response
		}
		a.mx.RUnlock()

		if request.Path == "" {
			log.Errorln("message destination is empty")
			response.Body = newErrorResp("response destination is empty")
			return response
		}

		ownNodeId := node.NodeInfo().ID
		nodeId := ownNodeId.String()
		response.NodeId = nodeId
		ts, _ := time.Parse(time.RFC3339, request.Timestamp)
		if ts.IsZero() {
			ts = time.Now()
		}
		body := jsoniter.RawMessage(request.Body)
		msg := event.Message{
			Body:        body,
			MessageId:   request.MessageId,
			NodeId:      request.NodeId,
			Destination: request.Path,
			Timestamp:   ts.UTC(),
			Version:     request.Version,
		}
		msg.Signature = security.Sign(a.auth.PrivateKey(), msg.SigningBytes())

		respData, err := node.SelfStream(
			ownNodeId, ownNodeId,
			stream.WarpRoute(request.Path),
			msg,
		)
		if err != nil {
			log.Errorf("send stream: %v \n", err)
			response.Body = newErrorResp(err.Error())
			return response
		}
		response.Body = respData
	}
	if response.Body == nil {
		log.Errorln("response body is empty")
		response.Body = newErrorResp("response body is empty")
		return response
	}
	return response
}

func newErrorResp(msg string) stdjson.RawMessage {
	errResp := event.ResponseError{
		Code:    http.StatusInternalServerError,
		Message: msg,
	}

	bt, _ := json.Marshal(errResp)
	return bt
}

// setLinuxDesktopIcon writes the PNG referenced by Icon=warpnet (the .desktop file is owned by deeplink.Register).
func setLinuxDesktopIcon(iconData []byte) {
	if runtime.GOOS != "linux" {
		return
	}
	if os.Getenv("SNAP") != "" { // snap package
		return
	}

	currentUser, err := user.Current()
	if err != nil {
		panic(err)
	}
	homeDir := currentUser.HomeDir

	iconDir := filepath.Join(homeDir, ".local", "share", "icons", "hicolor", "512x512", "apps")

	//#nosec
	_ = os.MkdirAll(iconDir, 0755)

	iconPath := filepath.Join(iconDir, "warpnet.png")
	//#nosec
	if err := os.WriteFile(iconPath, iconData, 0644); err != nil {
		log.Fatalf("setting icon: write icon file fail: %v", err)
	}
}
