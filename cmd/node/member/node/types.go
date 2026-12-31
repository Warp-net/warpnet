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

package node

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/member/pubsub"
	"github.com/Warp-net/warpnet/core/discovery"
	"github.com/Warp-net/warpnet/core/holepunch"
	"github.com/Warp-net/warpnet/core/mdns"
	"github.com/Warp-net/warpnet/core/meshrelay"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/rating"
	"github.com/Warp-net/warpnet/core/video"
	"github.com/Warp-net/warpnet/core/wallet"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database/datastore"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type DiscoveryHandler interface {
	DiscoveryHandlerStream(pi warpnet.WarpAddrInfo)
	Run(n discovery.DiscoveryInfoStorer) error
	Event() <-chan warpnet.PeerEvent
	Close()
}

type MDNSStarterCloser interface {
	Start(n mdns.NodeConnector)
	Close()
}

type MeshRelayStarterCloser interface {
	Start(n meshrelay.NodeConnector)
	Close()
}

type HolePunchRunCloser interface {
	Run(n holepunch.NodeConnector)
	Close()
}

type PubSubProvider interface {
	SubscribeUserUpdate(userId string) (err error)
	UnsubscribeUserUpdate(userId string) (err error)
	Run(m pubsub.PubsubServerNodeConnector)
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) (err error)
	PublishReport(ev event.ReportEvent) error
	Close() error
	Gossip() *pubsub.CoreGossip
}

type UserFetcher interface {
	Get(userId string) (user domain.User, err error)
	Update(userId string, newUser domain.User) (domain.User, error)
	GetByNodeID(nodeID string) (user domain.User, err error)
}

type DistributedHashTableCloser interface {
	FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) (ch <-chan warpnet.WarpAddrInfo)
	BootstrapNodes() []warpnet.WarpAddrInfo
	Close()
}

type NodeProvider interface {
	datastore.Datastore
	BlocklistExponential(peerId []byte) error
	BlocklistPermanent(peerId []byte) error
	BlocklistRemove(peerId []byte) error
}

type StatsProvider interface {
	datastore.Datastore
}

// RatingProvider is the local storage the rating replica is built on.
type RatingProvider interface {
	Get(ctx context.Context, key datastore.Key) ([]byte, error)
	Has(ctx context.Context, key datastore.Key) (bool, error)
	GetSize(ctx context.Context, key datastore.Key) (int, error)
	Query(ctx context.Context, q datastore.Query) (datastore.Results, error)
	Put(ctx context.Context, key datastore.Key, value []byte) error
	Delete(ctx context.Context, key datastore.Key) error
	Sync(ctx context.Context, prefix datastore.Key) error
	Close() error
}

// WalletProvider is the payment engine as this node holds it: what the
// wallet handlers ask of it, and the process it has to stop.
type VideoEditor interface {
	EncodeFrames(b []byte, samples []int, watermark []byte) ([]domain.VideoFrame, error)
	ScoreFrames(original, suspect []byte, sales [][]domain.VideoFrame) ([]video.FrameMatch, error)
}

type WalletProvider interface {
	Address(ctx context.Context, seed string) (string, error)
	Balance(ctx context.Context, address string) (wallet.Account, error)
	Transfer(ctx context.Context, seed, asset, to, amount string) (string, error)
	Export(ctx context.Context, seed string) (address, privateKey string, err error)
	History(ctx context.Context, address, asset string, limit int) ([]wallet.Transfer, error)
	Stake(ctx context.Context, seed, amount string) (string, error)
	Unstake(ctx context.Context, seed, amount string) (string, error)
	Withdraw(ctx context.Context, seed string) (string, error)
	Pay(ctx context.Context, seed string, s wallet.Sponsorship) (wallet.Payment, error)
	Payment(ctx context.Context, s wallet.Sponsorship, since time.Time) (wallet.PaymentState, error)
	Quote(ctx context.Context, seed string, s wallet.Sponsorship) (wallet.Quote, error)
	IsPaid(ctx context.Context, txId string, s wallet.Sponsorship) (wallet.Receipt, error)
	IsAvailable(ctx context.Context) bool
	Token() string
	Decimals() uint8
	Network() string
	Splitter() string
	Splitters() []string
	MaxFeePercent() uint64
	IsEnabled() bool
	Enable()
	Close()
}

// WalletAddressProvider is what this node keeps of the wallet addresses
// its peers published.
type WalletAddressProvider interface {
	SetAddress(chain, userId, address string) error
	ListAddresses(chain string, limit *uint64, cursor *string) ([]domain.WalletAddress, string, error)
}

// PeersRatings is how this node rates its peers: the engine writes it,
// and this node's modules read what follows from it.
type PeersRatings interface {
	Rate(peerID warpnet.WarpPeerID, tier rating.Tier)
	ConnTag(peerID warpnet.WarpPeerID) int
	GossipScore(peerID warpnet.WarpPeerID) float64
	RateMultiplier(peerID warpnet.WarpPeerID) float64
	IsAllowedInDHT(peerID warpnet.WarpPeerID) bool
	IsMediaAllowed(peerID warpnet.WarpPeerID) bool
}

// PeerRater listens to what the modules saw the peers do and rates them.
type PeerRater interface {
	Listen(sources ...<-chan warpnet.PeerEvent)
	View(peerID warpnet.WarpPeerID) (domain.NodeRating, error)
	Own() (domain.NodeRating, error)
	Close() error
}

// TrustCircle places authors in the owner's trust circle, refreshed between
// Start and Close.
type TrustCircle interface {
	Trust(userId string) domain.Trust
	Start()
	Close()
}

// RatingStorer is the replicated record store the rating engine writes to.
type RatingStorer interface {
	Put(recs ...domain.RatingRecord) error
	List(peerID string) ([]domain.RatingRecord, error)
	PeerIDs() ([]string, error)
	DeleteExpired(dimension string, beforeBucket int64) error
	OnPut(hook func(domain.RatingRecord))
	OnDelete(hook func(domain.RatingRecord))
	Close() error
}

type AuthProvider interface {
	GetOwner() domain.Owner
	PrivateKey() ed25519.PrivateKey
	SetOwner(o domain.Owner) (domain.Owner, error)
	SessionToken() string
	GetRecoveryPhrase(login, password string) (string, error)
	GetFirstNodePrivateKey() ed25519.PrivateKey
	ListNodePrivateKeys() []ed25519.PrivateKey
	DeriveNodePrivateKey() (ed25519.PrivateKey, error)
	ListSimpleNodePrivateKeys() ([]ed25519.PrivateKey, error)
	IsSimpleNodeId(login, password string) (bool, error)
	SetNodePrivateKey(key ed25519.PrivateKey) error
	SetNodeIdChanges(chain []domain.NodeIdChange) error
}

type OrderProvider interface {
	Get(tweetId, buyerId string) (domain.Order, error)
	Save(o domain.Order) error
	CountConfirmed(buyerId string, from, to time.Time) (int, error)
	Delete(tweetId, buyerId string) error
	IsPayerTaken(payer string, buyerNodeIds []string) (bool, error)
	ListByBuyer(buyerId string) ([]domain.Order, error)
}

type UserProvider interface {
	Create(user domain.User) (domain.User, error)
	Delete(userId string) error
	GetByNodeID(nodeID string) (user domain.User, err error)
	Get(userId string) (user domain.User, err error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
	Update(userId string, newUser domain.User) (updatedUser domain.User, err error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
	GetBatch(userIds ...string) (users []domain.User, err error)
	CreateWithTTL(user domain.User, ttl time.Duration) (domain.User, error)
	WhoToFollow(network string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

type AliasesProvider interface {
	GetAliases() (aliases []domain.Alias, err error)
	SetAlias(alias domain.Alias) error
	DeleteAlias(nodeId string) error
	GetNodeIDs() (ids []string, err error)
}

type ClientNodeStreamer interface {
	ClientStream(nodeId string, path string, data any) (_ []byte, err error)
	IsRunning() bool
}

type FollowStorer interface {
	GetFollowersCount(userId string) (uint64, error)
	GetFollowingsCount(userId string) (uint64, error)
	Follow(fromUserId, toUserId string) error
	Unfollow(fromUserId, toUserId string) error
	GetFollowers(userId string, limit *uint64, cursor *string) ([]domain.ID, string, error)
	GetFollowings(userId string, limit *uint64, cursor *string) ([]domain.ID, string, error)
	IsFollowing(ownerId, otherUserId string) bool
	IsFollower(ownerId, otherUserId string) bool
	AddFollowRequest(targetUserId, followerId string) error
	RemoveFollowRequest(targetUserId, followerId string) error
	ListFollowRequests(targetUserId string, limit *uint64, cursor *string) ([]domain.ID, string, error)
}

type Storer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
	Get(key local_store.DatabaseKey) ([]byte, error)
	GetExpiration(key local_store.DatabaseKey) (uint64, error)
	GetSize(key local_store.DatabaseKey) (int64, error)
	Sync() error
	IsClosed() bool
	InnerDB() *local_store.WarpDB
	SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error
	Set(key local_store.DatabaseKey, value []byte) error
	Delete(key local_store.DatabaseKey) error
	Path() string
	Stats() map[string]string
	IsFirstRun() bool
}

type StatsStorer interface {
	Increment(key datastore.Key) error
	Decrement(key datastore.Key) error
	GetAggregatedStat(key datastore.Key, perNodeCap uint64) (uint64, error)
	Close() error
}

type BlocksProvider interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
	Block(blockerId string, blockeeId string) error
	List(blockerId string, limit *uint64, cursor *string) ([]string, string, error)
	Unblock(blockerId string, blockeeId string) error
}

type BookmarkProvider interface {
	Bookmark(userId string, tweetId string, ownerUserId string) error
	List(userId string, limit *uint64, cursor *string) ([]domain.Bookmark, string, error)
	Unbookmark(userId string, tweetId string) error
}

type DeliveryProvider interface {
	DeliveryStatuses(ids ...string) (domain.DeliveryStatuses, error)
}

type ChatProvider interface {
	CreateChat(chatId *string, ownerId string, otherUserId string) (domain.Chat, error)
	CreateMessage(msg domain.ChatMessage) (domain.ChatMessage, error)
	DeleteChat(chatId string) error
	DeleteMessage(chatId string, id string) error
	GetChat(chatId string) (chat domain.Chat, err error)
	GetMessage(chatId string, id string) (domain.ChatMessage, error)
	GetUserChats(userId string, limit *uint64, cursor *string) ([]domain.Chat, string, error)
	ListMessages(chatId string, limit *uint64, cursor *string) ([]domain.ChatMessage, string, error)
	IsParticipants(ownerId string, otherUserId string) bool
}

type FilterProvider interface {
	AddKeyword(userId string, filterId string, kw domain.FilterKeyword) (domain.FilterKeyword, error)
	Create(userId string, f domain.Filter) (domain.Filter, error)
	Delete(userId string, filterId string) error
	DeleteKeyword(userId string, keywordId string) error
	Get(userId string, filterId string) (domain.Filter, error)
	List(userId string, limit *uint64, cursor *string) ([]domain.Filter, string, error)
	Update(userId string, f domain.Filter) (domain.Filter, error)
	UpdateKeyword(userId string, kw domain.FilterKeyword) (domain.FilterKeyword, error)
}

type ReactionsProvider interface {
	React(tweetId string, userId string, emoji string, isTransitive bool) (reactionsNum uint64, err error)
	Reacted(userId string, limit *uint64, cursor *string) ([]domain.ReactedTweet, string, error)
	Reactors(tweetId string, limit *uint64, cursor *string) (reactors []string, cur string, err error)
	ReactionsCount(tweetId string) (reactionsNum uint64, err error)
	Reaction(tweetId string, userId string) (emoji string, err error)
	Reactions(tweetId string) (reactions map[string]uint64, err error)
	RemoveReacted(userId string, tweetId string) error
	SetReacted(userId string, tweetId string, ownerUserId string) error
	Unreact(tweetId string, userId string, isTransitive bool) (reactionsNum uint64, err error)
}

type MediaProvider interface {
	GetImage(userId string, key string) (domain.Base64Image, error)
	GetVideo(userId string, key string) (domain.Base64Video, error)
	SetForeignImageWithTTL(userId string, key string, img domain.Base64Image) error
	SetForeignVideoWithTTL(userId string, key string, video domain.Base64Video) error
	SetImage(userId string, img domain.Base64Image) (_ domain.ImageKey, err error)
	SetVideo(userId string, video domain.Base64Video) (_ domain.VideoKey, err error)
	DeleteImage(userId string, key string) error
	DeleteVideo(userId string, key string) error
	GetCopy(userId string, key string) (domain.MediaCopy, error)
	SetCopy(userId string, key string, c domain.MediaCopy) error
	ListCopies(userId string, originalKey string) ([]domain.MediaCopy, error)
	SetImageHashes(h domain.TweetImageHashes) error
	ListImageHashes() ([]domain.TweetImageHashes, error)
}

type VoiceProvider interface {
	AddVoice(voice domain.Voice) (domain.Voice, error)
	UpdateVoice(userId, voiceId string, change func(voice *domain.Voice)) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	MoveVoice(userId, voiceId, beforeId string) error
	DeleteVoice(userId, voiceId string) error
	RenameAlbum(userId, speaker, album, title string) error
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	ListKnownVoices() ([]domain.Voice, error)
	SetForeignVoices(userId string, offset int, voices []domain.Voice) error
	ListVoiceOwners(audioKey string) (userIds []string, err error)
	ListCopying(userId string) ([]domain.Voice, error)
	FinishCopying(userId, voiceId string) error
	AddAudio(audioKey string, data []byte) error
	GetAudio(audioKey string) ([]byte, error)
	MarkPlayed(audioKey string) error
	CleanCachedAudio(maxSize int64, maxAge time.Duration) error
	AddUpdates(authorId string, voices []domain.Voice) error
	ListUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	SetAudioTags(nodeId string, signed []byte, ttl time.Duration) error
	DeleteAudioTags(nodeId string) error
	ListAudioTags(after string, maxSize int) (signed [][]byte, next string, err error)
	ListAudioTagsByNodes(nodeIds []string, after string, maxSize int) (signed [][]byte, next string, err error)
}

type VoiceSearcher interface {
	SearchLocal(query string) (event.FoundVoicesResponse, error)
	SearchNetwork(query string) (event.FoundVoicesResponse, error)
	SearchOwn(query string, isLastUnfinished bool) (event.SearchVoicesResponse, error)
	NodeAudioTags(since time.Time, cursor string) (event.NodeAudioTagsResponse, error)
	Holders(audioKey string) (nodeIds []string)
	Start()
	StartPublishing()
	Close()
}

type VoiceLibrary interface {
	Upload(fileName string, data []byte) (voice domain.Voice, isDuplicate bool, err error)
	Voices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	Voice(userId, voiceId string) (domain.Voice, error)
	Audio(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error)
	StoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	Copy(card domain.Voice) (voice domain.Voice, isDuplicate bool, err error)
	AddUpdate(authorId string, voices []domain.Voice) error
	Updates(limit *uint64, cursor *string) (event.VoicesResponse, error)
	SetStatus(voice *domain.Voice) error
	OwnStatus() *domain.Voice
	Status(userId string) (*domain.Voice, error)
	Close()
}

type MutesProvider interface {
	IsMuted(userId string) (bool, error)
	List(limit *uint64, cursor *string) ([]string, string, error)
	Mute(userId string) error
	Unmute(userId string) error
}

type NotificationProvider interface {
	Get(userId string, notificationId string) (domain.Notification, error)
	List(userId string, limit *uint64, cursor *string) ([]domain.Notification, string, error)
	MarkAllRead(userId string) error
	MarkRead(userId string, notificationId string) error
	ReverseList(userId string, cursor *string, limit *uint64) ([]domain.Notification, string, error)
	UnreadCount(userId string) (count uint64, messages []domain.Notification, err error)
}

type PollProvider interface {
	Results(tweetId string, optionsNum int) (votes []uint64, err error)
	Vote(tweetId string, userId string, option int, isTransitive bool) error
	Voted(tweetId string, userId string) (option int, ok bool, err error)
}

type SettingsProvider interface {
	GetGatewaySettings() (domain.GatewaySettings, error)
	GetMeshtasticSettings() (domain.MeshtasticSettings, error)
	GetNetworkSettings() (domain.NetworkSettings, error)
	GetNotificationSettings(userId string) (domain.NotificationSettings, error)
	GetRateLimitSettings() (ratelimit.Settings, error)
	GetSponsoredSettings() (domain.SponsoredSettings, error)
	GetWalletSettings() (domain.WalletSettings, error)
	SetGatewaySettings(s domain.GatewaySettings) error
	SetMeshtasticSettings(s domain.MeshtasticSettings) error
	SetNetworkSettings(s domain.NetworkSettings) error
	SetNotificationSettings(userId string, s domain.NotificationSettings) error
	SetRateLimitSettings(s ratelimit.Settings) error
	SetSponsoredSettings(s domain.SponsoredSettings) error
	SetWalletSettings(s domain.WalletSettings) error
}

type SubscriptionProvider interface {
	Subscribe(selfId string, targetUserId string) error
	Unsubscribe(selfId string, targetUserId string) error
}

type Timeline interface {
	AddTweet(tweet domain.Tweet, isMediaAllowed bool) (domain.Tweet, bool, error)
	BlockTweet(tweetId string) error
	DeleteTweet(authorId string, tweetId string) error
	IngestTweet(recommenderId string, ref domain.Tweet, isMediaAllowed bool) error
	ShareTweet(reason domain.RecommendationReason, authorId string, tweetId string) error
}

type TimelineProvider interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID string, tweetID string) error
	Exists(userID string, tweetID string) (bool, error)
	GetTimeline(string, *uint64, *string) ([]domain.Tweet, string, error)
}

type TweetsProvider interface {
	AddReply(reply domain.Tweet, isTransitive bool) (domain.Tweet, error)
	AppendEdit(edit domain.TweetEdit) (domain.TweetEdit, error)
	Blocklist(tweetId string) error
	Create(_ string, tweet domain.Tweet) (domain.Tweet, error)
	CreateWithTTL(userId string, tweet domain.Tweet, duration time.Duration) (domain.Tweet, error)
	Delete(userID string, tweetID string) error
	DeleteReply(parentID string, replyID string, isTransitive bool) (domain.Tweet, error)
	Get(userID string, tweetID string) (tweet domain.Tweet, err error)
	GetReplies(parentID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	GetReply(parentID string, replyID string) (domain.Tweet, error)
	GetUserReplies(userID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	GetViewsCount(tweetId string) (uint64, error)
	IsBlocklisted(tweetId string) bool
	List(string, *uint64, *string) ([]domain.Tweet, string, error)
	NewRetweet(tweet domain.Tweet, isTransitive bool) (_ domain.Tweet, err error)
	Pin(userId string, tweetId string) (domain.Tweet, error)
	RecordView(tweetId, viewerId string, isTransitive bool) (uint64, error)
	RepliesCount(tweetId string) (reactionsNum uint64, err error)
	Retweeters(tweetId string, limit *uint64, cursor *string) (_ []string, cur string, err error)
	RetweetsCount(tweetId string) (uint64, error)
	TweetsCount(userId string) (uint64, error)
	UnRetweet(retweetedByUserID string, tweetId string, isTransitive bool) error
	Unpin(userId string, tweetId string) (domain.Tweet, error)
	Update(tweet domain.Tweet) error
	UpdateReply(parentID string, reply domain.Tweet) error
}
