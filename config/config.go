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

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	root "github.com/Warp-net/warpnet"
	"github.com/Warp-net/warpnet/core/warpnet"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const (
	testnetNetwork = "testnet"
	mainnetNetwork = "warpnet"
)

const noticeTemplate = " %s version %s. Copyright (C) <%s> <%s>. This program comes with ABSOLUTELY NO WARRANTY; This is free software, and you are welcome to redistribute it under certain conditions.\n\n\n"

var warpnetBootstrapNodes = []string{
	"/ip4/207.154.221.44/tcp/4001/p2p/12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4001/p2p/12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j",
	"/ip4/207.154.221.44/tcp/4002/p2p/12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4002/p2p/12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU",
	"/ip4/207.154.221.44/tcp/4003/p2p/12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4003/p2p/12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ",
}

var testnetBootstrapNodes = []string{
	"/ip4/207.154.221.44/tcp/4011/p2p/12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4011/p2p/12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j",
	"/ip4/207.154.221.44/tcp/4022/p2p/12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4022/p2p/12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU",
	"/ip4/207.154.221.44/tcp/4033/p2p/12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ",
	"/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/4033/p2p/12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ",
}

var configSingleton config

func init() {
	pflag.String("node.host.v4", "0.0.0.0", "Node host IPv4")
	pflag.String("node.host.v6", "::", "Node host IPv6")
	pflag.String("node.port", "4001", "Node port")
	pflag.String("node.seed", "", "Node seed for deterministic ID generation")
	pflag.String("node.network", "warpnet", "Private network. Use 'testnet' for testing env")
	pflag.String("node.bootstrap", "", "Bootstrap nodes multiaddr list, comma separated")
	pflag.Bool("node.print-psk", false, "Print current node PSK")
	pflag.Bool("node.self-update", true, "Replace the node binary with the latest GitHub release. A member node asks before it does")
	pflag.String("node.meshrelay.device", "", "Meshtastic board for NAT hole punching over a radio mesh: serial port or tcp://host[:port]. Empty disables it")
	pflag.Uint32("node.meshrelay.channel", 1, "Index of the Warpnet channel on the Meshtastic board")
	pflag.Int("node.mainline.port", 0, "UDP port of the BitTorrent Mainline DHT client in relay-free builds. 0 takes the node port")
	pflag.String("node.mainline.bootstrap", "", "Mainline DHT bootstrap nodes, host:port comma separated. Empty uses the public BitTorrent routers")
	pflag.String("node.mainline.trace", "", "CSV file for Mainline connection traces. Empty logs only")

	pflag.String("node.server.host", "0.0.0.0", "Dashboard HTTP/WS bind address. Set '127.0.0.1' to serve the dashboard to this host only")
	pflag.String("node.server.port", "4999", "Dashboard HTTP/WS port")

	pflag.String("logging.level", "info", "Logging level")
	pflag.String("logging.format", "text", "'text' or 'json'")
	pflag.String("database.dir", "storage", "Database directory name")

	pflag.String("wallet.binary-path", "", "Path of Payment engine binary")
	pflag.String("wallet.endpoint", "", "Blockchain API endpoint")

	pflag.Parse()

	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	viper.AutomaticEnv()

	_ = viper.BindPFlags(pflag.CommandLine)

	bootstrapAddrList := make([]string, 0, len(warpnetBootstrapNodes))
	bootstrapAddrs := viper.GetString("node.bootstrap")

	split := strings.Split(bootstrapAddrs, ",")
	if bootstrapAddrs != "" {
		bootstrapAddrList = split
	}

	network := strings.TrimSpace(viper.GetString("node.network"))
	if network == "mainnet" {
		network = mainnetNetwork
	}
	if network == mainnetNetwork && len(bootstrapAddrList) == 0 {
		bootstrapAddrList = append(bootstrapAddrList, warpnetBootstrapNodes...)
	}
	if network == testnetNetwork && len(bootstrapAddrList) == 0 {
		bootstrapAddrList = append(bootstrapAddrList, testnetBootstrapNodes...)
	}

	version := root.GetVersion()
	fmt.Printf(noticeTemplate, strings.ToUpper(warpnet.WarpnetName), version, "2025", "Vadim Filin")

	host := viper.GetString("node.host.v4")
	port := viper.GetString("node.port")
	dbDir := viper.GetString("database.dir")

	seed := strings.TrimSpace(viper.GetString("node.seed"))
	if seed == "" {
		seed = "seed" + network + dbDir + host + port
	}

	appPath := getAppPath()

	var mainlineBootstrap []string
	if s := strings.TrimSpace(viper.GetString("node.mainline.bootstrap")); s != "" {
		mainlineBootstrap = strings.Split(s, ",")
	}
	mainlinePort := viper.GetInt("node.mainline.port")
	if mainlinePort == 0 {
		mainlinePort, _ = strconv.Atoi(port)
	}

	dbPath := filepath.Join(appPath, strings.TrimSpace(network), strings.TrimSpace(dbDir))

	walletEndpoint := viper.GetString("wallet.endpoint")
	if network == testnetNetwork && walletEndpoint == "" {
		walletEndpoint = "https://nile.trongrid.io"
	}
	if network == mainnetNetwork && walletEndpoint == "" {
		walletEndpoint = "https://api.trongrid.io"
	}

	configSingleton = config{
		Version: semver.MustParse(strings.TrimSpace(string(version))),
		Node: node{
			Bootstrap:    bootstrapAddrList,
			Seed:         seed,
			HostV4:       host,
			HostV6:       viper.GetString("node.host.v6"),
			Port:         port,
			Network:      network,
			IsPskPrinted: viper.GetBool("node.print-psk"),
			IsSelfUpdate: viper.GetBool("node.self-update"),
			MeshRelay: meshRelay{
				Device:  strings.TrimSpace(viper.GetString("node.meshrelay.device")),
				Channel: viper.GetUint32("node.meshrelay.channel"),
			},
			Mainline: mainline{
				Port:      mainlinePort,
				Bootstrap: mainlineBootstrap,
				TraceFile: strings.TrimSpace(viper.GetString("node.mainline.trace")),
			},
			Server: server{
				Host: strings.TrimSpace(viper.GetString("node.server.host")),
				Port: strings.TrimSpace(viper.GetString("node.server.port")),
			},
		},
		Database: database{
			Path: dbPath,
		},
		Logging: logging{
			Level:  strings.TrimSpace(viper.GetString("logging.level")),
			Format: logFormat(strings.TrimSpace(strings.ToLower(viper.GetString("logging.format")))),
		},
		Wallet: wallet{
			BinaryPath: viper.GetString("wallet.binary-path"),
			Endpoint:   walletEndpoint,
		},
	}
}

func Config() config {
	return configSingleton
}

// IsNetworkPinned reports whether the operator set the network explicitly (flag or env).
func IsNetworkPinned() bool {
	return pflag.CommandLine.Changed("node.network") || os.Getenv("NODE_NETWORK") != ""
}

// SetNetwork re-points the config at another known network. Call before the node starts.
func SetNetwork(network string) {
	configSingleton.Node.Network = network
	configSingleton.Node.Bootstrap = nil
	if network == mainnetNetwork {
		configSingleton.Node.Bootstrap = warpnetBootstrapNodes
	}
	if network == testnetNetwork {
		configSingleton.Node.Bootstrap = testnetBootstrapNodes
	}
	dbPath := configSingleton.Database.Path // <app>/<network>/<dir>
	configSingleton.Database.Path = filepath.Join(
		filepath.Dir(filepath.Dir(dbPath)), network, filepath.Base(dbPath))
}

type config struct {
	Version  *semver.Version
	Node     node
	Database database
	Logging  logging
	Wallet   wallet
}

type node struct {
	Bootstrap    []string
	HostV4       string
	HostV6       string
	Port         string
	Network      string
	IsPskPrinted bool
	IsSelfUpdate bool
	MeshRelay    meshRelay
	Mainline     mainline
	Server       server
	Seed         string
}

type meshRelay struct {
	Device  string
	Channel uint32
}

type mainline struct {
	Port      int
	Bootstrap []string
	TraceFile string
}

type server struct {
	Host string
	Port string
}

type database struct {
	Path string
}

type wallet struct {
	BinaryPath string
	Endpoint   string
}

type logFormat string

const (
	JSONFormat logFormat = "json"
	TextFormat logFormat = "text"
)

type logging struct {
	Level  string
	Format logFormat
}

func (n node) IsTestnet() bool {
	return n.Network == testnetNetwork
}

func (n node) AddrInfos() (infos []warpnet.WarpAddrInfo, err error) {
	if len(n.Bootstrap) == 0 {
		return infos, nil
	}
	return warpnet.AddrInfosFromStrings(n.Bootstrap)
}

func getAppPath() string {
	var dbPath string

	switch runtime.GOOS {
	case "windows":
		// %LOCALAPPDATA% Windows
		appData := os.Getenv("LOCALAPPDATA") // C:\Users\{username}\AppData\Local
		if appData == "" {
			log.Fatal("failed to get path to LOCALAPPDATA")
		}
		dbPath = filepath.Join(appData, "warpdata")

	case "darwin", "linux", "android":
		homeDir, err := os.UserHomeDir()
		if err != nil {
			log.Fatal(err)
		}
		dbPath = filepath.Join(homeDir, ".warpdata")

	default:
		log.Fatal("unsupported OS")
	}

	err := os.MkdirAll(dbPath, 0750) //nolint:gosec
	if err != nil {
		log.Fatal(err)
	}

	return dbPath
}
