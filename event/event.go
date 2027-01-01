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

package event

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/Warp-net/warpnet/domain"
	json "github.com/json-iterator/go"
	"github.com/libp2p/go-libp2p/core/peer"
)

const (
	// Accepted is the verbatim JSON body the middleware writes when a
	// handler signals plain success. Plain string (not a named type) so
	// the middleware's response type switch hits the `case string` arm
	// and writes the bytes as-is; with a named type it would fall through
	// to the JSON encoder and be re-emitted as a quoted string literal.
	Accepted            string = `{"code":0,"message":"Accepted"}`
	InternalRoutePrefix string = "/internal"
	EndCursor           string = "end"

	RateLimitErrorCode int = 5001

	// ReportsTopic is the global gossip topic that carries Report events
	// from members to moderators. Single source of truth: both
	// cmd/node/member/pubsub and cmd/node/moderator/pubsub must use this
	// constant so they cannot drift.
	ReportsTopic         = "/warpnet/reports/0.0.0"
	ModerationVotesTopic = "/warpnet/moderation/votes/0.0.0"

	// VerdictQuorum is the fewest distinct signed votes a verdict must carry
	// before a member applies it.
	VerdictQuorum = 3

	ModerationReasonUnavailable = "content unavailable for review"

	ErrVerdictSignatureInvalid = "moderation verdict signature invalid"
	ErrVerdictNoQuorum         = "moderation verdict lacks a quorum of signed votes"
)

// ChatCreatedResponse defines model for ChatCreatedResponse.
type ChatCreatedResponse = domain.Chat

type GetChatResponse = domain.Chat

// ChatMessageResponse defines model for ChatMessageResponse.
type ChatMessageResponse = domain.ChatMessage

// ChatMessagesResponse defines model for ChatMessagesResponse.
type ChatMessagesResponse struct {
	ChatId   domain.ID            `json:"chat_id"`
	Cursor   string               `json:"cursor"`
	Messages []domain.ChatMessage `json:"messages"`
}

// ChatsResponse defines model for ChatsResponse.
type ChatsResponse struct {
	Chats  []domain.Chat `json:"chats"`
	Cursor string        `json:"cursor"`
	UserId domain.ID     `json:"user_id"`
}

// DeleteChatEvent defines model for DeleteChatEvent.
type DeleteChatEvent struct {
	ChatId domain.ID `json:"chat_id"`
}

// DeleteDeviceEvent defines model for DeleteDeviceEvent.
type DeleteDeviceEvent struct {
	NodeId domain.ID `json:"node_id"`
}

// DeviceInfo is the wire-safe view of a paired device for the Settings
// screen: no pairing token, so an already-paired device reading its
// sibling list cannot learn another device's credential.
type DeviceInfo struct {
	NodeId     string    `json:"node_id"`
	Platform   string    `json:"platform"`
	CreatedAt  time.Time `json:"created_at"`
	LastActive time.Time `json:"last_active"`
}

// GetDevicesResponse defines model for GetDevicesResponse.
type GetDevicesResponse struct {
	Devices []DeviceInfo `json:"devices"`
}

// DeleteMessageEvent defines model for DeleteMessageEvent.
type DeleteMessageEvent = GetMessageEvent

// DeleteTweetEvent defines model for DeleteTweetEvent.
type DeleteTweetEvent = GetTweetEvent

// GetDeliveryEvent defines model for GetDeliveryEvent.
type GetDeliveryEvent struct {
	Ids []domain.ID `json:"ids"`
}

// GetDeliveryResponse defines model for GetDeliveryResponse.
type GetDeliveryResponse struct {
	Statuses domain.DeliveryStatuses `json:"statuses"`
}

// ErrorEvent defines model for ErrorEvent.
type ErrorEvent struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ErrorResponse defines model for ErrorResponse.
type ResponseError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e ResponseError) Error() string {
	return e.Message
}

// FollowingsResponse defines model for FollowingsResponse.
type FollowingsResponse struct {
	Cursor       string      `json:"cursor"`
	Followings   []domain.ID `json:"followings"`
	FollowerId   domain.ID   `json:"follower_id"`
	IsMutualOnly bool        `json:"is_mutual_only,omitempty"`
}

// ImportTwitterArchiveResponse defines model for ImportTwitterArchiveResponse.
type ImportTwitterArchiveResponse struct {
	ImportedTweets int `json:"imported_tweets"`
	ImportedImages int `json:"imported_images"`
	SkippedTweets  int `json:"skipped_tweets"`
}

// ImportTweetEvent defines model for ImportTweetEvent.
//
// One pre-parsed original tweet streamed from the remote browser dashboard.
// The browser unzips and filters the X archive client-side (dropping retweets,
// replies, GIFs and videos) and streams only the kept tweets, so the node
// never buffers the whole archive. Images are raw base64 of the still photos
// (at most four), without a data-URL prefix.
type ImportTweetEvent struct {
	Id        string   `json:"id"`
	Text      string   `json:"text"`
	CreatedAt string   `json:"created_at"`
	Images    []string `json:"images,omitempty"`
}

type IsFollowingResponse struct {
	IsFollowing bool `json:"is_following"`
}

type IsFollowerResponse struct {
	IsFollower bool `json:"is_follower"`
}

type FollowersResponse struct {
	Cursor      string      `json:"cursor"`
	FollowingId string      `json:"following_id"`
	Followers   []domain.ID `json:"followers"`
}

// GetAllChatsEvent defines model for GetAllChatsEvent.
type GetAllChatsEvent struct {
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
	UserId domain.ID `json:"user_id"`
}

// GetAllMessagesEvent defines model for GetAllMessagesEvent.
type GetAllMessagesEvent struct {
	OwnerId domain.ID `json:"owner_id"`
	ChatId  domain.ID `json:"chat_id"`
	Cursor  *string   `json:"cursor,omitempty"`
	Limit   *uint64   `json:"limit,omitempty"`
}

// GetAllTweetsEvent defines model for GetAllTweetsEvent.
//
// Two shapes share this event, dispatched on RootId:
//   - timeline/profile: UserId set, RootId empty — returns the user's tweets.
//   - thread replies: RootId set — returns the replies (tweets with a parent)
//     under ParentId within that thread; empty ParentId means the replies
//     hanging directly off RootId. RootUserId is the root tweet author, used
//     to forward the request to their home node when the thread isn't local.
type GetAllTweetsEvent struct {
	Cursor     *string   `json:"cursor,omitempty"`
	Limit      *uint64   `json:"limit,omitempty"`
	UserId     domain.ID `json:"user_id"`
	RootId     domain.ID `json:"root_id,omitempty"`
	ParentId   domain.ID `json:"parent_id,omitempty"`
	RootUserId domain.ID `json:"root_user_id,omitempty"`
}

// GetAllUsersEvent defines model for GetAllUsersEvent.
type GetAllUsersEvent struct {
	Cursor *string `json:"cursor,omitempty"`
	Limit  *uint64 `json:"limit,omitempty"`

	// UserId default owner
	UserId domain.ID `json:"user_id"`
}

type GetWhoToFollowEvent struct {
	GetAllUsersEvent

	Cursors map[string]string `json:"cursors,omitempty"`
}

// GetChatEvent defines model for GetChatEvent.
type GetChatEvent struct {
	ChatId domain.ID `json:"chat_id"`
}

// GetFollowingsEvent defines model for GetFollowingsEvent.
type GetFollowingsEvent = GetFollowersEvent

// GetFollowersEvent defines model for GetFollowersEvent.
type GetFollowersEvent struct {
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
	UserId domain.ID `json:"user_id"`
	// IsMutualOnly asks a node for its owner's followings that follow back.
	IsMutualOnly bool `json:"is_mutual_only,omitempty"`
}

type GetIsFollowingEvent struct {
	UserId domain.ID `json:"user_id"`
}

type GetIsFollowerEvent = GetIsFollowingEvent

// GetReactorsResponse defines model for GetReactorsResponse.
type GetReactorsResponse = UsersResponse

// GetReactionsCountEvent defines model for GetReactionsCountEvent.
type GetReactionsCountEvent struct {
	TweetId domain.ID `json:"tweet_id"`
}

// GetMessageEvent defines model for GetMessageEvent.
type GetMessageEvent struct {
	ChatId domain.ID `json:"chat_id"`
	Id     domain.ID `json:"id"`
}

type GetTweetStatsEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
}

// GetReTweetsCountEvent defines model for GetReTweetsCountEvent.
type GetReTweetsCountEvent = GetReactionsCountEvent

// GetRetweetersResponse defines model for GetRetweetersResponse.
type GetRetweetersResponse = UsersResponse

// GetTimelineEvent defines model for GetTimelineEvent.
type GetTimelineEvent = GetAllTweetsEvent

// GetTweetEvent defines model for GetTweetEvent.
//
// For a reply, the target is stored under its parent tweet's partition. The
// handler resolves it by ParentId, falling back to RootId (they coincide for
// a direct reply to the thread root). Both empty means a top-level tweet.
type GetTweetEvent struct {
	TweetId  domain.ID `json:"tweet_id"`
	UserId   domain.ID `json:"user_id"`
	ParentId domain.ID `json:"parent_id,omitempty"`
	RootId   domain.ID `json:"root_id,omitempty"`
}

// GetUserLinkedEvent defines model for GetUserLinkedEvent.
type GetUserLinkedEvent struct {
	UserId   domain.ID `json:"user_id"`
	Platform string    `json:"platform"`
	Username string    `json:"username"`
}

// GetUserLinkedResponse defines model for GetUserLinkedResponse.
type GetUserLinkedResponse struct {
	Emoji      string `json:"emoji"`
	IsVerified bool   `json:"is_verified"`
}

// GetUserEvent defines model for GetUserEvent.
type GetUserEvent struct {
	UserId domain.ID `json:"user_id"`

	// NodeId optionally names the node to resolve the user from when it is
	// unknown locally (e.g. the node that produced the list the user came from).
	NodeId string `json:"node_id,omitempty"`
}

// GetRatingEvent defines model for GetRatingEvent.
type GetRatingEvent struct {
	NodeId domain.ID `json:"node_id"`
}

// GetRatingResponse defines model for GetRatingResponse.
type GetRatingResponse = domain.NodeRating

// GetTrustEvent defines model for GetTrustEvent.
type GetTrustEvent struct {
	UserIds []domain.ID `json:"user_ids"`
}

// GetTrustResponse defines model for GetTrustResponse.
type GetTrustResponse struct {
	Users map[domain.ID]domain.Trust `json:"users"`
}

// RefuseReservationEvent defines model for RefuseReservationEvent.
type RefuseReservationEvent struct {
	PeerId string `json:"peer_id"`
}

// ReactionEvent defines model for ReactionEvent.
//
// Emoji names the reaction. Clients that predate reactions omit it and
// the node reads them as domain.DefaultReaction.
type ReactionEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
	OwnerId domain.ID `json:"owner_id"`
	Emoji   string    `json:"emoji,omitempty"`
}

// ReactionsCountResponse defines model for ReactionsCountResponse.
//
// Count is the total across every reaction; Reactions breaks it down per
// emoji so a client can repaint the chips without a second round-trip.
type ReactionsCountResponse struct {
	Count     uint64            `json:"count"`
	Reactions map[string]uint64 `json:"reactions,omitempty"`
}

// LoginEvent defines model for LoginEvent.
type LoginEvent struct {
	Password       string `json:"password"` //nolint:gosec
	Username       string `json:"username"`
	NewLogin       string `json:"new_login,omitempty"`
	NewPassword    string `json:"new_password,omitempty"` //nolint:gosec
	RecoveryPhrase string `json:"recovery_phrase,omitempty"`
	IsRecoverable  bool   `json:"is_recoverable,omitempty"`
	IsRestore      bool   `json:"is_restore,omitempty"`
}

// LoginResponse defines model for LoginResponse.
type LoginResponse = domain.AuthNodeInfo

// RestoreEvent defines model for RestoreEvent: an empty UserId only searches
// for the candidates, the picked one's UserId restores it.
type RestoreEvent struct {
	UserId            string `json:"user_id,omitempty"`
	IsUnsignedAllowed bool   `json:"is_unsigned_allowed,omitempty"`
	// IsOldAccount searches by the NodeIds older accounts had too.
	IsOldAccount bool `json:"is_old_account,omitempty"`
}

// RestoreCandidate defines model for RestoreCandidate.
type RestoreCandidate struct {
	User            domain.User `json:"user"`
	PeersCount      int         `json:"peers_count"`
	IsSigned        bool        `json:"is_signed"` // the account's own key names the user
	IsProfileSigned bool        `json:"is_profile_signed"`
	IsOnline        bool        `json:"is_online"` // the old device still answers
}

// RestoreResponse defines model for RestoreResponse: no Candidates means no peer
// knows the account yet. Followings wait for the user to confirm them.
type RestoreResponse struct {
	Candidates         []RestoreCandidate `json:"candidates,omitempty"`
	User               domain.User        `json:"user"`
	TweetsCount        int                `json:"tweets_count"`
	SkippedTweetsCount int                `json:"skipped_tweets_count"` // unsigned ones the user did not allow
	FollowersCount     int                `json:"followers_count"`
	Followings         []domain.User      `json:"followings,omitempty"`
}

// RecoveryPhraseResponse defines model for RecoveryPhraseResponse.
type RecoveryPhraseResponse struct {
	Phrase string `json:"phrase"`
	// IsOnlyForThisDevice: another device can't find the account by the phrase.
	IsOnlyForThisDevice bool `json:"is_only_for_this_device,omitempty"`
	IsSimpleNodeId      bool `json:"is_simple_node_id,omitempty"`
}

// GetRecoveryPhraseEvent defines model for GetRecoveryPhraseEvent.
type GetRecoveryPhraseEvent struct {
	Login    string `json:"login"`
	Password string `json:"password"` //nolint:gosec
}

// LogoutEvent defines model for LogoutEvent.
type LogoutEvent struct {
	Token string `json:"token"`
}

// UpdateEvent defines model for UpdateEvent.
type UpdateEvent struct {
	IsAllowed bool `json:"is_allowed"`
}

// UpdateResponse defines model for UpdateResponse.
type UpdateResponse = domain.UpdateInfo

// MentionEvent defines model for MentionEvent. ParentId is set when the
// mention is in a reply, which is found only under its parent.
type MentionEvent struct {
	UserId   domain.ID `json:"user_id"`
	TweetId  domain.ID `json:"tweet_id"`
	ParentId domain.ID `json:"parent_id,omitempty"`
}

// Message defines model for Message.
type Message struct {
	Body        json.RawMessage `json:"body"`
	MessageId   domain.ID       `json:"message_id"`
	NodeId      domain.ID       `json:"node_id"`
	Destination string          `json:"path"` // TODO change to 'destination'
	Timestamp   time.Time       `json:"timestamp"`
	Version     string          `json:"version"`
	Signature   string          `json:"signature"`
	// BridgeKey is set only on messages to the gateway: the key it acts with
	// for the sender on bridged networks.
	BridgeKey string `json:"bridge_key,omitempty"`
}

// SigningBytes returns the bytes an ed25519 signature covers: the raw body, the
// timestamp as decimal Unix nanoseconds, then the destination route. Senders
// must set Timestamp and Destination first.
func (m Message) SigningBytes() []byte {
	ts := strconv.FormatInt(m.Timestamp.UnixNano(), 10)
	buf := make([]byte, 0, len(m.Body)+len(ts)+len(m.Destination))
	buf = append(buf, m.Body...)
	buf = append(buf, ts...)
	buf = append(buf, m.Destination...)
	return buf
}

// MessageBody defines model for Message.Body.
type MessageBody any

// NewChatEvent defines model for NewChatEvent.
type NewChatEvent struct {
	ChatId      *domain.ID `json:"chat_id,omitempty"`
	OtherUserId domain.ID  `json:"other_user_id"`
	OwnerId     domain.ID  `json:"owner_id"`
}

// NewFollowEvent defines model for NewFollowEvent.
type NewFollowEvent = struct {
	FollowerId  domain.ID `json:"follower_id"`
	FollowingId domain.ID `json:"following_id"`
}

// NewMessageEvent defines model for NewMessageEvent.
type NewMessageEvent = domain.ChatMessage

// NewMessageResponse defines model for NewMessageResponse.
type NewMessageResponse = domain.ChatMessage

// NewRetweetEvent defines model for NewRetweetEvent.
type NewRetweetEvent = domain.Tweet

// NewTweetEvent defines model for NewTweetEvent.
type NewTweetEvent = domain.Tweet

// NewUnfollowEvent defines model for NewUnfollowEvent.
type NewUnfollowEvent = NewFollowEvent

// NewUserEvent defines model for NewUserEvent.
type NewUserEvent = domain.User

// Owner defines model for Owner.
type Owner = domain.Owner

// PollVoteEvent defines model for PollVoteEvent.
//
// Same actor/target convention as ReactionEvent: UserId is the tweet author
// (the routing key), OwnerId is the voter. Option is the zero-based index
// into the tweet's poll options.
type PollVoteEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
	OwnerId domain.ID `json:"owner_id"`
	Option  int       `json:"option"`

	// OptionsNum is how many options the voter's copy of the tweet shows.
	// The counters are stored per option index, so it sizes the results the
	// vote replies with on a node that doesn't hold the tweet itself.
	OptionsNum int `json:"options_num"`
}

// GetPollEvent defines model for GetPollEvent.
type GetPollEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
	OwnerId domain.ID `json:"owner_id"`

	// OptionsNum is how many options the caller's copy of the tweet shows.
	// The vote counters are stored per option index, so the reader needs it
	// to know how many to fetch.
	OptionsNum int `json:"options_num"`
}

// PollResultsResponse defines model for PollResultsResponse.
type PollResultsResponse struct {
	TweetId domain.ID `json:"tweet_id"`

	// Votes holds the vote count per option, in option order.
	Votes      []uint64 `json:"votes"`
	TotalVotes uint64   `json:"total_votes"`

	// VotedOption is the option the requesting user picked, nil if they
	// haven't voted.
	VotedOption *int `json:"voted_option,omitempty"`
}

// ReTweetsCountResponse defines model for ReTweetsCountResponse.
type ReTweetsCountResponse = ReactionsCountResponse

// TweetsResponse defines model for TweetsResponse.
type TweetsResponse struct {
	Cursor string         `json:"cursor"`
	Tweets []domain.Tweet `json:"tweets"`
	UserId domain.ID      `json:"user_id"`
}

// TweetStatsResponse defines model for TweetStatsResponse.
//
// Reactions is the per-emoji breakdown of ReactionsCount. MyReaction is the
// emoji the node's own owner put on the tweet ("" when they haven't
// reacted) — it is always answered from the local store, so it stays
// correct even when the counts come from the author's node.
type TweetStatsResponse struct {
	TweetId        domain.ID         `json:"tweet_id"`
	RetweetsCount  uint64            `json:"retweets_count"`
	ReactionsCount uint64            `json:"reactions_count"`
	RepliesCount   uint64            `json:"replies_count"`
	ViewsCount     uint64            `json:"views_count"`
	Reactions      map[string]uint64 `json:"reactions,omitempty"`
	// Always emitted, empty string included: an absent key is how a client
	// tells an old node (which knows nothing of reactions) from this node
	// saying "you haven't reacted".
	MyReaction string `json:"my_reaction"`
}

type IDsResponse struct {
	Cursor string      `json:"cursor"`
	Users  []domain.ID `json:"users"`
}

// UnreactionEvent defines model for UnreactionEvent.
type UnreactionEvent = ReactionEvent

// ViewEvent defines model for ViewEvent.
// UserId is the tweet author's id; ViewerId is the viewer's id.
type ViewEvent struct {
	TweetId  domain.ID `json:"tweet_id"`
	UserId   domain.ID `json:"user_id"`
	ViewerId domain.ID `json:"viewer_id"`
}

// ViewsCountResponse defines model for ViewsCountResponse.
type ViewsCountResponse = ReactionsCountResponse

// UnretweetEvent defines model for UnretweetEvent.
type UnretweetEvent struct {
	TweetId     domain.ID `json:"tweet_id"`
	RetweeterId domain.ID `json:"retweeter_id"`
}

// UsersResponse defines model for UsersResponse.
type UsersResponse struct {
	Cursor string        `json:"cursor"`
	Users  []domain.User `json:"users"`
}

// WhoToFollowResponse keeps the Warpnet page in UsersResponse for clients that
// predate Networks.
type WhoToFollowResponse struct {
	UsersResponse

	Networks map[string]UsersResponse `json:"networks"`
}

// UserStatusResponse defines model for UserStatusResponse.
type UserStatusResponse struct {
	UserId   domain.ID  `json:"user_id"`
	IsOnline bool       `json:"is_online"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

type UploadImageEvent struct {
	// Image mime type + "," + base64
	Image1 string `json:"image1"`
	Image2 string `json:"image2"`
	Image3 string `json:"image3"`
	Image4 string `json:"image4"`
}

type UploadImageResponse struct {
	Key1 string `json:"key1"`
	Key2 string `json:"key2"`
	Key3 string `json:"key3"`
	Key4 string `json:"key4"`
}

type GetImageEvent struct {
	UserId string `json:"user_id"`
	// Image mime type + "," + base64
	Key string `json:"key"`
}

type GetImageResponse struct {
	// Image mime type + "," + base64
	File string `json:"file"`
}

// UploadVideoEvent defines model for UploadVideoEvent.
type UploadVideoEvent struct {
	Video     string `json:"video"`
	Thumbnail string `json:"thumbnail,omitempty"`
}

// UploadVideoResponse defines model for UploadVideoResponse.
type UploadVideoResponse struct {
	Key          string `json:"key"`
	ThumbnailKey string `json:"thumbnail_key,omitempty"`
}

// GetVideoEvent defines model for GetVideoEvent.
type GetVideoEvent struct {
	UserId   string `json:"user_id"`
	Key      string `json:"key"`
	Deferred bool   `json:"deferred,omitempty"`
}

// GetVideoResponse defines model for GetVideoResponse.
type GetVideoResponse struct {
	File     string `json:"file"`
	Size     int64  `json:"size,omitempty"`
	Deferred bool   `json:"deferred,omitempty"`
}

type UploadVoiceEvent struct {
	FileName string `json:"file_name"`
	Data     []byte `json:"data"`
}

type UploadVoiceResponse struct {
	Voice       domain.Voice `json:"voice"`
	IsDuplicate bool         `json:"is_duplicate,omitempty"`
}

type EditVoiceEvent struct {
	VoiceId domain.ID `json:"voice_id"`
	Speaker string    `json:"speaker"`
	Title   string    `json:"title"`
	Album   string    `json:"album,omitempty"`
}

type RenameAlbumEvent struct {
	Speaker string `json:"speaker"`
	Album   string `json:"album"`
	Title   string `json:"title"`
}

type DeleteAlbumEvent struct {
	Speaker string `json:"speaker"`
	Album   string `json:"album"`
}

type VoiceUpdateEvent struct {
	UserId domain.ID      `json:"user_id"`
	Voices []domain.Voice `json:"voices"`
}

type GetVoiceUpdatesEvent struct {
	Limit  *uint64 `json:"limit,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
}

type SetVoiceStatusEvent struct {
	Voice *domain.Voice `json:"voice,omitempty"`
}

type GetVoiceStatusEvent struct {
	UserId domain.ID `json:"user_id"`
}

type VoiceStatusResponse struct {
	UserId domain.ID     `json:"user_id"`
	Voice  *domain.Voice `json:"voice,omitempty"`
}

type MoveVoiceEvent struct {
	VoiceId  domain.ID `json:"voice_id"`
	BeforeId domain.ID `json:"before_id,omitempty"`
}

type DeleteVoiceEvent struct {
	VoiceId domain.ID `json:"voice_id"`
}

type GetVoicesEvent struct {
	UserId domain.ID `json:"user_id"`
	Limit  *uint64   `json:"limit,omitempty"`
	Cursor *string   `json:"cursor,omitempty"`
}

type VoicesResponse struct {
	UserId domain.ID      `json:"user_id"`
	Voices []domain.Voice `json:"voices"`
	Total  int            `json:"total"`
	Cursor string         `json:"cursor"`

	IsOffline bool `json:"is_offline,omitempty"`
}

type GetVoiceEvent struct {
	UserId  domain.ID `json:"user_id"`
	VoiceId domain.ID `json:"voice_id"`
}

type CopyVoiceEvent struct {
	Voice domain.Voice `json:"voice"`
}

type CopyVoiceResponse struct {
	Voice       domain.Voice `json:"voice"`
	IsDuplicate bool         `json:"is_duplicate,omitempty"`
}

type GetVoiceAudioEvent struct {
	UserId   domain.ID `json:"user_id"`
	AudioKey string    `json:"audio_key"`
	Offset   int64     `json:"offset"`
}

type VoiceAudioResponse struct {
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Data   []byte `json:"data"`
}

type ChallengeEvent struct {
	Coordinates []ChallengeSample `json:"samples"`
}
type ChallengeSample struct {
	DirStack  []int `json:"dir_stack"` // every index is level and value is dir num
	FileStack []int `json:"file_stack"`
	Nonce     int64 `json:"nonce"`
}

type ChallengeResponse struct {
	Solutions []ChallengeSolution `json:"solutions"`
}

type ChallengeSolution struct {
	Challenge string `json:"challenge"`
	Signature string `json:"signature"`
}

type ValidationEvent struct {
	ValidatedNodeID domain.ID      `json:"validated_node_id"`
	SelfHashHex     string         `json:"self_hash_hex"`
	Challenge       ChallengeEvent `json:"challenge"`
	User            *domain.User   `json:"user"`
}

type ValidationResult int

func (vr ValidationResult) String() string {
	if vr == 0 {
		return "invalid"
	}
	return "valid"
}

const (
	Invalid ValidationResult = iota
	Valid
)

type ValidationResultEvent struct {
	Result      ValidationResult `json:"result"`
	Reason      *string          `json:"reason,omitempty"`
	ValidatedID domain.ID        `json:"validated_id"`
	ValidatorID domain.ID        `json:"validator_id"`
}

type ModerationEvent struct {
	NodeID   domain.ID                   `json:"node_id"`
	UserID   domain.ID                   `json:"user_id"`
	Type     domain.ModerationObjectType `json:"type"`
	ObjectID *domain.ID                  `json:"object_id,omitempty"`
}

type SearchVoicesEvent struct {
	Query     string `json:"query"`
	IsNetwork bool   `json:"is_network,omitempty"`
}

type FoundVoicesResponse struct {
	Near      []domain.Voice `json:"near"`
	Network   []domain.Voice `json:"network"`
	IsLimited bool           `json:"is_limited,omitempty"`
}

type SearchVoicesResponse struct {
	Voices []domain.Voice `json:"voices"`
}

// ReportEvent is published by a member node on the reports pubsub topic
// when a user clicks Report in the UI. It carries enough for a moderator
// to fetch the actual offending content (TargetNodeID is a routing hint
// so the moderator can hit the owner's node directly instead of looking
// it up via PUBLIC_GET_USER).
//
// ObjectID is the tweet id for Type == ModerationTweetType and is nil
// when Type == ModerationUserType (the user itself is the target).
type ReportEvent struct {
	Type         domain.ModerationObjectType `json:"type"`
	TargetUserID domain.ID                   `json:"target_user_id"`
	TargetNodeID domain.ID                   `json:"target_node_id"`
	ObjectID     *domain.ID                  `json:"object_id,omitempty"`
	Reason       string                      `json:"reason"`
	// Reporter identity, stamped by the reporter's node at publish time so
	// the moderator can return the verdict to it.
	ReporterID     domain.ID `json:"reporter_id,omitempty"`
	ReporterNodeID domain.ID `json:"reporter_node_id,omitempty"`
	// SignedRecord is the reported object as the reporter's node keeps it,
	// signed by its author's node.
	SignedRecord *domain.SignedRecord `json:"signed_record,omitempty"`
}

// ReportID derives a stable identifier of this report from its content, so
// independent moderators correlate their votes on the same round without any
// new wire field. Identical re-reports collapse into one round by construction.
func (e ReportEvent) ReportID() string {
	objectID := ""
	if e.ObjectID != nil {
		objectID = string(*e.ObjectID)
	}
	h := sha256.New()
	for _, p := range []string{
		e.Type.String(),
		string(e.TargetUserID),
		string(e.TargetNodeID),
		objectID,
		e.Reason,
		string(e.ReporterID),
		string(e.ReporterNodeID),
		e.SignedRecord.Hash(),
	} {
		// Length prefix keeps adjacent fields from ever aliasing each other.
		h.Write([]byte(strconv.Itoa(len(p))))
		h.Write([]byte{':'})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

type ModerationVerdictEvent struct {
	Type     domain.ModerationObjectType `json:"type"`
	Verdict  domain.ModerationResult     `json:"verdict"`
	Reason   *string                     `json:"reason,omitempty"`
	Model    domain.ModelType            `json:"model"`
	UserID   domain.ID                   `json:"user_id"`
	ObjectID *domain.ID                  `json:"object_id,omitempty"`
	// ModeratorID is the peer id of the moderator that issued this
	// verdict. Carried inside the payload (rather than read from the
	// stream connection) because the verdict reaches the receiver via
	// pubsub → SelfStream, and the loopback connection's RemotePeer
	// would be the local node, not the moderator.
	ModeratorID domain.ID `json:"moderator_id,omitempty"`
	// ReporterID is set only on the reporter-bound delivery; empty on the
	// isolation broadcast. The handler keys on it to notify only the reporter.
	ReporterID domain.ID `json:"reporter_id,omitempty"`
	// Votes are the round's countdown votes, each signed by its voter,
	// so a receiver recounts the round instead of trusting the chair.
	// The chair signature leaves them out: every vote carries its own.
	Votes []VerdictVote `json:"votes,omitempty"`
	// SignedRecord is the text the votes judged, signed by its author's
	// node: a receiver checks that the author wrote it.
	SignedRecord *domain.SignedRecord `json:"signed_record,omitempty"`
	TimeAt       time.Time            `json:"time_at,omitzero"`
	// Signature is base64(ed25519) over SigningBytes, produced with the
	// chair moderator's node key. The verifying pubkey is recovered from
	// ModeratorID, so a verdict is only valid for the peer that claims it.
	Signature string `json:"signature,omitempty"`
}

// signingBytes returns the canonical bytes the verdict signature covers.
// Explicit length-prefixed concatenation (rather than re-marshalled JSON) so
// signer and verifier agree byte-for-byte even across versions that add
// unrelated fields.
func (e ModerationVerdictEvent) signingBytes() []byte {
	reason := ""
	if e.Reason != nil {
		reason = *e.Reason
	}
	objectID := ""
	if e.ObjectID != nil {
		objectID = string(*e.ObjectID)
	}
	parts := make([]string, 0, 10)
	parts = append(parts,
		e.Type.String(),
		strconv.FormatBool(bool(e.Verdict)),
		reason,
		string(e.Model),
		string(e.UserID),
		objectID,
		string(e.ModeratorID),
		string(e.ReporterID),
		strconv.FormatInt(e.TimeAt.UnixNano(), 10),
		e.SignedRecord.Hash(),
	)
	return lengthPrefixed(parts)
}

func lengthPrefixed(parts []string) []byte {
	buf := make([]byte, 0, 256)
	for _, p := range parts {
		buf = append(buf, strconv.Itoa(len(p))...)
		buf = append(buf, ':')
		buf = append(buf, p...)
	}
	return buf
}

// Signed returns a stamped and signed copy of the verdict. It returns the
// verdict rather than mutating one in place so a caller cannot end up
// shipping an unsigned event by dropping the result on the floor.
func (e ModerationVerdictEvent) Signed(privKey ed25519.PrivateKey) ModerationVerdictEvent {
	e.TimeAt = time.Now().UTC()
	if len(privKey) == 0 {
		return e
	}
	e.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(privKey, e.signingBytes()))
	return e
}

// Verify checks the verdict signature against pubKey. It is the mirror of
// Sign, so the canonical signing bytes stay private to this package.
func (e ModerationVerdictEvent) Verify(pubKey ed25519.PublicKey) error {
	return verifySignature(pubKey, e.signingBytes(), e.Signature)
}

func verifySignature(pubKey ed25519.PublicKey, msg []byte, signature string) error {
	// ed25519.Verify panics on a key of the wrong size, which a peer id of
	// another key type yields.
	if len(pubKey) != ed25519.PublicKeySize {
		return ResponseError{Message: ErrVerdictSignatureInvalid}
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pubKey, msg, sig) {
		return ResponseError{Message: ErrVerdictSignatureInvalid}
	}
	return nil
}

// VerdictVote is one voter's signed result on the verdict's subject.
type VerdictVote struct {
	ModeratorID domain.ID               `json:"moderator_id"`
	Result      domain.ModerationResult `json:"result"`
	Signature   string                  `json:"signature"`
}

// MajorityResult is the countdown rule moderator rounds and members share:
// FAIL only on a strict majority.
func MajorityResult(failCount, total int) domain.ModerationResult {
	if failCount*2 > total {
		return domain.FAIL
	}
	return domain.OK
}

// voteSigningBytes binds a vote to the verdict's subject and the text that was
// judged, not to the round id: that id hashes the reporter, whom the followers broadcast hides.
func (e ModerationVerdictEvent) voteSigningBytes(moderatorID domain.ID, result domain.ModerationResult) []byte {
	objectID := ""
	if e.ObjectID != nil {
		objectID = string(*e.ObjectID)
	}
	return lengthPrefixed([]string{
		"vote",
		e.Type.String(),
		string(e.UserID),
		objectID,
		string(moderatorID),
		strconv.FormatBool(bool(result)),
		e.SignedRecord.Hash(),
	})
}

// SignVote signs moderatorID's result on the subject (Type, UserID,
// ObjectID, SignedRecord) of e.
func (e ModerationVerdictEvent) SignVote(
	privKey ed25519.PrivateKey, moderatorID domain.ID, result domain.ModerationResult,
) string {
	if len(privKey) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(privKey, e.voteSigningBytes(moderatorID, result)))
}

// VerifyQuorum recounts the verdict from its votes: at least
// VerdictQuorum distinct voters, each verified against its own peer id, and
// their strict-majority result equal to the verdict. Duplicate and
// unverifiable votes do not count. The publisher need not be among them:
// a backup cut by the odd-count trim may carry the round.
func (e ModerationVerdictEvent) VerifyQuorum() error {
	counted := make(map[domain.ID]struct{}, len(e.Votes))
	failCount := 0
	for _, b := range e.Votes {
		if _, dup := counted[b.ModeratorID]; dup {
			continue
		}
		voterKey, err := readPublicKey(b.ModeratorID)
		if err != nil {
			continue
		}
		msg := e.voteSigningBytes(b.ModeratorID, b.Result)
		if verifySignature(voterKey, msg, b.Signature) != nil {
			continue
		}
		counted[b.ModeratorID] = struct{}{}
		if !bool(b.Result) {
			failCount++
		}
	}
	if len(counted) < VerdictQuorum || MajorityResult(failCount, len(counted)) != e.Verdict {
		return ResponseError{Message: ErrVerdictNoQuorum}
	}
	return nil
}

// readPublicKey takes the key out of a node id, which carries it.
func readPublicKey(nodeId domain.ID) (ed25519.PublicKey, error) {
	id, err := peer.Decode(nodeId)
	if err != nil {
		return nil, err
	}
	key, err := id.ExtractPublicKey()
	if err != nil {
		return nil, err
	}
	return key.Raw()
}

type GetNotificationsEvent struct {
	Cursor *string `json:"cursor,omitempty"`
	Limit  *uint64 `json:"limit,omitempty"`
}

// GetNotificationEvent defines model for GetNotificationEvent.
type GetNotificationEvent struct {
	NotificationId domain.ID `json:"notification_id"`
}

// GetNotificationResponse defines model for GetNotificationResponse.
type GetNotificationResponse = domain.Notification

// MarkNotificationReadEvent flips a single notification's read flag.
type MarkNotificationReadEvent struct {
	NotificationId domain.ID `json:"notification_id"`
}

// GetNotificationSettingsEvent defines model for GetNotificationSettingsEvent.
type GetNotificationSettingsEvent struct{}

// GetNotificationSettingsResponse defines model for GetNotificationSettingsResponse.
type GetNotificationSettingsResponse = domain.NotificationSettings

// UpdateNotificationSettingsEvent defines model for UpdateNotificationSettingsEvent.
type UpdateNotificationSettingsEvent = domain.NotificationSettings

// GetGatewaySettingsEvent defines model for GetGatewaySettingsEvent.
type GetGatewaySettingsEvent struct{}

// GetGatewaySettingsResponse defines model for GetGatewaySettingsResponse.
type GetGatewaySettingsResponse = domain.GatewaySettings

// UpdateGatewaySettingsEvent defines model for UpdateGatewaySettingsEvent.
type UpdateGatewaySettingsEvent = domain.GatewaySettings

// GetSponsoredSettingsEvent defines model for GetSponsoredSettingsEvent.
type GetSponsoredSettingsEvent struct{}

// GetSponsoredSettingsResponse defines model for GetSponsoredSettingsResponse.
type GetSponsoredSettingsResponse = domain.SponsoredSettings

// UpdateSponsoredSettingsEvent defines model for UpdateSponsoredSettingsEvent.
type UpdateSponsoredSettingsEvent = domain.SponsoredSettings

// GetNetworkSettingsEvent defines model for GetNetworkSettingsEvent.
type GetNetworkSettingsEvent struct{}

// GetNetworkSettingsResponse defines model for GetNetworkSettingsResponse.
type GetNetworkSettingsResponse = domain.NetworkSettings

// UpdateNetworkSettingsEvent defines model for UpdateNetworkSettingsEvent.
type UpdateNetworkSettingsEvent = domain.NetworkSettings

// GetWalletSettingsEvent defines model for GetWalletSettingsEvent.
type GetWalletSettingsEvent struct{}

// GetWalletSettingsResponse defines model for GetWalletSettingsResponse.
type GetWalletSettingsResponse = domain.WalletSettings

// UpdateWalletSettingsEvent defines model for UpdateWalletSettingsEvent.
type UpdateWalletSettingsEvent = domain.WalletSettings

// GetMeshtasticSettingsEvent defines model for GetMeshtasticSettingsEvent.
type GetMeshtasticSettingsEvent struct{}

// GetMeshtasticSettingsResponse defines model for GetMeshtasticSettingsResponse.
type GetMeshtasticSettingsResponse = domain.MeshtasticSettings

// UpdateMeshtasticSettingsEvent defines model for UpdateMeshtasticSettingsEvent.
type UpdateMeshtasticSettingsEvent = domain.MeshtasticSettings

// BookmarkEvent defines model for BookmarkEvent.
type BookmarkEvent struct {
	UserId      domain.ID `json:"user_id"`
	TweetId     domain.ID `json:"tweet_id"`
	OwnerUserId domain.ID `json:"owner_user_id"`
}

// UnbookmarkEvent defines model for UnbookmarkEvent.
type UnbookmarkEvent struct {
	UserId  domain.ID `json:"user_id"`
	TweetId domain.ID `json:"tweet_id"`
}

// GetBookmarksEvent defines model for GetBookmarksEvent.
type GetBookmarksEvent struct {
	UserId domain.ID `json:"user_id"`
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
}

// BookmarkItem mirrors domain.Bookmark on the wire.
type BookmarkItem struct {
	UserId      domain.ID `json:"user_id"`
	TweetId     domain.ID `json:"tweet_id"`
	OwnerUserId domain.ID `json:"owner_user_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// GetBookmarksResponse defines model for GetBookmarksResponse.
type GetBookmarksResponse struct {
	Items  []BookmarkItem `json:"items"`
	Cursor string         `json:"cursor"`
}

// GetReactionsEvent defines model for GetReactionsEvent.
type GetReactionsEvent = GetBookmarksEvent

// GetReactionsResponse defines model for GetReactionsResponse.
type GetReactionsResponse = GetBookmarksResponse

// PinTweetEvent defines model for PinTweetEvent.
type PinTweetEvent struct {
	UserId  domain.ID `json:"user_id"`
	TweetId domain.ID `json:"tweet_id"`
}

// UnpinTweetEvent defines model for UnpinTweetEvent.
type UnpinTweetEvent = PinTweetEvent

// BlockEvent defines model for BlockEvent.
type BlockEvent struct {
	BlockerId domain.ID `json:"blocker_id"`
	BlockeeId domain.ID `json:"blockee_id"`
}

// UnblockEvent defines model for UnblockEvent.
type UnblockEvent = BlockEvent

// GetBlocksEvent defines model for GetBlocksEvent.
type GetBlocksEvent struct {
	UserId domain.ID `json:"user_id"`
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
}

// GetBlocksResponse defines model for GetBlocksResponse.
type GetBlocksResponse struct {
	Ids    []domain.ID `json:"ids"`
	Cursor string      `json:"cursor"`
}

// MuteEvent defines model for MuteEvent.
type MuteEvent struct {
	MuteeId domain.ID `json:"mutee_id"`
}

// UnmuteEvent defines model for UnmuteEvent.
type UnmuteEvent = MuteEvent

// GetMutesEvent defines model for GetMutesEvent.
type GetMutesEvent struct {
	Cursor *string `json:"cursor,omitempty"`
	Limit  *uint64 `json:"limit,omitempty"`
}

// GetMutesResponse defines model for GetMutesResponse.
type GetMutesResponse = GetBlocksResponse

// GetTweetReactorsEvent defines model for GetTweetReactorsEvent.
type GetTweetReactorsEvent struct {
	TweetId     domain.ID `json:"tweet_id"`
	OwnerUserId domain.ID `json:"owner_user_id"`
	Cursor      *string   `json:"cursor,omitempty"`
	Limit       *uint64   `json:"limit,omitempty"`
}

// GetTweetRetweetersEvent defines model for GetTweetRetweetersEvent.
type GetTweetRetweetersEvent = GetTweetReactorsEvent

// SubscribeUserEvent defines model for SubscribeUserEvent.
type SubscribeUserEvent struct {
	SelfId   domain.ID `json:"self_id"`
	TargetId domain.ID `json:"target_id"`
}

// UnsubscribeUserEvent defines model for UnsubscribeUserEvent.
type UnsubscribeUserEvent = SubscribeUserEvent

// SearchUsersEvent defines model for SearchUsersEvent.
type SearchUsersEvent struct {
	Query  string  `json:"query"`
	Cursor *string `json:"cursor,omitempty"`
	Limit  *uint64 `json:"limit,omitempty"`
}

// SearchUsersResponse defines model for SearchUsersResponse.
type SearchUsersResponse = UsersResponse

// EditTweetEvent defines model for EditTweetEvent. A reply is addressed by
// its parent like in GetTweetEvent: ParentId, falling back to RootId.
type EditTweetEvent struct {
	TweetId  domain.ID `json:"tweet_id"`
	UserId   domain.ID `json:"user_id"`
	ParentId domain.ID `json:"parent_id,omitempty"`
	RootId   domain.ID `json:"root_id,omitempty"`
	Text     string    `json:"text"`
}

// EditTweetResponse defines model for EditTweetResponse.
type EditTweetResponse = domain.Tweet

// GetFollowRequestsEvent defines model for GetFollowRequestsEvent.
type GetFollowRequestsEvent struct {
	UserId domain.ID `json:"user_id"`
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
}

// GetFollowRequestsResponse defines model for GetFollowRequestsResponse.
type GetFollowRequestsResponse struct {
	FollowerIds []domain.ID `json:"follower_ids"`
	Cursor      string      `json:"cursor"`
}

// FollowRequestActionEvent defines model for FollowRequestActionEvent.
// Used for both authorize and reject — the verb is in the path.
type FollowRequestActionEvent struct {
	UserId     domain.ID `json:"user_id"`
	FollowerId domain.ID `json:"follower_id"`
}

// GetFilterEvent defines model for GetFilterEvent.
type GetFilterEvent struct {
	UserId   domain.ID `json:"user_id"`
	FilterId domain.ID `json:"filter_id"`
}

// GetFilterResponse defines model for GetFilterResponse.
type GetFilterResponse = domain.Filter

// GetFiltersEvent defines model for GetFiltersEvent.
type GetFiltersEvent struct {
	UserId domain.ID `json:"user_id"`
	Cursor *string   `json:"cursor,omitempty"`
	Limit  *uint64   `json:"limit,omitempty"`
}

// GetFiltersResponse defines model for GetFiltersResponse.
type GetFiltersResponse struct {
	Filters []domain.Filter `json:"filters"`
	Cursor  string          `json:"cursor"`
}

// NewFilterEvent defines model for NewFilterEvent.
type NewFilterEvent = domain.Filter

// UpdateFilterEvent defines model for UpdateFilterEvent.
type UpdateFilterEvent = domain.Filter

// DeleteFilterEvent defines model for DeleteFilterEvent.
type DeleteFilterEvent struct {
	UserId   domain.ID `json:"user_id"`
	FilterId domain.ID `json:"filter_id"`
}

// AddFilterKeywordEvent defines model for AddFilterKeywordEvent.
type AddFilterKeywordEvent struct {
	UserId    domain.ID `json:"user_id"`
	FilterId  domain.ID `json:"filter_id"`
	Keyword   string    `json:"keyword"`
	WholeWord bool      `json:"whole_word"`
}

// UpdateFilterKeywordEvent defines model for UpdateFilterKeywordEvent.
type UpdateFilterKeywordEvent struct {
	UserId    domain.ID `json:"user_id"`
	KeywordId domain.ID `json:"keyword_id"`
	Keyword   string    `json:"keyword"`
	WholeWord bool      `json:"whole_word"`
}

// DeleteFilterKeywordEvent defines model for DeleteFilterKeywordEvent.
type DeleteFilterKeywordEvent struct {
	UserId    domain.ID `json:"user_id"`
	KeywordId domain.ID `json:"keyword_id"`
}

type GetNotificationsResponse struct {
	Cursor         string                `json:"cursor"`
	UnreadCount    uint64                `json:"unread_count"`
	UnreadMessages []domain.Notification `json:"unread_messages,omitempty"`
	Notifications  []domain.Notification `json:"notifications"`
}

// WalletEvent defines model for WalletEvent.
type WalletEvent struct {
	Limit int    `json:"limit,omitempty"`
	Asset string `json:"asset,omitempty"`
}

// WalletResponse defines model for WalletResponse.
type WalletResponse struct {
	Address     string            `json:"address"`
	Token       string            `json:"token"`
	UsdtBalance string            `json:"usdt_balance"`
	TrxBalance  string            `json:"trx_balance"`
	Staked      string            `json:"staked"`
	Unstaking   []WalletUnstaking `json:"unstaking"`
	Activated   bool              `json:"activated"`
	CreatedAt   int64             `json:"created_at,omitempty"`
	Derivation  string            `json:"derivation"`
	Decimals    uint8             `json:"decimals"`
	Network     string            `json:"network"`
}

// WalletUnstaking defines model for WalletUnstaking.
type WalletUnstaking struct {
	Amount      string `json:"amount"`
	AvailableAt int64  `json:"available_at"`
}

// WalletStakeEvent defines model for WalletStakeEvent.
type WalletStakeEvent struct {
	Amount string `json:"amount"`
}

// WalletStakeResponse defines model for WalletStakeResponse.
type WalletStakeResponse struct {
	Tx string `json:"tx"`
}

// NewOrderEvent defines model for NewOrderEvent.
type NewOrderEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
	Amount  string    `json:"amount,omitempty"`
}

// VerifyOrderEvent defines model for VerifyOrderEvent.
type VerifyOrderEvent struct {
	TweetId domain.ID `json:"tweet_id"`
	UserId  domain.ID `json:"user_id"`
	TxId    string    `json:"tx_id"`
	Nonce   string    `json:"nonce"`
	Payer   string    `json:"payer,omitempty"`
}

// OrderResponse defines model for OrderResponse.
type OrderResponse struct {
	TweetId   domain.ID `json:"tweet_id"`
	TxId      string    `json:"tx_id"`
	Confirmed bool      `json:"confirmed"`
}

// GetOrderQuoteEvent defines model for GetOrderQuoteEvent.
type GetOrderQuoteEvent = NewOrderEvent

// OrderQuoteResponse defines model for OrderQuoteResponse.
type OrderQuoteResponse struct {
	Token          string           `json:"token"`
	FeePercent     uint64           `json:"fee_percent"`
	Fee            string           `json:"fee"`
	Total          string           `json:"total"`
	Balance        string           `json:"balance"`
	TRX            string           `json:"trx"`
	EnergyPrice    int64            `json:"energy_price"`
	BandwidthPrice int64            `json:"bandwidth_price"`
	NetworkFee     string           `json:"network_fee"`
	Steps          []OrderQuoteStep `json:"steps"`
}

// GetCopyBuyerEvent defines model for GetCopyBuyerEvent.
type GetCopyBuyerEvent struct {
	File    string `json:"file"`
	TweetId string `json:"tweet_id,omitempty"`
}

// CopyBuyerResponse defines model for CopyBuyerResponse.
type CopyBuyerResponse struct {
	TweetId          domain.ID `json:"tweet_id"`
	BuyerId          domain.ID `json:"buyer_id"`
	OrderId          string    `json:"order_id"`
	TxId             string    `json:"tx_id"`
	SoldAt           time.Time `json:"sold_at"`
	DailyOrdersCount int       `json:"daily_orders_count"`
	IsPixelMatch     bool      `json:"is_pixel_match"`
	PixelScore       float64   `json:"pixel_score"`
	IsFrameMatch     bool      `json:"is_frame_match"`
	FrameScore       float64   `json:"frame_score"`
	FramesCount      int       `json:"frames_count"`
}

// SponsoredOrdersResponse defines model for SponsoredOrdersResponse.
type SponsoredOrdersResponse struct {
	Orders []domain.Order `json:"orders"`
}

// OrderQuoteStep defines model for OrderQuoteStep.
type OrderQuoteStep struct {
	Kind        string `json:"kind"`
	Energy      int64  `json:"energy"`
	Bandwidth   int64  `json:"bandwidth"`
	Burn        string `json:"burn"`
	Approximate bool   `json:"approximate"`
}

// WalletAddressEvent defines model for WalletAddressEvent.
type WalletAddressEvent struct {
	Chain string `json:"chain"`
	Payer string `json:"payer,omitempty"`
}

// WalletAddressResponse defines model for WalletAddressResponse.
type WalletAddressResponse struct {
	Address  string `json:"address"`
	Chain    string `json:"chain"`
	UserId   string `json:"user_id"`
	Splitter string `json:"splitter,omitempty"`
}

// WalletOwnAddressResponse defines model for WalletOwnAddressResponse.
type WalletOwnAddressResponse struct {
	Address  string `json:"address"`
	Token    string `json:"token"`
	Decimals uint8  `json:"decimals"`
	Network  string `json:"network"`
}

// WalletContact defines model for WalletContact.
type WalletContact struct {
	Address   string `json:"address"`
	UserId    string `json:"user_id"`
	Username  string `json:"username"`
	AvatarKey string `json:"avatar_key,omitempty"`
}

// WalletContactsEvent defines model for WalletContactsEvent.
type WalletContactsEvent struct {
	Force bool `json:"force"`
}

// WalletContactsResponse defines model for WalletContactsResponse.
type WalletContactsResponse struct {
	Contacts []WalletContact `json:"contacts"`
}

// WalletSendEvent defines model for WalletSendEvent.
type WalletSendEvent struct {
	To     string `json:"to"`
	Amount string `json:"amount"`
	Asset  string `json:"asset,omitempty"`
}

// WalletSendResponse defines model for WalletSendResponse.
type WalletSendResponse struct {
	Tx     string `json:"tx"`
	To     string `json:"to"`
	Amount string `json:"amount"`
	Asset  string `json:"asset"`
}

// WalletHistoryItem defines model for WalletHistoryItem.
type WalletHistoryItem struct {
	Tx        string `json:"tx"`
	Asset     string `json:"asset"`
	From      string `json:"from"`
	To        string `json:"to"`
	Value     string `json:"value"`
	Timestamp int64  `json:"timestamp"`
	Incoming  bool   `json:"incoming"`
}

// WalletHistoryResponse defines model for WalletHistoryResponse.
type WalletHistoryResponse struct {
	Transfers []WalletHistoryItem `json:"transfers"`
}

// WalletKeyResponse defines model for WalletKeyResponse.
type WalletKeyResponse struct {
	Address    string `json:"address"`
	PrivateKey string `json:"private_key"`
}
