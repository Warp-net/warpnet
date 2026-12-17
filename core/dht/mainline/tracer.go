/*

Warpnet - Decentralized Social Network
Copyright (C) 2026 Vadim Filin, https://github.com/Warp-net,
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

package mainline

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

type traceEvent string

const (
	eventNATDetected     traceEvent = "nat_detected"
	eventRecordPublished traceEvent = "record_published"
	eventRecordFound     traceEvent = "record_found"
	eventBoardWritten    traceEvent = "board_written"
	eventBoardRead       traceEvent = "board_read"
	eventKnockWritten    traceEvent = "knock_written"
	eventKnockSeen       traceEvent = "knock_seen"
	eventMailboxPolled   traceEvent = "mailbox_polled"
	eventDirectDial      traceEvent = "direct_dial"
	eventPunchStart      traceEvent = "punch_start"
	eventPunchEnd        traceEvent = "punch_end"
	eventTraffic         traceEvent = "traffic"
)

var traceHeader = []string{
	"time", "event", "local", "remote", "local_nat", "remote_nat", "duration_ms", "result", "detail",
}

type traceRow struct {
	event     traceEvent
	remote    string
	remoteNAT natType
	duration  time.Duration
	result    string
	detail    string
}

type tracer struct {
	mx     sync.Mutex
	file   *os.File
	writer *csv.Writer
	local  string
}

func newTracer(path string) (*tracer, error) {
	t := &tracer{}
	if path == "" {
		return t, nil
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	t.file, t.writer = f, csv.NewWriter(f)
	if st.Size() == 0 {
		_ = t.writer.Write(traceHeader)
		t.writer.Flush()
	}
	return t, nil
}

func (t *tracer) trace(localNAT natType, r traceRow) {
	if r.remote == "" {
		log.Infof("mainline: %s: %s, took %s %s", r.event, r.result, r.duration.Round(time.Millisecond), r.detail)
	} else {
		log.Infof(
			"mainline: %s: %s, peer %s (%s), took %s %s",
			r.event, r.result, r.remote, r.remoteNAT, r.duration.Round(time.Millisecond), r.detail,
		)
	}
	t.mx.Lock()
	defer t.mx.Unlock()
	if t.writer == nil {
		return
	}
	_ = t.writer.Write([]string{
		time.Now().UTC().Format(time.RFC3339Nano), string(r.event), t.local, r.remote,
		string(localNAT), string(r.remoteNAT), strconv.FormatInt(r.duration.Milliseconds(), 10), r.result, r.detail,
	})
	t.writer.Flush()
}

func (t *tracer) close() error {
	t.mx.Lock()
	defer t.mx.Unlock()
	if t.file == nil {
		return nil
	}
	t.writer.Flush()
	err := t.file.Close()
	t.file, t.writer = nil, nil
	return err
}
