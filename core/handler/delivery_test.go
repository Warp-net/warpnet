//nolint:all
package handler

import (
	"errors"
	"strconv"
	"testing"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type stubDeliveryRepo struct {
	statuses map[string]domain.DeliveryStatus
	err      error
	asked    []string
}

func (s *stubDeliveryRepo) DeliveryStatuses(ids ...string) (map[string]domain.DeliveryStatus, error) {
	s.asked = ids
	out := map[string]domain.DeliveryStatus{}
	for _, id := range ids {
		if status, ok := s.statuses[id]; ok {
			out[id] = status
		}
	}
	return out, s.err
}

func TestStreamGetDeliveryHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamGetDeliveryHandler(&stubDeliveryRepo{})([]byte("{"), nil)
		require.Error(t, err)
	})

	t.Run("too many ids", func(t *testing.T) {
		ids := make([]domain.ID, deliveryIdsLimit+1)
		for i := range ids {
			ids[i] = strconv.Itoa(i)
		}
		repo := &stubDeliveryRepo{}
		buf, _ := json.Marshal(event.GetDeliveryEvent{Ids: ids})
		_, err := StreamGetDeliveryHandler(repo)(buf, nil)
		require.Error(t, err)
		require.Nil(t, repo.asked, "the store is not read")
	})

	t.Run("repo error", func(t *testing.T) {
		buf, _ := json.Marshal(event.GetDeliveryEvent{Ids: []domain.ID{"m1"}})
		_, err := StreamGetDeliveryHandler(&stubDeliveryRepo{err: errors.New("boom")})(buf, nil)
		require.Error(t, err)
	})

	t.Run("known ids only", func(t *testing.T) {
		repo := &stubDeliveryRepo{statuses: map[string]domain.DeliveryStatus{
			"r1": domain.DeliveryStatusDelivered,
			"m1": domain.DeliveryStatusPending,
		}}
		buf, _ := json.Marshal(event.GetDeliveryEvent{Ids: []domain.ID{"r1", "m1", "x"}})
		resp, err := StreamGetDeliveryHandler(repo)(buf, nil)
		require.NoError(t, err)
		require.Equal(t, event.GetDeliveryResponse{Statuses: map[domain.ID]domain.DeliveryStatus{
			"r1": domain.DeliveryStatusDelivered,
			"m1": domain.DeliveryStatusPending,
		}}, resp)
	})
}
