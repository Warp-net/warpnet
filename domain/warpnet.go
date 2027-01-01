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

package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
)

type ID = string

const (
	maxTweetVoices     = 10
	maxVoiceNameLength = 200
	maxVoiceSize       = 36 << 20
	maxVoiceDuration   = 24 * time.Hour
)

// AuthNodeInfo defines model for AuthNodeInfo.
type AuthNodeInfo struct {
	UserId         string   `json:"user_id"`
	Token          string   `json:"token"`
	PSK            string   `json:"psk"`
	ID             string   `json:"node_id"`
	Addresses      []string `json:"addresses"`
	BootstrapPeers []string `json:"bootstrap_peers"`
	Network        string   `json:"network,omitempty"`
	RecoveryPhrase string   `json:"recovery_phrase,omitempty"`
}

// UpdateInfo defines model for UpdateInfo.
type UpdateInfo struct {
	CurrentVersion string `json:"current_version"`
	NewVersion     string `json:"new_version"`
	ReleaseURL     string `json:"release_url,omitempty"`
	IsInstallable  bool   `json:"is_installable"`
	IsAllowed      bool   `json:"is_allowed"`
}

// Chat defines model for Chat.
type Chat struct {
	CreatedAt   time.Time `json:"created_at"`
	Id          string    `json:"id"`
	OtherUserId string    `json:"other_user_id"`
	OwnerId     string    `json:"owner_id"`
	LastMessage string    `json:"last_message"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type DeliveryStatus string

const (
	DeliveryStatusPending     DeliveryStatus = "pending"
	DeliveryStatusDelivered   DeliveryStatus = "delivered"
	DeliveryStatusExpired     DeliveryStatus = "expired"
	DeliveryStatusUndelivered DeliveryStatus = "undelivered"
)

type DeliveryStatuses map[ID]DeliveryStatus

type ChatMessage struct {
	ChatId     string    `json:"chat_id"`
	CreatedAt  time.Time `json:"created_at"`
	Id         string    `json:"id"`
	ReceiverId string    `json:"receiver_id"`
	SenderId   string    `json:"sender_id"`
	Text       string    `json:"text"`

	// ImageKeys holds the video's still frame as its only entry when VideoKey
	// is set, the same convention tweets use with the first of their image keys.
	ImageKeys []string `json:"image_keys,omitempty"`
	VideoKey  *string  `json:"video_key,omitempty"`

	Status DeliveryStatus `json:"status,omitempty"`
}

func (m ChatMessage) IsEmpty() bool {
	return m.ChatId == "" && m.Id == "" && m.SenderId == "" && m.ReceiverId == "" &&
		m.Text == "" && len(m.ImageKeys) == 0 && m.VideoKey == nil &&
		m.Status == "" && m.CreatedAt.IsZero()
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return e.Message
}

// Identity defines model for Identity.
type Identity struct {
	Owner Owner  `json:"owner"`
	Token string `json:"token"`
	PSK   string `json:"psk"`
}

type Bookmark struct {
	UserId      string    `json:"user_id"`
	TweetId     string    `json:"tweet_id"`
	OwnerUserId string    `json:"owner_user_id"`
	CreatedAt   time.Time `json:"created_at"`
}

type Reaction struct {
	TweetId string `json:"tweet_id"`
	UserId  string `json:"user_id"`
	Emoji   string `json:"emoji,omitempty"`
}

type ReactedTweet struct {
	UserId      string    `json:"user_id"`
	TweetId     string    `json:"tweet_id"`
	OwnerUserId string    `json:"owner_user_id"`
	CreatedAt   time.Time `json:"created_at"`
}

type Owner struct {
	CreatedAt       time.Time `json:"created_at"`
	NodeId          string    `json:"node_id"`
	UserId          string    `json:"user_id"`
	RedundantUserID string    `json:"id"`
	Login           string    `json:"login"`
}

const RetweetPrefix = "RT:"

type Tweet struct {
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	Id           string     `json:"id"`
	ParentId     *string    `json:"parent_id,omitempty"`
	ParentUserId *string    `json:"parent_user_id,omitempty"`

	// RetweetedBy retweeted by user id
	RetweetedBy   *string          `json:"retweeted_by,omitempty"`
	RootId        string           `json:"root_id"`
	Text          string           `json:"text"`
	UserId        string           `json:"user_id"`
	Username      string           `json:"username"`
	ImageKeys     []string         `json:"image_keys,omitempty"`
	ImageHashes   []string         `json:"image_hashes,omitempty"`
	VideoKey      *string          `json:"video_key,omitempty"`
	Voices        []Voice          `json:"voices,omitempty"`
	Network       string           `json:"network"`
	Moderation    *TweetModeration `json:"moderation,omitempty"`
	Pinned        bool             `json:"pinned,omitempty"`
	QuotedTweetId *string          `json:"quoted_tweet_id,omitempty"`
	QuotedUserId  *string          `json:"quoted_user_id,omitempty"`
	Poll          *Poll            `json:"poll,omitempty"`
	Price         *Price           `json:"price,omitempty"`

	Recommendation *TweetRecommendation `json:"recommendation,omitempty"`

	SignedRecord *SignedRecord `json:"signed_record,omitempty"`
}

// SignedRecord is a record in the text its author's node signed.
type SignedRecord struct {
	Body   string `json:"body"`
	NodeId string `json:"node_id"`
	Sig    []byte `json:"sig"`
}

func (r *SignedRecord) Size() int {
	if r == nil {
		return 0
	}
	return len(r.Body) + len(r.NodeId) + len(r.Sig)
}

type RecommendationReason string

const (
	RecommendationLike  RecommendationReason = "like"
	RecommendationReply RecommendationReason = "reply"
)

func (r RecommendationReason) IsValid() bool {
	return r == RecommendationLike || r == RecommendationReply
}

type TweetRecommendation struct {
	Reason RecommendationReason `json:"reason"`
	At     time.Time            `json:"at"`
}

type TweetImageHashes struct {
	UserId  string   `json:"user_id"`
	TweetId string   `json:"tweet_id"`
	Hashes  []string `json:"hashes"`
}

func (t *Tweet) IsReply() bool {
	return t.ParentId != nil && *t.ParentId != ""
}

func (t *Tweet) IsModerated() bool {
	return t.Moderation != nil
}

func (t *Tweet) IsSponsored() bool {
	return t.Price != nil
}

// ValidateVoices tells whether the tweet may carry its voices.
func (t *Tweet) ValidateVoices() error {
	if len(t.Voices) == 0 {
		return nil
	}
	if t.IsSponsored() {
		return ErrSponsoredVoices
	}
	if t.QuotedTweetId != nil && *t.QuotedTweetId != "" {
		return ErrQuoteVoices
	}
	if len(t.Voices) > maxTweetVoices {
		return ErrTooManyVoices
	}
	for _, voice := range t.Voices {
		if voice.UserId != t.UserId {
			return ErrOthersVoice
		}
		if voice.IsCopying {
			return ErrUnfinishedVoice
		}
		if err := voice.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tweet) Teaser() Tweet {
	teaser := *t
	if !t.IsSponsored() {
		return teaser
	}
	teaser.Text = ""
	teaser.ImageKeys = nil
	teaser.VideoKey = nil
	teaser.Voices = nil
	teaser.Poll = nil
	return teaser
}

// Content returns only what the author wrote, without what each node adds itself.
func (t *Tweet) Content() Tweet {
	content := *t
	content.Username, content.Network, content.Pinned = "", "", false
	content.Moderation, content.Recommendation, content.SignedRecord = nil, nil, nil
	return content
}

const PriceDecimals = 6

type Price struct {
	Amount string   `json:"amount"`
	Units  *big.Int `json:"units"`
}

func (p *Price) IsPositive() bool {
	return p != nil && p.Units != nil && p.Units.Sign() > 0
}

func (p *Price) UnmarshalJSON(data []byte) error {
	var wire struct {
		Units *big.Int `json:"units"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*p = Price{Units: wire.Units}
	if wire.Units != nil {
		p.Amount = p.decimal()
	}
	return nil
}

func (p *Price) decimal() string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(PriceDecimals), nil)
	amount := new(big.Rat).SetFrac(p.Units, scale).FloatString(PriceDecimals)
	return strings.TrimRight(strings.TrimRight(amount, "0"), ".")
}

type Order struct {
	TweetId     string    `json:"tweet_id"`
	AuthorId    string    `json:"author_id"`
	BuyerId     string    `json:"buyer_id"`
	BuyerNodeId string    `json:"buyer_node_id,omitempty"`
	Payer       string    `json:"payer,omitempty"`
	Nonce       string    `json:"nonce"`
	TxId        string    `json:"tx_id"`
	Confirmed   bool      `json:"confirmed"`
	Tweet       *Tweet    `json:"tweet,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	// What the buyer agreed to pay and where, kept so a retry pays the same
	// thing, and when a payment of it was last sent.
	Amount        string    `json:"amount,omitempty"`
	AuthorAddress string    `json:"author_address,omitempty"`
	Splitter      string    `json:"splitter,omitempty"`
	SentAt        time.Time `json:"sent_at,omitzero"`
}

func (o *Order) ID() string {
	sum := sha256.Sum256([]byte(o.TweetId + "/" + o.BuyerId + "/" + o.Nonce))
	return hex.EncodeToString(sum[:])
}

const (
	OrderLimit       = 10
	OrderLimitWindow = time.Hour

	// A payment this soon after a stake change is held to the gentler threshold:
	// the buyer was checked just before the change and was still paying.
	MinStakeChangeWindow = 10 * time.Minute
)

type Poll struct {
	Options   []string  `json:"options"`
	ExpiresAt time.Time `json:"expires_at"`
}

// IsClosed reports whether the poll has stopped accepting votes.
func (p *Poll) IsClosed() bool {
	return p != nil && !p.ExpiresAt.IsZero() && time.Now().After(p.ExpiresAt)
}

type ModelType string

const LLAMAGuard3 ModelType = "LlamaGuard3"

type TweetEdit struct {
	Id              string    `json:"id"`
	OriginalTweetId string    `json:"original_tweet_id"`
	UserId          string    `json:"user_id"`
	Text            string    `json:"text"`
	EditedAt        time.Time `json:"edited_at"`
}

type TweetModeration struct {
	ModeratorID ID               `json:"moderator_id"`
	Model       ModelType        `json:"model"`
	IsOk        ModerationResult `json:"is_ok"`
	Reason      *string          `json:"reason"`
	TimeAt      time.Time        `json:"time_at"`
}

type FilterContext string

const (
	FilterContextHome          FilterContext = "home"
	FilterContextNotifications FilterContext = "notifications"
	FilterContextThread        FilterContext = "thread"
)

// FilterAction is what happens to a tweet that matches a filter.
type FilterAction string

const (
	FilterActionWarn FilterAction = "warn"
	FilterActionHide FilterAction = "hide"
)

type Filter struct {
	Id        string          `json:"id"`
	UserId    string          `json:"user_id"`
	Title     string          `json:"title"`
	Context   []FilterContext `json:"context"`
	Action    FilterAction    `json:"action"`
	ExpiresAt *time.Time      `json:"expires_at,omitempty"`
	Keywords  []FilterKeyword `json:"keywords"`
}

// FilterKeyword is a single match rule on a filter.
type FilterKeyword struct {
	Id        string `json:"id"`
	Keyword   string `json:"keyword"`
	WholeWord bool   `json:"whole_word"`
}

// User defines model for User.
// LinkedAccount is an account on another platform claimed by a user.
type LinkedAccount struct {
	Platform string `json:"platform"`
	Username string `json:"username"`
}

type User struct {
	// Avatar mime type + "," + base64
	AvatarKey string `json:"avatar_key,omitempty"`

	// BackgroundImage mime type + "," + base64
	BackgroundImageKey string            `json:"background_image_key"`
	Bio                string            `json:"bio"`
	Birthdate          string            `json:"birthdate"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          *time.Time        `json:"updated_at,omitempty"`
	FollowingsCount    int64             `json:"followings_count"`
	FollowersCount     int64             `json:"followers_count"`
	Id                 string            `json:"id"`
	IsOffline          bool              `json:"isOffline"`
	IsBioCleared       bool              `json:"-"` // a profile edit that empties Bio; never stored
	LastSeen           *time.Time        `json:"last_seen,omitempty"`
	NodeId             string            `json:"node_id"`
	Network            string            `json:"network"`
	RoundTripTime      int64             `json:"rtt"`
	TweetsCount        int64             `json:"tweets_count"`
	Username           string            `json:"username"`
	Website            *string           `json:"website,omitempty"`
	Moderation         *UserModeration   `json:"moderation"`
	Metadata           map[string]string `json:"metadata"`
	LinkedAccounts     []LinkedAccount   `json:"linked_accounts"`
	// Locked is the "manually-approve followers" flag. When true, an
	// inbound follow lands in the follow-request queue instead of being
	// accepted automatically.
	Locked bool `json:"locked,omitempty"`
	// NodeIdChanges lists every change of the user's NodeId, oldest first.
	NodeIdChanges []NodeIdChange `json:"node_id_changes,omitempty"`
	// NodeIdChangeKey is the public NodeId change key of the user's first NodeId.
	NodeIdChangeKey []byte `json:"node_id_change_key,omitempty"`
	// IsFrozen: two NodeId changes left one NodeId, so the NodeId no longer changes.
	IsFrozen     bool          `json:"is_frozen,omitempty"`
	SignedRecord *SignedRecord `json:"signed_record,omitempty"`
}

// NodeIdChange records that a user's NodeId changed, as it does with a new
// login and password. Both NodeIds sign it, and a NodeId carries its ed25519 key,
// so anyone can check it.
type NodeIdChange struct {
	UserId   string    `json:"user_id"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Seq      uint64    `json:"seq"`
	Prev     []byte    `json:"prev,omitempty"`
	IssuedAt time.Time `json:"issued_at"`
	FromSig  []byte    `json:"from_sig"`
	ToSig    []byte    `json:"to_sig"`
	// NodeIdChangeKey is the device's public key for the next change, and
	// NodeIdChangeKeySig the signature by the key known before this one.
	NodeIdChangeKey    []byte `json:"node_id_change_key,omitempty"`
	NodeIdChangeKeySig []byte `json:"node_id_change_key_sig,omitempty"`
}

// ListNodeIds returns every node the user has had, the current one last.
func (u User) ListNodeIds() []string {
	if len(u.NodeIdChanges) == 0 {
		return []string{u.NodeId}
	}
	ids := []string{u.NodeIdChanges[0].From}
	for _, h := range u.NodeIdChanges {
		ids = append(ids, h.To)
	}
	return ids
}

// Profile returns only what the user wrote about itself.
func (u User) Profile() User {
	return User{
		Id:                 u.Id,
		Username:           u.Username,
		Bio:                u.Bio,
		Birthdate:          u.Birthdate,
		AvatarKey:          u.AvatarKey,
		BackgroundImageKey: u.BackgroundImageKey,
		Website:            u.Website,
		Metadata:           u.Metadata,
		LinkedAccounts:     u.LinkedAccounts,
		Locked:             u.Locked,
		CreatedAt:          u.CreatedAt.UTC(),
		UpdatedAt:          u.UpdatedAt,
	}
}

type UserModeration struct {
	IsModerated bool      `json:"is_moderated"`
	Model       ModelType `json:"model"`
	IsOk        bool      `json:"is_ok"`
	Reason      *string   `json:"reason"`
	Strikes     uint8     `json:"strikes"`
	TimeAt      time.Time `json:"time_at"`
}

// Trust is how the viewer's node places a user in its owner's trust
// circle. It is relative to the viewer, so it is never stored on a tweet
// or a user, nor replicated.
type Trust struct {
	IsTrusted bool    `json:"is_trusted"`
	Score     float64 `json:"score"`
	Vouchers  int     `json:"vouchers"`
}

type NotificationType string

func (n NotificationType) String() string {
	return string(n)
}

const (
	NotificationModerationType NotificationType = "moderation"
	NotificationRetweetType    NotificationType = "retweet"
	NotificationFollowType     NotificationType = "follow"
	NotificationReactionType   NotificationType = "reaction"
	NotificationMentionType    NotificationType = "mention"
	NotificationReplyType      NotificationType = "reply"
	NotificationMessageType    NotificationType = "message"
	NotificationNewUserType    NotificationType = "new_user"
	NotificationOrderLimitType NotificationType = "order_limit"
)

type Notification struct {
	Type        NotificationType `json:"type"`
	Id          string           `json:"id"`
	Text        string           `json:"text"`
	RecepientId string           `json:"user_id"`
	ActorId     string           `json:"actor_id,omitempty"`
	TweetId     string           `json:"tweet_id,omitempty"`
	ParentId    string           `json:"parent_id,omitempty"`
	IsRead      bool             `json:"is_read"`
	CreatedAt   time.Time        `json:"created_at"`
}

type NotificationSettings struct {
	EmailEnabled bool   `json:"email_enabled"`
	Recipient    string `json:"recipient"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPUsername string `json:"smtp_username"`
	SMTPPassword string `json:"smtp_password"`
	SMTPUseTLS   bool   `json:"smtp_use_tls"`
	// Types is the per-notification-type email toggle. A type absent from
	// the map (or false) means "do not email for this type".
	Types map[NotificationType]bool `json:"types"`
}

type BlockLevel int

func (b BlockLevel) Next() BlockLevel {
	if b >= PermanentBlock {
		return PermanentBlock
	}
	return b + 1
}

const (
	InitialBlock BlockLevel = iota + 1
	MediumBlock
	AdvancedBlock
	PermanentBlock
)

type BlocklistTerm struct {
	PeerID string
	Level  BlockLevel
}

type GatewaySettings struct {
	NodeID string `json:"node_id"`
}

type NetworkSettings struct {
	HostV4    string   `json:"host_v4"`
	HostV6    string   `json:"host_v6"`
	Port      string   `json:"port"`
	Bootstrap []string `json:"bootstrap"`
}

type WalletSettings struct {
	Enabled    bool              `json:"enabled"`
	Endpoint   string            `json:"endpoint"`
	BinaryPath string            `json:"binary_path"`
	Headers    map[string]string `json:"headers,omitempty"`
}

type MeshtasticSettings struct {
	Device  string `json:"device"`
	Channel uint32 `json:"channel"`
}

type RateLimitSettings struct {
	NetworkLowWater      int `json:"network_low_water"`
	NetworkHighWater     int `json:"network_high_water"`
	DiscoveryBurst       int `json:"discovery_burst"`
	DiscoveryPerTenSec   int `json:"discovery_per_ten_sec"`
	StreamReadBurst      int `json:"stream_read_burst"`
	StreamReadPerMinute  int `json:"stream_read_per_minute"`
	StreamWriteBurst     int `json:"stream_write_burst"`
	StreamWritePerMinute int `json:"stream_write_per_minute"`
}

type SponsoredSettings struct {
	MinStakeTRX         uint64    `json:"min_stake_trx"`
	PreviousMinStakeTRX uint64    `json:"previous_min_stake_trx,omitempty"`
	ChangedAt           time.Time `json:"changed_at"`
}

func (s SponsoredSettings) ClaimMinStakeTRX(now time.Time) uint64 {
	if now.Sub(s.ChangedAt) < MinStakeChangeWindow {
		return min(s.MinStakeTRX, s.PreviousMinStakeTRX)
	}
	return s.MinStakeTRX
}

type ModerationResult bool

const (
	OK   ModerationResult = true
	FAIL ModerationResult = false
)

type ModerationObjectType int

const (
	ModerationUserType ModerationObjectType = iota
	ModerationTweetType
	ModerationReplyType
	ModerationImageType
)

func (t ModerationObjectType) String() string {
	switch t {
	case ModerationUserType:
		return "user description"
	case ModerationTweetType:
		return "tweet text"
	case ModerationReplyType:
		return "reply text"
	case ModerationImageType:
		return "image content"
	default:
		return "unknown"
	}
}

type (
	Base64Image string
	ImageKey    string
	Base64Video string
	VideoKey    string
)

type MediaCopy struct {
	OriginalKey    string       `json:"original_key"`
	BuyerId        string       `json:"buyer_id"`
	EncryptedOrder []byte       `json:"encrypted_order"`
	Watermark      []byte       `json:"watermark,omitempty"`
	IsPixelMarked  bool         `json:"is_pixel_marked,omitempty"`
	Frames         []VideoFrame `json:"frames,omitempty"`
}

type VideoFrame struct {
	SampleIndex int    `json:"sample_index"`
	SPS         []byte `json:"sps"`
	PPS         []byte `json:"pps"`
	Data        []byte `json:"data"`
	Thumbnail   []byte `json:"thumbnail"`
}

type Alias struct {
	ID         ID        `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	NodeId     string    `json:"node_id"`
	Token      string    `json:"token"`
	Platform   string    `json:"platform"`
	LastActive time.Time `json:"last_active"`
	// RevokedAt marks a device the owner unpaired. The record outlives the
	// device so the pairing payload it still holds cannot pair it back.
	RevokedAt time.Time `json:"revoked_at"`
}

func (a Alias) IsRevoked() bool { return !a.RevokedAt.IsZero() }

type WalletAddress struct {
	Address   string    `json:"address"`
	Chain     string    `json:"chain"`
	UpdatedAt time.Time `json:"updated_at"`
	UserId    string    `json:"user_id"`
}

type VoicesPage struct {
	Voices []Voice `json:"voices"`
	Total  int     `json:"total"`
	Cursor string  `json:"cursor"`
}

type Voice struct {
	Id           ID        `json:"id"`
	UserId       ID        `json:"user_id"`
	AudioKey     string    `json:"audio_key"`
	Speaker      string    `json:"speaker"`
	Title        string    `json:"title"`
	Album        string    `json:"album,omitempty"`
	DurationMs   int64     `json:"duration_ms"`
	Size         int64     `json:"size"`
	IsCopying    bool      `json:"is_copying,omitempty"`
	IsWaiting    bool      `json:"is_waiting,omitempty"`
	IsAdded      bool      `json:"is_added,omitempty"`
	Holders      int       `json:"holders,omitempty"`
	SourceUserId ID        `json:"source_user_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// Validate tells whether the voice has all that is needed to show and to play it.
func (v *Voice) Validate() error {
	if _, err := ulid.ParseStrict(v.Id); err != nil {
		return fmt.Errorf("%w: id: %w", ErrMalformedVoice, err)
	}
	isHash := len(v.AudioKey) == hex.EncodedLen(sha256.Size) && strings.Trim(v.AudioKey, "0123456789abcdef") == ""
	if v.Title == "" || v.UserId == "" || !isHash {
		return fmt.Errorf("%w: no title, owner or audio", ErrMalformedVoice)
	}
	for _, name := range []string{v.Title, v.Speaker, v.Album} {
		if utf8.RuneCountInString(name) > maxVoiceNameLength || strings.ContainsFunc(name, unicode.IsControl) {
			return fmt.Errorf("%w: name", ErrMalformedVoice)
		}
	}
	if v.Size <= 0 || v.Size > maxVoiceSize {
		return fmt.Errorf("%w: size", ErrMalformedVoice)
	}
	if v.DurationMs <= 0 || v.DurationMs > maxVoiceDuration.Milliseconds() {
		return fmt.Errorf("%w: duration", ErrMalformedVoice)
	}
	return nil
}
