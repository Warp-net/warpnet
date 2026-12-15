//nolint:all
package remote

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

var errFakeBadArchive = errors.New("not a warpnet data archive")

type fakeDataStore struct {
	dir      string
	exported []byte
	imported []byte
	isErased atomic.Bool
	isClosed atomic.Bool
}

func (s *fakeDataStore) Path() string { return filepath.Join(s.dir, "v0") }

func (s *fakeDataStore) Export(w io.Writer) error {
	_, err := w.Write(s.exported)
	return err
}

func (s *fakeDataStore) CheckArchive(path string) error {
	bt, err := os.ReadFile(path)
	if err != nil || bytes.HasPrefix(bt, []byte("bad")) {
		return errFakeBadArchive
	}
	return nil
}

func (s *fakeDataStore) Import(path string) (err error) {
	s.imported, err = os.ReadFile(path)
	return err
}

func (s *fakeDataStore) Erase() error {
	s.isErased.Store(true)
	return nil
}

func (s *fakeDataStore) Close() { s.isClosed.Store(true) }

func dataCall(t *testing.T, b *BridgeHandler, path string, body any) json.RawMessage {
	t.Helper()
	bt, err := json.Marshal(body)
	require.NoError(t, err)
	return b.handleData(event.Message{Destination: path, Body: bt})
}

func requireDataError(t *testing.T, raw json.RawMessage, want error) {
	t.Helper()
	var resp event.ResponseError
	require.NoError(t, json.Unmarshal(raw, &resp))
	require.Equal(t, want.Error(), resp.Message)
}

func newDataBridge(t *testing.T, store *fakeDataStore) (*BridgeHandler, *atomic.Bool) {
	b := NewBridgeHandler(nil, nil, nil, nil)
	var isRelaunched atomic.Bool
	b.AttachData(store, func() { isRelaunched.Store(true) })
	return b, &isRelaunched
}

func TestDataWithoutStore(t *testing.T) {
	b := NewBridgeHandler(nil, nil, nil, nil)
	requireDataError(t, dataCall(t, b, pathDataLocation, struct{}{}), errNoDataStore)
}

func TestDataExportInChunks(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir(), exported: bytes.Repeat([]byte("warpnet"), dataChunkSize/3)}
	b, _ := newDataBridge(t, store)

	var location string
	require.NoError(t, json.Unmarshal(dataCall(t, b, pathDataLocation, struct{}{}), &location))
	require.Equal(t, store.Path(), location)

	var got []byte
	for {
		var resp dataExportResponse
		require.NoError(t, json.Unmarshal(dataCall(t, b, pathDataExport, dataExportRequest{Offset: int64(len(got))}), &resp))
		require.Equal(t, int64(len(store.exported)), resp.Size)
		got = append(got, resp.Chunk...)
		if int64(len(got)) >= resp.Size {
			break
		}
	}
	require.Equal(t, store.exported, got)

	leftovers, err := filepath.Glob(filepath.Join(store.dir, "export-*"))
	require.NoError(t, err)
	require.Empty(t, leftovers, "the export file goes once the last chunk is sent")
	requireDataError(t, dataCall(t, b, pathDataExport, dataExportRequest{Offset: 1}), errChunkOutOfOrder)
}

func TestDataImportRejectsChunkOutOfOrder(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir()}
	b, _ := newDataBridge(t, store)

	dataCall(t, b, pathDataImport, dataImportRequest{Chunk: []byte("abc")})
	requireDataError(t, dataCall(t, b, pathDataImport, dataImportRequest{Offset: 5, Chunk: []byte("d")}), errChunkOutOfOrder)
	requireDataError(t, dataCall(t, b, pathDataImport, dataImportRequest{Offset: 3, Chunk: []byte("d")}), errChunkOutOfOrder)
}

func TestDataImportRejectsBadArchiveWithoutRestart(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir()}
	b, isRelaunched := newDataBridge(t, store)

	requireDataError(t, dataCall(t, b, pathDataImport, dataImportRequest{Chunk: []byte("bad"), IsLast: true}), errFakeBadArchive)
	time.Sleep(relaunchDelay + 200*time.Millisecond)
	require.False(t, isRelaunched.Load())
	require.False(t, store.isClosed.Load())
}

func TestDataImportReplacesAndRelaunches(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir()}
	b, isRelaunched := newDataBridge(t, store)

	var status string
	require.NoError(t, json.Unmarshal(dataCall(t, b, pathDataImport, dataImportRequest{Chunk: []byte("good ")}), &status))
	require.Equal(t, dataReceived, status)
	require.NoError(t, json.Unmarshal(dataCall(t, b, pathDataImport, dataImportRequest{Offset: 5, Chunk: []byte("archive"), IsLast: true}), &status))
	require.Equal(t, dataRelaunch, status)
	requireDataError(t, dataCall(t, b, pathDataLocation, struct{}{}), errDataRestarting)

	require.Eventually(t, isRelaunched.Load, 3*time.Second, 50*time.Millisecond)
	require.True(t, store.isClosed.Load())
	require.Equal(t, []byte("good archive"), store.imported)
	leftovers, err := filepath.Glob(filepath.Join(store.dir, "import-*"))
	require.NoError(t, err)
	require.Empty(t, leftovers)
}

func TestDataDeleteErasesAndRelaunches(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir()}
	b, isRelaunched := newDataBridge(t, store)

	var status string
	require.NoError(t, json.Unmarshal(dataCall(t, b, pathDataDelete, struct{}{}), &status))
	require.Equal(t, dataRelaunch, status)
	require.Eventually(t, isRelaunched.Load, 3*time.Second, 50*time.Millisecond)
	require.True(t, store.isClosed.Load())
	require.True(t, store.isErased.Load())
}

func TestDataNeedsAuthorizedClient(t *testing.T) {
	store := &fakeDataStore{dir: t.TempDir()}
	b, isRelaunched := newDataBridge(t, store)

	resp := b.dispatch(event.Message{Destination: pathDataDelete}, &clientConn{})
	require.JSONEq(t, string(newUnauthorizedResp()), string(resp.Body))
	time.Sleep(relaunchDelay + 200*time.Millisecond)
	require.False(t, isRelaunched.Load())
	require.False(t, store.isErased.Load())
}
