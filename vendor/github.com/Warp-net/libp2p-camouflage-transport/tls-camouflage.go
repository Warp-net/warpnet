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

WarpNet is provided "as is" without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package camouflage

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"sync"
	"time"

	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
	utls "github.com/refraction-networking/utls"
	"log"
)

// Well-known browser fingerprint identifiers for WithBrowserFingerprint.
const (
	BrowserChrome  = "chrome"
	BrowserFirefox = "firefox"
	BrowserSafari  = "safari"
	BrowserEdge    = "edge"
	BrowserIOS     = "ios"
	BrowserAndroid = "android"
	BrowserYandex  = "yandex"

	BrowserRandomized = "randomized"
)

var defaultALPNProtos = []string{"h2", "http/1.1"}

// Sentinel errors for TLS camouflage.
var (
	errHandshakeFailed  = errors.New("dpi: TLS handshake failed")
	errALPNMismatch     = errors.New("dpi: ALPN protocol not in allowed set")
	errPQDowngrade      = errors.New("dpi: X25519MLKEM768 offered but not negotiated")
	errSimultaneousOpen = errors.New("dpi: simultaneous open, taking the server role")
	errEqualHelloRandom = errors.New("dpi: simultaneous open with equal ClientHello randoms")
)

const (
	tlsRecordHeaderLen       = 5
	tlsMaxRecordLen          = 16384 + 2048
	tlsRecordTypeHandshake   = 22
	tlsHandshakeClientHello  = 1
	tlsClientHelloRandomFrom = 6
	tlsClientHelloRandomTo   = tlsClientHelloRandomFrom + 32
)

// temporaryHandshakeError marks handshake failures as temporary so listener
// accept loops treat probe failures as transient and keep running.
type temporaryHandshakeError struct {
	err error
}

func (e *temporaryHandshakeError) Error() string   { return e.err.Error() }
func (e *temporaryHandshakeError) Unwrap() error   { return e.err }
func (e *temporaryHandshakeError) Temporary() bool { return true }
func (e *temporaryHandshakeError) Timeout() bool   { return false }

// CamouflageConfig holds the TLS camouflage settings shared by all
// connections created by a single SpoofTransport instance.
type CamouflageConfig struct {
	sni              string
	alpnProtos       []string
	clientHelloID    utls.ClientHelloID
	handshakeTimeout time.Duration
	serverTLSConfig  *tls.Config // generated once per transport
}

// BuildCamouflageConfig constructs the CamouflageConfig from transport
// settings. Called once during construction.
func BuildCamouflageConfig(
	sni, browserFingerprint string,
	handshakeTimeout time.Duration,
) (*CamouflageConfig, error) {
	cache := &certCache{}
	serverCfg, err := buildServerTLSConfig(sni, defaultALPNProtos, cache)
	if err != nil {
		return nil, err
	}

	return &CamouflageConfig{
		sni:              sni,
		alpnProtos:       defaultALPNProtos,
		clientHelloID:    browserToHelloID(browserFingerprint),
		handshakeTimeout: handshakeTimeout,
		serverTLSConfig:  serverCfg,
	}, nil
}

// CamouflageConn wraps a TCP connection with a real TLS tunnel.
// The client side uses uTLS to present a genuine browser TLS fingerprint
// (Chrome, Firefox, etc.), while the server side uses standard crypto/tls
// with a plausible certificate chain. All traffic inside the tunnel is
// indistinguishable from normal HTTPS browsing to DPI middleboxes.
type CamouflageConn struct {
	tlsConn  net.Conn   // *utls.UConn (client) or *tls.Conn (server)
	rawConn  manet.Conn // underlying manet.Conn for multiaddr info
	isServer bool
}

type simultaneousOpenConn struct {
	replayConn

	ownRandom []byte
	isChecked bool
	isServer  bool
}

type replayConn struct {
	net.Conn

	pending []byte
}

var _ manet.Conn = (*CamouflageConn)(nil)

func (cc *CamouflageConn) Read(b []byte) (int, error)         { return cc.tlsConn.Read(b) }
func (cc *CamouflageConn) Write(b []byte) (int, error)        { return cc.tlsConn.Write(b) }
func (cc *CamouflageConn) Close() error                       { return cc.tlsConn.Close() }
func (cc *CamouflageConn) LocalAddr() net.Addr                { return cc.tlsConn.LocalAddr() }
func (cc *CamouflageConn) RemoteAddr() net.Addr               { return cc.tlsConn.RemoteAddr() }
func (cc *CamouflageConn) SetDeadline(t time.Time) error      { return cc.tlsConn.SetDeadline(t) }
func (cc *CamouflageConn) SetReadDeadline(t time.Time) error  { return cc.tlsConn.SetReadDeadline(t) }
func (cc *CamouflageConn) SetWriteDeadline(t time.Time) error { return cc.tlsConn.SetWriteDeadline(t) }
func (cc *CamouflageConn) LocalMultiaddr() ma.Multiaddr       { return cc.rawConn.LocalMultiaddr() }
func (cc *CamouflageConn) RemoteMultiaddr() ma.Multiaddr      { return cc.rawConn.RemoteMultiaddr() }

// CloseRead forwards to the underlying connection if supported.
func (cc *CamouflageConn) CloseRead() error {
	if cr, ok := cc.tlsConn.(interface{ CloseRead() error }); ok {
		return cr.CloseRead()
	}
	return nil
}

// CloseWrite sends a TLS close_notify alert if the underlying TLS
// connection supports half-close.
func (cc *CamouflageConn) CloseWrite() error {
	if cw, ok := cc.tlsConn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *simultaneousOpenConn) Read(b []byte) (int, error) {
	if !c.isChecked {
		c.isChecked = true
		record, err := readTLSRecord(c.Conn)
		if err != nil {
			return 0, err
		}
		peerRandom, isClientHello := clientHelloRandom(record)
		switch {
		case !isClientHello:
			c.pending = record
		case bytes.Equal(c.ownRandom, peerRandom):
			return 0, errEqualHelloRandom
		case bytes.Compare(c.ownRandom, peerRandom) > 0:
			c.isServer = true
			c.pending = record
			return 0, errSimultaneousOpen
		}
	}
	return c.replayConn.Read(b)
}

func (c *replayConn) Read(b []byte) (int, error) {
	if len(c.pending) > 0 {
		n := copy(b, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

func readTLSRecord(r io.Reader) ([]byte, error) {
	header := make([]byte, tlsRecordHeaderLen)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	length := int(header[3])<<8 | int(header[4])
	if length > tlsMaxRecordLen {
		return header, nil
	}
	record := make([]byte, tlsRecordHeaderLen+length)
	copy(record, header)
	if _, err := io.ReadFull(r, record[tlsRecordHeaderLen:]); err != nil {
		return nil, err
	}
	return record, nil
}

func clientHelloRandom(record []byte) ([]byte, bool) {
	body := record[tlsRecordHeaderLen:]
	if record[0] != tlsRecordTypeHandshake || len(body) < tlsClientHelloRandomTo || body[0] != tlsHandshakeClientHello {
		return nil, false
	}
	return body[tlsClientHelloRandomFrom:tlsClientHelloRandomTo], true
}

// NewCamouflageConn wraps conn with a real TLS tunnel and performs the
// TLS handshake. isClient determines whether this side initiates the
// handshake (uTLS with browser fingerprint) or accepts (crypto/tls server).
func NewCamouflageConn(conn manet.Conn, isClient bool, cfg *CamouflageConfig) (*CamouflageConn, error) {
	// Set a deadline for the handshake to defend against slow-handshake
	// active probing attacks.
	if err := conn.SetDeadline(time.Now().Add(cfg.handshakeTimeout)); err != nil {
		log.Printf("dpi: set handshake deadline: %v", err)
	}

	var tlsConn net.Conn
	var err error
	isServer := !isClient
	if isClient {
		tlsConn, isServer, err = clientTLSHandshake(conn, cfg)
	} else {
		tlsConn, err = serverTLSHandshake(conn, cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("dpi: %v: %w", errHandshakeFailed, err) //nolint:errorlint
	}

	// Clear the handshake deadline so subsequent I/O is not constrained.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		log.Printf("dpi: clear handshake deadline: %v", err)
	}

	return &CamouflageConn{tlsConn: tlsConn, rawConn: conn, isServer: isServer}, nil
}

// clientTLSHandshake performs a TLS handshake using uTLS with a browser
// ClientHello fingerprint. The resulting connection is indistinguishable
// from a real browser HTTPS session to passive DPI observers.
func clientTLSHandshake(conn net.Conn, cfg *CamouflageConfig) (net.Conn, bool, error) {
	utlsConfig := &utls.Config{
		ServerName: cfg.sni,
		NextProtos: cfg.alpnProtos,
		// We verify peer identity via the Noise handshake inside TLS
		// so certificate verification is intentionally skipped here.
		InsecureSkipVerify: true, //nolint:gosec // identity verified by Noise
	}

	probe := &simultaneousOpenConn{replayConn: replayConn{Conn: conn}}
	uconn, err := newUClient(probe, utlsConfig, cfg.clientHelloID)
	if err != nil {
		return nil, false, fmt.Errorf("uTLS build ClientHello: %w", err)
	}
	if err := uconn.BuildHandshakeState(); err != nil {
		return nil, false, fmt.Errorf("uTLS build ClientHello: %w", err)
	}
	probe.ownRandom = uconn.HandshakeState.Hello.Random
	offeredPQ := clientOffersGroup(uconn, utls.X25519MLKEM768)

	ctx, cancel := context.WithTimeout(context.Background(), cfg.handshakeTimeout)
	defer cancel()
	if err := uconn.HandshakeContext(ctx); err != nil {
		if probe.isServer {
			serverConn, err := serverTLSHandshake(&probe.replayConn, cfg)
			return serverConn, true, err
		}
		return nil, false, fmt.Errorf("uTLS handshake: %w", err)
	}

	if negotiated := clientNegotiatedGroup(uconn); offeredPQ && negotiated != utls.X25519MLKEM768 {
		_ = uconn.Close()
		return nil, false, fmt.Errorf("%w: got %v", errPQDowngrade, negotiated)
	}

	return uconn, false, nil
}

var errConfigNotInit = errors.New("dpi: server TLS  config not initialized") //nolint:all

// serverTLSHandshake accepts a TLS connection using standard crypto/tls
// with a plausible certificate chain.
func serverTLSHandshake(conn net.Conn, cfg *CamouflageConfig) (net.Conn, error) {
	if cfg.serverTLSConfig == nil {
		return nil, errConfigNotInit //nolint:all
	}

	var offeredPQ bool
	serverCfg := cfg.serverTLSConfig.Clone()
	serverCfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		offeredPQ = slices.Contains(hello.SupportedCurves, tls.X25519MLKEM768)
		return nil, nil
	}
	tlsConn := tls.Server(conn, serverCfg)

	ctx, cancel := context.WithTimeout(context.Background(), cfg.handshakeTimeout)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("server TLS handshake: %w", err)
	}

	// Active probing defense: validate that the negotiated ALPN protocol
	// is in the expected set. A non-browser probe may negotiate an
	// unexpected protocol or none at all.
	state := tlsConn.ConnectionState()
	if !validateALPN(state.NegotiatedProtocol, cfg.alpnProtos) {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("%w: got %q", errALPNMismatch, state.NegotiatedProtocol)
	}

	if offeredPQ && state.CurveID != tls.X25519MLKEM768 {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("%w: got %v", errPQDowngrade, state.CurveID)
	}

	return tlsConn, nil
}

var randomizedHelloClients = []string{
	utls.HelloRandomized.Client,
	utls.HelloRandomizedALPN.Client,
	utls.HelloRandomizedNoALPN.Client,
}

func newUClient(conn net.Conn, config *utls.Config, id utls.ClientHelloID) (*utls.UConn, error) {
	if !slices.Contains(randomizedHelloClients, id.Client) {
		return utls.UClient(conn, config, id), nil
	}

	spec, err := utls.UTLSIdToSpec(id)
	if err != nil {
		return nil, err
	}
	for _, ext := range spec.Extensions {
		if alpn, ok := ext.(*utls.ALPNExtension); ok {
			alpn.AlpnProtocols = config.NextProtos
		}
	}
	alignPQKeyShare(&spec)

	uconn := utls.UClient(conn, config, utls.HelloCustom)
	if err := uconn.ApplyPreset(&spec); err != nil {
		return nil, err
	}
	return uconn, nil
}

func alignPQKeyShare(spec *utls.ClientHelloSpec) {
	var (
		curves *utls.SupportedCurvesExtension
		shares *utls.KeyShareExtension
	)
	for _, ext := range spec.Extensions {
		switch e := ext.(type) {
		case *utls.SupportedCurvesExtension:
			curves = e
		case *utls.KeyShareExtension:
			shares = e
		}
	}
	if curves == nil || shares == nil {
		return
	}

	inGroups := slices.Contains(curves.Curves, utls.X25519MLKEM768)
	inShares := slices.ContainsFunc(shares.KeyShares, func(ks utls.KeyShare) bool {
		return ks.Group == utls.X25519MLKEM768
	})
	switch {
	case inGroups && !inShares:
		shares.KeyShares = slices.Insert(shares.KeyShares, 0, utls.KeyShare{Group: utls.X25519MLKEM768})
	case inShares && !inGroups:
		curves.Curves = slices.Insert(curves.Curves, 0, utls.X25519MLKEM768)
	}
}

func clientOffersGroup(uconn *utls.UConn, group utls.CurveID) bool {
	for _, ext := range uconn.Extensions {
		if sc, ok := ext.(*utls.SupportedCurvesExtension); ok && slices.Contains(sc.Curves, group) {
			return true
		}
	}
	return false
}

func clientNegotiatedGroup(uconn *utls.UConn) utls.CurveID {
	if uconn.ConnectionState().Version != utls.VersionTLS13 || uconn.HandshakeState.ServerHello == nil {
		return 0
	}
	return uconn.HandshakeState.ServerHello.ServerShare.Group
}

// validateALPN checks whether the negotiated ALPN protocol is in the
// allowed set. An empty negotiated protocol is always accepted (some
// legitimate clients omit ALPN).
func validateALPN(negotiated string, allowed []string) bool {
	if negotiated == "" {
		return true
	}
	if slices.Contains(allowed, negotiated) {
		return true
	}
	return false
}

// browserToHelloID maps a human-readable browser name to a uTLS
// ClientHelloID preset. Empty and unknown names fall back to Chrome.
func browserToHelloID(browser string) utls.ClientHelloID {
	switch browser {
	case BrowserFirefox:
		return utls.HelloFirefox_Auto
	case BrowserSafari:
		return utls.HelloSafari_Auto
	case BrowserEdge:
		return utls.HelloEdge_Auto
	case BrowserIOS:
		return utls.HelloIOS_Auto
	case BrowserAndroid:
		return utls.HelloAndroid_11_OkHttp
	case BrowserRandomized:
		return utls.HelloRandomized
	default:
		return utls.HelloChrome_Auto
	}
}

// certCache caches a generated TLS certificate to avoid expensive key
// generation on every connection. One certificate per SpoofTransport.
type certCache struct {
	mu   sync.Mutex
	cert *tls.Certificate
	sni  string
}

func (c *certCache) getOrGenerate(sni string) (tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cert != nil && c.sni == sni {
		return *c.cert, nil
	}

	cert, err := generateCertChain(sni)
	if err != nil {
		return tls.Certificate{}, err
	}
	c.cert = &cert
	c.sni = sni
	return cert, nil
}

// generateCertChain creates a two-certificate chain (fake CA + leaf) that
// structurally resembles certificates issued by a major CA. The chain
// makes the TLS session look more realistic to DPI systems that inspect
// certificate metadata.
func generateCertChain(sni string) (tls.Certificate, error) {
	// --- CA certificate ---
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate CA key: %w", err)
	}

	caSerial, err := randomSerial()
	if err != nil {
		return tls.Certificate{}, err
	}

	caTemplate := &x509.Certificate{
		SerialNumber: caSerial,
		Subject: pkix.Name{
			CommonName:   "Cloudflare Inc ECC CA-3",
			Organization: []string{"Cloudflare, Inc."},
			Country:      []string{"US"},
		},
		NotBefore:             time.Now().Add(-365 * 24 * time.Hour),
		NotAfter:              time.Now().Add(5 * 365 * 24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}

	caCertDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create CA certificate: %w", err)
	}

	caCert, err := x509.ParseCertificate(caCertDER)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse CA certificate: %w", err)
	}

	// --- Leaf certificate ---
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate leaf key: %w", err)
	}

	leafSerial, err := randomSerial()
	if err != nil {
		return tls.Certificate{}, err
	}

	leafTemplate := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject: pkix.Name{
			CommonName:   sni,
			Organization: []string{"Cloudflare, Inc."},
			Country:      []string{"US"},
			Province:     []string{"California"},
			Locality:     []string{"San Francisco"},
		},
		DNSNames:              []string{sni},
		NotBefore:             time.Now().Add(-30 * 24 * time.Hour),
		NotAfter:              time.Now().Add(335 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	leafCertDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create leaf certificate: %w", err)
	}

	return tls.Certificate{
		Certificate: [][]byte{leafCertDER, caCertDER},
		PrivateKey:  leafKey,
	}, nil
}

// randomSerial generates a 128-bit random serial number for X.509
// certificates.
func randomSerial() (*big.Int, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("generate serial number: %w", err)
	}
	return serial, nil
}

// buildServerTLSConfig creates the crypto/tls configuration for the
// server side, including the generated certificate chain and ALPN
// protocol list.
func buildServerTLSConfig(sni string, alpn []string, cache *certCache) (*tls.Config, error) {
	cert, err := cache.getOrGenerate(sni)
	if err != nil {
		return nil, fmt.Errorf("generate server certificate: %w", err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   alpn,
		MinVersion:   tls.VersionTLS12,
	}, nil
}
