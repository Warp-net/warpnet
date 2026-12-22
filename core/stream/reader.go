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

package stream

import (
	"bytes"
	"crypto/sha256"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	lru "github.com/hashicorp/golang-lru/v2"
	log "github.com/sirupsen/logrus"
)

const (
	readWait        = time.Second
	readAnswersHeld = 128
)

type ReadStreamer interface {
	GenericStream(nodeId string, path WarpRoute, data any) ([]byte, error)
}

type readKey struct {
	nodeId string
	body   [sha256.Size]byte
}

type reader struct {
	streamer ReadStreamer
	path     WarpRoute
	answers  *lru.Cache[readKey, []byte]
}

func NewReader(streamer ReadStreamer, path WarpRoute) *reader {
	answers, _ := lru.New[readKey, []byte](readAnswersHeld)
	return &reader{streamer: streamer, path: path, answers: answers}
}

func (r *reader) Read(nodeId string, body []byte) ([]byte, error) {
	type result struct {
		answer []byte
		err    error
	}
	var (
		key  = readKey{nodeId: nodeId, body: sha256.Sum256(body)}
		sent = bytes.Clone(body)
		done = make(chan result, 1)
	)
	go func() {
		answer, err := r.streamer.GenericStream(nodeId, r.path, sent)
		if err != nil {
			log.Debugf("stream: read %s from %s: %v", r.path, nodeId, err)
			r.answers.Remove(key)
		} else {
			r.answers.Add(key, answer)
		}
		done <- result{answer, err}
	}()

	select {
	case res := <-done:
		return res.answer, res.err
	case <-time.After(readWait):
	}
	if answer, ok := r.answers.Get(key); ok {
		return answer, nil
	}
	return nil, warpnet.ErrNodeIsOffline
}
