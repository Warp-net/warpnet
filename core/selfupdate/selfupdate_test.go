//go:build !windows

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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testAsset     = "relay_test.tar.gz"
	testChecksum  = "relay_test_checksums.txt"
	testSignature = "relay_test_checksums.txt.sig"
	testBinary    = "relay"
	testVersion   = "0.7.547"

	approverWait = 2 * time.Second
)

func signRelease(t *testing.T, listing []byte) []byte {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	previous := releaseSigningKey
	releaseSigningKey = hex.EncodeToString(pub)
	t.Cleanup(func() { releaseSigningKey = previous })

	return []byte(security.Sign(priv, listing))
}

var errRestartFailed = errors.New("exec: no such file or directory")

// fakeBinary installs like the real executable, but hands the process over to
// nobody: replacing the test process image would end the test run.
type fakeBinary struct {
	*executable

	restartErr error
	restarted  bool
}

func (f *fakeBinary) Restart(shutdownF func()) error {
	f.restarted = true
	if shutdownF != nil {
		shutdownF()
	}
	return f.restartErr
}

func tarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "./", Typeflag: tar.TypeDir, Mode: 0o755,
	}))
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "./" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(content)),
	}))
	_, err := tw.Write(content)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	return buf.Bytes()
}

func sumsFor(archive []byte) []byte {
	sum := sha256.Sum256(archive)
	return fmt.Appendf(nil, "%s  %s\n", hex.EncodeToString(sum[:]), testAsset)
}

// releaseServer serves a GitHub-shaped release with the given tag and archive.
func releaseServer(t *testing.T, tag string, archive, sums, signature []byte) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) {
		signatureAsset := ""
		if signature != nil {
			signatureAsset = fmt.Sprintf(
				`,{"name":%q,"browser_download_url":%q}`, testSignature, srv.URL+"/"+testSignature,
			)
		}
		_, _ = fmt.Fprintf(w, `{"tag_name":%q,"html_url":"https://example.test/releases/%s","assets":[
			{"name":%q,"browser_download_url":%q},
			{"name":%q,"browser_download_url":%q}%s
		]}`, tag, tag, testAsset, srv.URL+"/"+testAsset, testChecksum, srv.URL+"/"+testChecksum, signatureAsset)
	})
	mux.HandleFunc("/"+testSignature, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(signature)
	})
	mux.HandleFunc("/"+testAsset, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	})
	mux.HandleFunc("/"+testChecksum, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(sums)
	})

	return srv
}

// updaterFixture returns an updater whose binary is a temporary file served by a
// local release server.
func updaterFixture(t *testing.T, latest string, archive, sums []byte) (*SelfUpdater, *fakeBinary) {
	t.Helper()

	previous := releaseSigningKey
	releaseSigningKey = ""
	t.Cleanup(func() { releaseSigningKey = previous })

	return signedUpdaterFixture(t, latest, archive, sums, nil)
}

func signedUpdaterFixture(t *testing.T, latest string, archive, sums, signature []byte) (*SelfUpdater, *fakeBinary) {
	t.Helper()

	path := filepath.Join(t.TempDir(), testBinary)
	require.NoError(t, os.WriteFile(path, []byte("current binary"), 0o755))

	assets := newAssetClient(context.Background(), semver.MustParse(testVersion))
	forge := newForgeReleases(assets, releaseServer(t, latest, archive, sums, signature).URL+"/latest")

	binary := &fakeBinary{executable: &executable{path: path}}
	u := NewSelfUpdater(
		context.Background(),
		semver.MustParse(testVersion),
		Artifact{
			AssetName:     testAsset,
			ChecksumName:  testChecksum,
			SignatureName: testSignature,
			BinaryName:    testBinary,
		},
		false,
	)
	u.releases, u.assets = forgeSources{forge}, assets
	u.binary = binary
	u.failures = newFailureMarker(path)

	return u, binary
}

func TestSelfUpdaterInstallsNewerRelease(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))

	stopped := false
	require.NoError(t, u.checkAndUpdate(func() { stopped = true }))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
	assert.True(t, stopped, "node must be stopped before the process is replaced")
	assert.Equal(t, "current binary", read(t, binary.path+oldSuffix), "previous binary must be kept for rollback")

	// staged files must not be left behind
	assert.NoFileExists(t, binary.StagePath(testAsset))
	assert.NoFileExists(t, binary.StagePath(testBinary+newSuffix))
}

func TestSelfUpdaterSkipsSameOrOlderRelease(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))

	for _, latest := range []string{"v0.7.547", "v0.7.546"} {
		t.Run(latest, func(t *testing.T) {
			u, binary := updaterFixture(t, latest, archive, sumsFor(archive))

			require.NoError(t, u.checkAndUpdate(nil))

			assert.Equal(t, "current binary", read(t, binary.path))
			assert.False(t, binary.restarted)
		})
	}
}

func TestSelfUpdaterRejectsWrongChecksum(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor([]byte("something else")))

	require.ErrorIs(t, u.checkAndUpdate(nil), ErrChecksumMismatch)

	assert.Equal(t, "current binary", read(t, binary.path), "binary must stay untouched")
	assert.False(t, binary.restarted)
	assert.NoFileExists(t, binary.StagePath(testAsset))
}

func TestSelfUpdaterRejectsArchiveWithoutBinary(t *testing.T) {
	archive := tarGz(t, "README.md", []byte("no binary here"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))

	require.ErrorIs(t, u.checkAndUpdate(nil), ErrBinaryNotFound)
	assert.False(t, binary.restarted)
}

func TestSelfUpdaterRejectsMissingAsset(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	u.artifact.AssetName = "relay_other_platform.tar.gz"

	require.ErrorIs(t, u.checkAndUpdate(nil), ErrAssetNotFound)
	assert.False(t, binary.restarted)
}

func TestSelfUpdaterMarksVersionThatFailsToStart(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("unusable binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	binary.restartErr = errRestartFailed

	require.ErrorIs(t, u.checkAndUpdate(nil), ErrRestartFailed)

	assert.Equal(t, "current binary", read(t, binary.path), "previous binary must be restored")
	assert.Equal(t, "0.7.548", read(t, binary.path+failedSuffix))
}

func TestSelfUpdaterSkipsVersionMarkedAsFailed(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	require.NoError(t, os.WriteFile(binary.path+failedSuffix, []byte("0.7.548"), markerMode))

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "current binary", read(t, binary.path))
	assert.False(t, binary.restarted)
}

func TestSelfUpdaterRetriesAfterMarkedVersionSuperseded(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.549", archive, sumsFor(archive))
	require.NoError(t, os.WriteFile(binary.path+failedSuffix, []byte("0.7.548"), markerMode))

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
	assert.NoFileExists(t, binary.path+failedSuffix, "stale marker must be dropped")
}

func TestSelfUpdaterIgnoresMalformedMarker(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	require.NoError(t, os.WriteFile(binary.path+failedSuffix, []byte("not a version"), markerMode))

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
	assert.NoFileExists(t, binary.path+failedSuffix)
}

func TestSelfUpdaterAsksBeforeInstalling(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	u.isApprovalRequired = true

	errs := make(chan error, 1)
	go func() { errs <- u.checkAndUpdate(nil) }()

	current, next := waitPendingUpdate(t, u)
	assert.Equal(t, testVersion, current)
	assert.Equal(t, "0.7.548", next)
	assert.Equal(t, "current binary", read(t, binary.path), "nothing is installed while the answer is out")

	require.NoError(t, u.AnswerUpdate(true))
	require.NoError(t, <-errs)

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
	_, next, _ = u.GetPendingUpdate()
	assert.Empty(t, next, "an answered release must stop waiting")
}

func TestSelfUpdaterKeepsBinaryWhenDeclined(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	u.isApprovalRequired = true

	errs := make(chan error, 1)
	go func() { errs <- u.checkAndUpdate(nil) }()

	waitPendingUpdate(t, u)
	require.NoError(t, u.AnswerUpdate(false))
	require.NoError(t, <-errs)

	assert.Equal(t, "current binary", read(t, binary.path))
	assert.False(t, binary.restarted)
	assert.NoFileExists(t, binary.path+oldSuffix)

	require.NoError(t, u.checkAndUpdate(nil))
	_, next, _ := u.GetPendingUpdate()
	assert.Empty(t, next, "the same release was offered twice")
	assert.Equal(t, "current binary", read(t, binary.path))
}

func TestSelfUpdaterOnlyReportsWhatItCannotInstall(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	u, binary := updaterFixture(t, "v0.7.548", archive, sumsFor(archive))
	u.isApprovalRequired = true
	u.isInstallable = false

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "current binary", read(t, binary.path))
	assert.False(t, binary.restarted)
	assert.NoFileExists(t, binary.StagePath(testAsset), "nothing is downloaded that cannot be installed")

	current, next, url := u.GetPendingUpdate()
	assert.Equal(t, testVersion, current)
	assert.Equal(t, "0.7.548", next, "the release has to reach the owner some other way")
	assert.Equal(t, "https://example.test/releases/v0.7.548", url)
	assert.False(t, u.IsInstallable())

	require.ErrorIs(t, u.AnswerUpdate(true), ErrNoPendingUpdate, "nobody is waiting for an answer")

	// the report stands until a newer release replaces it, and says so once
	require.NoError(t, u.checkAndUpdate(nil))
	_, next, _ = u.GetPendingUpdate()
	assert.Equal(t, "0.7.548", next)
}

func TestSelfUpdaterAsksAgainAboutANewerRelease(t *testing.T) {
	u, _ := updaterFixture(t, "v0.7.548", nil, nil)
	u.isApprovalRequired = true

	answers := make(chan bool, 1)
	go func() { answers <- u.isAllowed(Release{Version: semver.MustParse("0.7.548")}) }()
	waitPendingUpdate(t, u)
	require.NoError(t, u.AnswerUpdate(false))
	require.False(t, <-answers)

	go func() { answers <- u.isAllowed(Release{Version: semver.MustParse("0.7.549")}) }()
	waitPendingUpdate(t, u)
	require.NoError(t, u.AnswerUpdate(true))
	assert.True(t, <-answers)
}

func TestSelfUpdaterRefusesWhenShuttingDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	u, _ := updaterFixture(t, "v0.7.548", nil, nil)
	u.ctx = ctx
	u.isApprovalRequired = true

	answers := make(chan bool, 1)
	go func() { answers <- u.isAllowed(Release{Version: semver.MustParse("0.7.548")}) }()

	waitPendingUpdate(t, u)
	cancel()

	select {
	case isAllowed := <-answers:
		assert.False(t, isAllowed, "a node shutting down must not install anything")
	case <-time.After(approverWait):
		t.Fatal("shutdown left the check waiting")
	}
}

// The release becomes visible to the frontend the moment it is asked about,
// which is before the check gets as far as waiting for the answer. An answer
// landing in that window is the user's only one.
func TestSelfUpdaterAcceptsAnAnswerBeforeTheCheckWaits(t *testing.T) {
	u, _ := updaterFixture(t, "v0.7.548", nil, nil)
	u.isApprovalRequired = true

	require.True(t, u.startAsking(Release{Version: semver.MustParse("0.7.548")}))
	_, newVersion, _ := u.GetPendingUpdate()
	require.Equal(t, "0.7.548", newVersion)

	require.NoError(t, u.AnswerUpdate(true))

	select {
	case isAllowed := <-u.answers:
		assert.True(t, isAllowed)
	default:
		t.Fatal("the answer was dropped before the check reached the channel")
	}
}

func TestSelfUpdaterDropsUnexpectedAnswer(t *testing.T) {
	u, _ := updaterFixture(t, "v0.7.548", nil, nil)
	u.isApprovalRequired = true
	require.ErrorIs(t, u.AnswerUpdate(true), ErrNoPendingUpdate)

	answers := make(chan bool, 1)
	go func() { answers <- u.isAllowed(Release{Version: semver.MustParse("0.7.548")}) }()

	waitPendingUpdate(t, u)
	select {
	case <-answers:
		t.Fatal("the dropped answer was served to the next release")
	case <-time.After(100 * time.Millisecond):
	}

	require.NoError(t, u.AnswerUpdate(false))
	select {
	case isAllowed := <-answers:
		assert.False(t, isAllowed)
	case <-time.After(approverWait):
		t.Fatal("the answer never reached the check")
	}
}

func waitPendingUpdate(t *testing.T, u *SelfUpdater) (currentVersion, newVersion string) {
	t.Helper()
	deadline := time.Now().Add(approverWait)
	for time.Now().Before(deadline) {
		if currentVersion, newVersion, _ = u.GetPendingUpdate(); newVersion != "" {
			return currentVersion, newVersion
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no release is waiting for an answer")
	return "", ""
}

func TestSelfUpdaterInstallsSignedRelease(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	sums := sumsFor(archive)
	u, binary := signedUpdaterFixture(t, "v0.7.548", archive, sums, signRelease(t, sums))

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
}

func TestSelfUpdaterRejectsUnsignedRelease(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	sums := sumsFor(archive)
	signRelease(t, sums)
	u, binary := signedUpdaterFixture(t, "v0.7.548", archive, sums, nil)

	require.ErrorIs(t, u.checkAndUpdate(nil), ErrReleaseUnsigned)

	assert.Equal(t, "current binary", read(t, binary.path))
	assert.False(t, binary.restarted)
	assert.NoFileExists(t, binary.StagePath(testAsset), "an unsigned release must not even be downloaded")
}

func TestSelfUpdaterDoesNotAskAboutUnsignedRelease(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	sums := sumsFor(archive)
	signRelease(t, sums)
	u, binary := signedUpdaterFixture(t, "v0.7.548", archive, sums, nil)
	u.isApprovalRequired = true

	errs := make(chan error, 1)
	go func() { errs <- u.checkAndUpdate(nil) }()

	select {
	case err := <-errs:
		require.ErrorIs(t, err, ErrReleaseUnsigned)
	case <-time.After(approverWait):
		t.Fatal("the owner is asked about a release whose signature is not uploaded yet")
	}
	_, next, _ := u.GetPendingUpdate()
	assert.Empty(t, next)
	assert.False(t, binary.restarted)
}

func TestSelfUpdaterFallsBackToForgeWithIntactArchive(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	sums := sumsFor(archive)
	signature := signRelease(t, sums)
	u, binary := signedUpdaterFixture(t, "v0.7.548", archive, sums, signature)

	broken := append([]byte("Content-Type: multipart/form-data\r\n\r\n"), archive...)
	u.releases = forgeSources{
		newForgeReleases(u.assets.(*assetClient), releaseServer(t, "v0.7.548", broken, sums, signature).URL+"/latest"),
		u.releases.(forgeSources)[0],
	}

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
}

func TestSelfUpdaterFallsBackToForgeWithSignature(t *testing.T) {
	archive := tarGz(t, testBinary, []byte("new binary"))
	sums := sumsFor(archive)
	u, binary := signedUpdaterFixture(t, "v0.7.548", archive, sums, signRelease(t, sums))

	u.releases = forgeSources{
		newForgeReleases(u.assets.(*assetClient), releaseServer(t, "v0.7.548", archive, sums, nil).URL+"/latest"),
		u.releases.(forgeSources)[0],
	}

	require.NoError(t, u.checkAndUpdate(nil))

	assert.Equal(t, "new binary", read(t, binary.path))
	assert.True(t, binary.restarted)
}

func TestSelfUpdaterRejectsForgedListing(t *testing.T) {
	forged := tarGz(t, testBinary, []byte("forged binary"))
	sums := sumsFor(forged)
	signRelease(t, sums)

	_, strangerPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signature := []byte(security.Sign(strangerPriv, sums))

	u, binary := signedUpdaterFixture(t, "v0.7.548", forged, sums, signature)

	require.ErrorIs(t, u.checkAndUpdate(nil), security.ErrSignatureVerificationFailed)

	assert.Equal(t, "current binary", read(t, binary.path))
	assert.False(t, binary.restarted)
}

func TestReleaseKey(t *testing.T) {
	previous := releaseSigningKey
	t.Cleanup(func() { releaseSigningKey = previous })

	releaseSigningKey = ""
	key, err := releaseKey()
	require.NoError(t, err)
	assert.Nil(t, key, "an empty key leaves the check off")

	releaseSigningKey = "not hex"
	_, err = releaseKey()
	require.ErrorIs(t, err, ErrMalformedKey)

	releaseSigningKey = hex.EncodeToString([]byte("too short"))
	_, err = releaseKey()
	require.ErrorIs(t, err, ErrMalformedKey)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	releaseSigningKey = hex.EncodeToString(pub)
	key, err = releaseKey()
	require.NoError(t, err)
	assert.Equal(t, ed25519.PublicKey(pub), key)
}

type stubSource struct {
	tag string
	err error
}

func (s stubSource) Latest() (Release, error) {
	if s.err != nil {
		return Release{}, s.err
	}
	return Release{Version: semver.MustParse(s.tag)}, nil
}

func TestForgeSourcesTakeTheNewestRelease(t *testing.T) {
	lagging := stubSource{tag: "0.7.547"}
	ahead := stubSource{tag: "0.7.548"}

	for _, sources := range []forgeSources{{lagging, ahead}, {ahead, lagging}} {
		release, err := sources.Latest()
		require.NoError(t, err)
		assert.Equal(t, "0.7.548", release.Version.String(), "a forge left behind must not pin the node")
	}
}

func TestForgeSourcesKeepTheSameReleaseOnEveryForge(t *testing.T) {
	sources := forgeSources{stubSource{tag: "0.7.548"}, stubSource{tag: "0.7.547"}, stubSource{tag: "0.7.548"}}

	release, err := sources.Latest()
	require.NoError(t, err)
	require.Len(t, release.forges(), 2, "a forge serving the newest release is a fallback to download from")
	for _, forge := range release.forges() {
		assert.Equal(t, "0.7.548", forge.Version.String())
	}
}

func TestForgeSourcesSurviveOneForgeBeingDown(t *testing.T) {
	down := stubSource{err: errors.New("codeberg is unreachable")}
	sources := forgeSources{down, stubSource{tag: "0.7.548"}}

	release, err := sources.Latest()
	require.NoError(t, err)
	assert.Equal(t, "0.7.548", release.Version.String())
}

func TestForgeSourcesReportEveryForgeFailing(t *testing.T) {
	unreachable := errors.New("both forges are unreachable")
	_, err := (forgeSources{stubSource{err: unreachable}, stubSource{err: unreachable}}).Latest()
	require.ErrorIs(t, err, unreachable)

	_, err = (forgeSources{}).Latest()
	require.ErrorIs(t, err, ErrNoReleaseSource)
}

func TestNewSelfUpdaterReadsBothForges(t *testing.T) {
	u := NewSelfUpdater(context.Background(), semver.MustParse(testVersion), RelayArtifact(), false)

	sources, ok := u.releases.(forgeSources)
	require.True(t, ok)
	require.Len(t, sources, 2)

	assert.Equal(t, githubReleaseAPI, sources[0].(*forgeReleases).apiURL)
	assert.Equal(t, codebergReleaseAPI, sources[1].(*forgeReleases).apiURL)
}

func TestMemberArtifact(t *testing.T) {
	a := MemberArtifact()
	switch runtime.GOOS {
	case "linux":
		require.True(t, a.isSupported())
		assert.Equal(t, "warpnet_linux_"+runtime.GOARCH+".tar.gz", a.AssetName)
		assert.Equal(t, "warpnet_linux_"+runtime.GOARCH+"_checksums.txt", a.ChecksumName)
		assert.Equal(t, "warpnet", a.BinaryName)
	case "darwin":
		require.True(t, a.isSupported())
		assert.True(t, a.IsReportOnly, "the warpnet.app bundle is not replaced in place")
	case "windows":
		require.True(t, a.isSupported())
		assert.Equal(t, "warpnet_windows_amd64.zip", a.AssetName)
		assert.Equal(t, "warpnet_windows_amd64_checksums.txt", a.ChecksumName)
		assert.Equal(t, "warpnet.exe", a.BinaryName)
	default:
		assert.False(t, a.isSupported(), "no release publishes a member asset for %s", runtime.GOOS)
	}
}

func TestModeratorArtifact(t *testing.T) {
	a := ModeratorArtifact()
	if runtime.GOOS != "linux" || (runtime.GOARCH != archAMD64 && runtime.GOARCH != archARM64) {
		assert.False(t, a.isSupported(), "no release publishes a moderator asset for %s/%s", runtime.GOOS, runtime.GOARCH)
		return
	}
	require.True(t, a.isSupported())
	assert.Equal(t, "moderator_linux_"+runtime.GOARCH+".tar.gz", a.AssetName)
	assert.Equal(t, "moderator_linux_"+runtime.GOARCH+"_checksums.txt", a.ChecksumName)
	assert.Equal(t, "moderator_linux_"+runtime.GOARCH+"_checksums.txt.sig", a.SignatureName)
	assert.Equal(t, "moderator", a.BinaryName)
}

func TestArtifactSupport(t *testing.T) {
	assert.False(t, Artifact{}.isSupported())
	assert.False(t, Artifact{AssetName: testAsset}.isSupported())
	assert.True(t, Artifact{IsReportOnly: true}.isSupported())
	assert.True(t, Artifact{
		AssetName: testAsset, ChecksumName: testChecksum, BinaryName: testBinary,
	}.isSupported())
}

func read(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}
