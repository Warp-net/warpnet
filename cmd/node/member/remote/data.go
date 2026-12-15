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

package remote

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	pathDataLocation = "data-location"
	pathDataExport   = "data-export"
	pathDataImport   = "data-import"
	pathDataDelete   = "data-delete"

	dataChunkSize = 1 << 20
	relaunchDelay = time.Second
	dataRelaunch  = "restarting"
	dataReceived  = "received"
)

var (
	errNoDataStore     = errors.New("data is not available on this node")
	errDataRestarting  = errors.New("node is restarting")
	errChunkOutOfOrder = errors.New("archive chunk out of order")
)

type DataStore interface {
	Path() string
	Export(w io.Writer) error
	CheckArchive(archivePath string) error
	Import(archivePath string) error
	Erase() error
	Close()
}

type dataExportRequest struct {
	Offset int64 `json:"offset"`
}

type dataExportResponse struct {
	Size  int64  `json:"size"`
	Chunk []byte `json:"chunk"`
}

type dataImportRequest struct {
	Offset int64  `json:"offset"`
	Chunk  []byte `json:"chunk"`
	IsLast bool   `json:"is_last"`
}

func (b *BridgeHandler) AttachData(store DataStore, relaunch func()) {
	b.dataMx.Lock()
	b.data = store
	b.relaunch = relaunch
	b.dataMx.Unlock()
}

func (b *BridgeHandler) handleData(req event.Message) json.RawMessage {
	b.dataMx.Lock()
	defer b.dataMx.Unlock()
	if b.data == nil {
		return newErrorResp(errNoDataStore.Error())
	}
	if b.isReplacingData {
		return newErrorResp(errDataRestarting.Error())
	}

	var (
		out any
		err error
	)
	switch req.Destination {
	case pathDataLocation:
		out = b.data.Path()
	case pathDataExport:
		out, err = b.exportChunk(req.Body)
	case pathDataImport:
		out, err = b.importChunk(req.Body)
	case pathDataDelete:
		b.replaceData(b.data.Erase)
		out = dataRelaunch
	}
	if err != nil {
		return newErrorResp(err.Error())
	}
	bt, err := json.Marshal(out)
	if err != nil {
		return newErrorResp(err.Error())
	}
	return bt
}

func (b *BridgeHandler) exportChunk(body json.RawMessage) (resp dataExportResponse, err error) {
	var req dataExportRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return resp, err
	}
	if req.Offset == 0 {
		b.dropFile(&b.exportPath)
		f, err := os.CreateTemp(filepath.Dir(b.data.Path()), "export-*.zip")
		if err != nil {
			return resp, err
		}
		b.exportPath = f.Name()
		err = b.data.Export(f)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			b.dropFile(&b.exportPath)
			return resp, err
		}
	}
	if b.exportPath == "" {
		return resp, errChunkOutOfOrder
	}

	f, err := os.Open(b.exportPath)
	if err != nil {
		return resp, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return resp, err
	}
	chunk := make([]byte, dataChunkSize)
	n, err := f.ReadAt(chunk, req.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return resp, err
	}
	resp = dataExportResponse{Size: info.Size(), Chunk: chunk[:n]}
	if req.Offset+int64(n) >= info.Size() {
		b.dropFile(&b.exportPath)
	}
	return resp, nil
}

func (b *BridgeHandler) importChunk(body json.RawMessage) (string, error) {
	var req dataImportRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", err
	}
	if req.Offset == 0 {
		b.dropFile(&b.uploadPath)
		f, err := os.CreateTemp(filepath.Dir(b.data.Path()), "import-*.zip")
		if err != nil {
			return "", err
		}
		b.uploadPath = f.Name()
		if err := f.Close(); err != nil {
			b.dropFile(&b.uploadPath)
			return "", err
		}
	}
	if b.uploadPath == "" {
		return "", errChunkOutOfOrder
	}

	f, err := os.OpenFile(b.uploadPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	info, err := f.Stat()
	if err == nil && info.Size() != req.Offset {
		err = errChunkOutOfOrder
	}
	if err == nil {
		_, err = f.Write(req.Chunk)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		b.dropFile(&b.uploadPath)
		return "", err
	}
	if !req.IsLast {
		return dataReceived, nil
	}

	archivePath := b.uploadPath
	b.uploadPath = ""
	if err := b.data.CheckArchive(archivePath); err != nil {
		_ = os.Remove(archivePath)
		return "", err
	}
	store := b.data
	b.replaceData(func() error {
		defer func() { _ = os.Remove(archivePath) }()
		return store.Import(archivePath)
	})
	return dataRelaunch, nil
}

func (b *BridgeHandler) replaceData(apply func() error) {
	b.isReplacingData = true
	store, relaunch := b.data, b.relaunch
	time.AfterFunc(relaunchDelay, func() {
		b.mx.Lock()
		n := b.node
		b.node = nil
		b.clients = make(map[string]struct{})
		b.mx.Unlock()
		if stopper, ok := n.(interface{ Stop() }); ok {
			stopper.Stop()
		}
		store.Close()
		if err := apply(); err != nil {
			log.Errorf("remote: replace data: %v", err)
		}
		relaunch()
	})
}

func (b *BridgeHandler) dropFile(path *string) {
	if *path == "" {
		return
	}
	_ = os.Remove(*path)
	*path = ""
}
