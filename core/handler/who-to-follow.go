package handler

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

// suggestedUserTTL bounds how long a gateway suggestion stays in the users
// store, so suggestions cannot pile up there.
const suggestedUserTTL = 24 * time.Hour

var recommendedNetworks = []string{
	warpnet.WarpnetName,
	bridge.MastodonNetwork,
	bridge.ThreadsNetwork,
	bridge.NostrNetwork,
}

type WhoToFollowAuthStorer interface {
	GetOwner() domain.Owner
}

type WhoToFollowFollowsLister interface {
	GetFollowings(userId string, limit *uint64, cursor *string) ([]string, string, error)
}

type WhoToFollowUserStorer interface {
	Create(user domain.User) (domain.User, error)
	CreateWithTTL(user domain.User, ttl time.Duration) (domain.User, error)
	Get(userId string) (user domain.User, err error)
	Update(userId string, newUser domain.User) (updatedUser domain.User, err error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
	WhoToFollow(network string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

type WhoToFollowStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

func StreamGetWhoToFollowHandler(
	authRepo WhoToFollowAuthStorer,
	userRepo WhoToFollowUserStorer,
	followRepo WhoToFollowFollowsLister,
	streamer WhoToFollowStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetWhoToFollowEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		cursors := ev.Cursors
		if len(cursors) == 0 && ev.Cursor != nil && *ev.Cursor != "" {
			cursors = map[string]string{warpnet.WarpnetName: *ev.Cursor}
		}

		// Bridged accounts reach this node only from the gateway's suggestions.
		if ev.UserId == streamer.NodeInfo().OwnerId && len(cursors) == 0 {
			go refreshSuggestions(userRepo, ev.GetAllUsersEvent, streamer)
		}

		if len(cursors) == 0 {
			cursors = make(map[string]string, len(recommendedNetworks))
			for _, network := range recommendedNetworks {
				cursors[network] = ""
			}
		}

		followingsLimit := uint64(80) //nolint:mnd    // TODO limit?
		followings, _, err := followRepo.GetFollowings(authRepo.GetOwner().UserId, &followingsLimit, nil)
		if err != nil {
			log.Errorf("get who to follow handler: get followers %v", err)
		}

		followedUsers := map[string]struct{}{}
		for _, followingId := range followings {
			followedUsers[followingId] = struct{}{}
		}

		owner := authRepo.GetOwner()

		profile, err := userRepo.Get(ev.UserId)
		if err != nil {
			log.Errorf("get who to follow handler: get user %v", err)
			profile = domain.User{
				Id:       owner.UserId,
				Username: owner.Login,
				Network:  warpnet.WarpnetName,
				NodeId:   owner.NodeId,
			}
		}

		var (
			g    errgroup.Group
			mx   sync.Mutex
			resp = event.WhoToFollowResponse{
				Networks: make(map[string]event.UsersResponse, len(cursors)),
			}
		)
		for network, cursor := range cursors {
			g.Go(func() error {
				users, next, err := userRepo.WhoToFollow(network, ev.Limit, &cursor)
				if err != nil {
					return err
				}

				whotofollow := make([]domain.User, 0, len(users))
				latestByNode := make(map[string]int, len(users))
				for _, user := range users {
					if user.IsOffline { // exclude offline
						continue
					}
					if bridge.IsFederatedWarpnet(user) {
						continue
					}

					if strings.Contains(user.Id, owner.UserId) || user.NodeId == owner.NodeId { // exclude me
						continue
					}
					// if profile from Warpnet - don't show other network recommendations
					if profile.Id != owner.UserId && profile.Network != user.Network {
						continue
					}
					if _, ok := followedUsers[user.Id]; ok { // exclude already followed
						continue
					}

					if user.NodeId != "" && !bridge.IsBridged(user.Network) {
						if idx, ok := latestByNode[user.NodeId]; ok {
							if user.CreatedAt.After(whotofollow[idx].CreatedAt) {
								whotofollow[idx] = user
							}
							continue
						}
					}

					latestByNode[user.NodeId] = len(whotofollow)

					whotofollow = append(whotofollow, user)
				}

				mx.Lock()
				resp.Networks[network] = event.UsersResponse{Cursor: next, Users: whotofollow}
				mx.Unlock()
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}

		resp.UsersResponse = resp.Networks[warpnet.WarpnetName]
		if resp.Users == nil {
			resp.Users = []domain.User{}
		}
		return resp, nil
	}
}

func refreshSuggestions(userRepo WhoToFollowUserStorer, ev event.GetAllUsersEvent, streamer WhoToFollowStreamer) {
	users, err := requestSuggestions(streamer, ev)
	if err != nil {
		log.Errorf("get who to follow handler: fediverse users: %v", err)
		return
	}
	storeSuggestions(userRepo, users, streamer.NodeInfo())
}

func requestSuggestions(streamer WhoToFollowStreamer, ev event.GetAllUsersEvent) ([]domain.User, error) {
	resp, err := streamer.GenericStream(bridge.GatewayNodeID(), event.PUBLIC_GET_WHOTOFOLLOW, ev)
	if err != nil {
		return nil, fmt.Errorf("stream: %w", err)
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(resp, &possibleError); possibleError.Message != "" {
		return nil, fmt.Errorf("error response: %w", possibleError)
	}

	var usersResp event.UsersResponse
	if err := json.Unmarshal(resp, &usersResp); err != nil {
		return nil, fmt.Errorf("unmarshal users response: %w %s", err, resp)
	}
	return usersResp.Users, nil
}

func storeSuggestions(userRepo WhoToFollowUserStorer, users []domain.User, ownNodeInfo warpnet.NodeInfo) {
	userIdentity := identity.NewIdentity(userRepo)
	for _, user := range users {
		if user.IsOffline {
			continue
		}
		// A record pointing back to this node would later make it request itself.
		if user.NodeId == ownNodeInfo.ID.String() || user.Id == ownNodeInfo.OwnerId {
			continue
		}
		if user.NodeId == bridge.GatewayNodeID() || bridge.IsBridgedUserID(user.Id) {
			_, _ = userRepo.CreateWithTTL(user, suggestedUserTTL)
			continue
		}

		user.NodeIdChangeKey = nil // only the user's own node tells it
		_, _ = userRepo.Create(user)
		local, err := userRepo.Get(user.Id)
		if err != nil {
			continue
		}
		// Only a signed chain moves the NodeId of a user the gateway tells about.
		if len(user.NodeIdChanges) > 0 {
			if updated, err := userIdentity.UpdateNodeId(user); err == nil {
				local = updated
			}
		}
		if local.IsOffline {
			_, _ = userRepo.Update(user.Id, domain.User{IsOffline: false, RoundTripTime: local.RoundTripTime})
		}
	}
}
