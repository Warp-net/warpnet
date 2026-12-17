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
	"context"
	"crypto/ed25519"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	k_nearest_nodes "github.com/anacrolix/dht/v2/k-nearest-nodes"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/traversal"
	"github.com/anacrolix/torrent/bencode"
)

const (
	traversalAlpha = 5
	maxValueSize   = 1000
)

var (
	errValueNotFound  = errors.New("mainline: value not found")
	errValueTooLarge  = errors.New("mainline: value is larger than 1000 bytes")
	errValueNotStored = errors.New("mainline: no DHT node stored the value")
)

type storageNode struct {
	addr  krpc.NodeAddr
	token string
}

type storedRecord struct {
	records []peerRecord
	seq     int64
}

type traversalResult struct {
	value   *storedRecord
	closest []storageNode
}

func traverse(ctx context.Context, s *dht.Server, pub [32]byte, salt []byte) traversalResult {
	target := bep44.MakeMutableTarget(pub, salt)

	var (
		mx  sync.Mutex
		res traversalResult
	)
	op := traversal.Start(traversal.OperationInput{
		Alpha:  traversalAlpha,
		Target: target,
		DoQuery: func(ctx context.Context, addr krpc.NodeAddr) traversal.QueryResult {
			reply := s.Get(ctx, dht.NewAddr(addr.UDP()), target, nil, dht.QueryRateLimiting{WaitOnRetries: true})
			if v, ok := decodeValue(reply, pub, salt); ok {
				mx.Lock()
				if res.value == nil || v.seq > res.value.seq {
					res.value = &v
				}
				mx.Unlock()
			}
			tqr := reply.TraversalQueryResult(addr)
			tqr.ClosestData, _ = tqr.ClosestData.(string)
			if tqr.ClosestData == nil {
				tqr.ResponseFrom = nil
			}
			return tqr
		},
		NodeFilter: s.TraversalNodeFilter,
	})
	nodes, err := s.TraversalStartingNodes()
	if err == nil {
		op.AddNodes(nodes)
	}
	select {
	case <-op.Stalled():
	case <-ctx.Done():
	}
	op.Stop()

	op.Closest().Range(func(elem k_nearest_nodes.Elem) {
		token, _ := elem.Data.(string)
		res.closest = append(res.closest, storageNode{addr: elem.Addr.ToNodeAddr(), token: token})
	})
	return res
}

func getFrom(ctx context.Context, s *dht.Server, nodes []storageNode, pub [32]byte, salt []byte, seq *int64) (storedRecord, bool) {
	target := bep44.MakeMutableTarget(pub, salt)

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		best  storedRecord
		found bool
	)
	for _, n := range nodes {
		wg.Go(func() {
			reply := s.Get(ctx, dht.NewAddr(n.addr.UDP()), target, seq, dht.QueryRateLimiting{WaitOnRetries: true})
			v, ok := decodeValue(reply, pub, salt)
			if !ok {
				return
			}
			mx.Lock()
			if !found || v.seq > best.seq {
				best, found = v, true
			}
			mx.Unlock()
		})
	}
	wg.Wait()
	return best, found
}

func put(ctx context.Context, s *dht.Server, key ed25519.PrivateKey, salt []byte, rec peerRecord, maxAge time.Duration) error {
	var pub [32]byte
	copy(pub[:], key.Public().(ed25519.PublicKey))

	found := traverse(ctx, s, pub, salt)
	merged, err := mergeRecords(found.value, rec, maxAge)
	if err != nil {
		return err
	}
	if err := store(ctx, s, key, salt, found.closest, merged); err != nil {
		return err
	}
	check, ok := getFrom(ctx, s, found.closest, pub, salt, nil)
	if !ok || hasRecord(check.records, rec) {
		return nil
	}
	merged, err = mergeRecords(&check, rec, maxAge)
	if err != nil {
		return err
	}
	return store(ctx, s, key, salt, found.closest, merged)
}

func store(ctx context.Context, s *dht.Server, key ed25519.PrivateKey, salt []byte, nodes []storageNode, v storedRecord) error {
	var pub [32]byte
	copy(pub[:], key.Public().(ed25519.PublicKey))
	item := bep44.Put{V: v.records, K: &pub, Salt: salt, Seq: v.seq}
	item.Sign(key)

	var (
		wg     sync.WaitGroup
		mx     sync.Mutex
		stored int
	)
	for _, n := range nodes {
		wg.Go(func() {
			if s.Put(ctx, dht.NewAddr(n.addr.UDP()), item, n.token, dht.QueryRateLimiting{WaitOnRetries: true}).ToError() != nil {
				return
			}
			mx.Lock()
			stored++
			mx.Unlock()
		})
	}
	wg.Wait()
	if stored == 0 {
		return errValueNotStored
	}
	return nil
}

func mergeRecords(prev *storedRecord, rec peerRecord, maxAge time.Duration) (storedRecord, error) {
	now := time.Now()
	merged := storedRecord{records: []peerRecord{rec}, seq: now.UnixMilli()}
	if len(bencode.MustMarshal(merged.records)) > maxValueSize {
		return storedRecord{}, errValueTooLarge
	}
	if prev == nil {
		return merged, nil
	}
	merged.seq = max(merged.seq, prev.seq+1)

	older := make([]peerRecord, 0, len(prev.records))
	for _, r := range prev.records {
		isExpired := now.Sub(time.UnixMilli(r.Time)) > maxAge
		if string(r.ID) != string(rec.ID) && !isExpired {
			older = append(older, r)
		}
	}
	sort.Slice(older, func(i, j int) bool { return older[i].Time > older[j].Time })
	for _, r := range older {
		merged.records = append(merged.records, r)
		if len(bencode.MustMarshal(merged.records)) > maxValueSize {
			merged.records = merged.records[:len(merged.records)-1]
			break
		}
	}
	return merged, nil
}

func hasRecord(records []peerRecord, rec peerRecord) bool {
	for _, r := range records {
		if string(r.ID) == string(rec.ID) && r.Time == rec.Time {
			return true
		}
	}
	return false
}

func decodeValue(reply dht.QueryResult, pub [32]byte, salt []byte) (storedRecord, bool) {
	r := reply.Reply.R
	if reply.ToError() != nil || r == nil || r.Seq == nil || len(r.V) == 0 || r.K != pub {
		return storedRecord{}, false
	}
	if !bep44.Verify(pub[:], salt, *r.Seq, r.V, r.Sig[:]) {
		return storedRecord{}, false
	}
	var records []peerRecord
	if err := bencode.Unmarshal(r.V, &records); err != nil || len(records) == 0 {
		return storedRecord{}, false
	}
	return storedRecord{records: records, seq: *r.Seq}, true
}
