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
	"sync"

	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	pathDataLocation = "data-location"
	pathDataExport   = "data-export"
	pathDataImport   = "data-import"
	pathDataDelete   = "data-delete"

	dataChunkSize = 1 << 20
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

type dataHandler struct {
	mx          sync.Mutex
	store       DataStore
	replace     chan<- func() error
	export      *os.File
	exportSize  int64
	upload      *os.File
	uploaded    int64
	isReplacing bool
}

func (b *BridgeHandler) AttachData(store DataStore, replace chan<- func() error) {
	b.data = &dataHandler{store: store, replace: replace}
}

func (d *dataHandler) handle(req event.Message) json.RawMessage {
	if d == nil {
		return newErrorResp(errNoDataStore.Error())
	}
	d.mx.Lock()
	defer d.mx.Unlock()
	if d.isReplacing {
		return newErrorResp(errDataRestarting.Error())
	}

	var (
		out any
		err error
	)
	switch req.Destination {
	case pathDataLocation:
		out = d.store.Path()
	case pathDataExport:
		out, err = d.exportChunk(req.Body)
	case pathDataImport:
		out, err = d.importChunk(req.Body)
	case pathDataDelete:
		out = d.replaceWith(d.store.Erase)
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

func (d *dataHandler) exportChunk(body json.RawMessage) (resp dataExportResponse, err error) {
	var req dataExportRequest
	if err = json.Unmarshal(body, &req); err != nil {
		return resp, err
	}
	if req.Offset == 0 {
		discard(&d.export)
		if d.export, err = os.CreateTemp(filepath.Dir(d.store.Path()), "export-*.zip"); err != nil {
			return resp, err
		}
		if err = d.store.Export(d.export); err == nil {
			d.exportSize, err = d.export.Seek(0, io.SeekEnd)
		}
		if err != nil {
			discard(&d.export)
			return resp, err
		}
	}
	if d.export == nil {
		return resp, errChunkOutOfOrder
	}

	chunk := make([]byte, dataChunkSize)
	n, err := d.export.ReadAt(chunk, req.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		discard(&d.export)
		return resp, err
	}
	if req.Offset+int64(n) >= d.exportSize {
		discard(&d.export)
	}
	return dataExportResponse{Size: d.exportSize, Chunk: chunk[:n]}, nil
}

func (d *dataHandler) importChunk(body json.RawMessage) (_ string, err error) {
	var req dataImportRequest
	if err = json.Unmarshal(body, &req); err != nil {
		return "", err
	}
	if req.Offset == 0 {
		discard(&d.upload)
		if d.upload, err = os.CreateTemp(filepath.Dir(d.store.Path()), "import-*.zip"); err != nil {
			return "", err
		}
		d.uploaded = 0
	}
	if d.upload == nil || req.Offset != d.uploaded {
		discard(&d.upload)
		return "", errChunkOutOfOrder
	}
	n, err := d.upload.Write(req.Chunk)
	d.uploaded += int64(n)
	if err != nil {
		discard(&d.upload)
		return "", err
	}
	if !req.IsLast {
		return dataReceived, nil
	}

	archivePath := d.upload.Name()
	err = d.upload.Close()
	d.upload = nil
	if err == nil {
		err = d.store.CheckArchive(archivePath)
	}
	if err != nil {
		_ = os.Remove(archivePath)
		return "", err
	}
	return d.replaceWith(func() error {
		defer func() { _ = os.Remove(archivePath) }()
		return d.store.Import(archivePath)
	}), nil
}

func (d *dataHandler) replaceWith(apply func() error) string {
	d.isReplacing = true
	d.replace <- apply
	return dataRelaunch
}

func discard(f **os.File) {
	if *f == nil {
		return
	}
	_ = (*f).Close()
	_ = os.Remove((*f).Name())
	*f = nil
}
