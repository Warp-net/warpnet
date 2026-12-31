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

const (
	// admin
	PRIVATE_POST_PAIR          = "/private/post/admin/pair/0.0.0"
	PRIVATE_GET_DEVICES        = "/private/get/admin/devices/0.0.0"
	PRIVATE_DELETE_DEVICE      = "/private/delete/admin/device/0.0.0"
	PUBLIC_POST_NODE_CHALLENGE = "/public/post/admin/challenge/0.0.0"
	PRIVATE_GET_STATS          = "/private/get/admin/stats/0.0.0"
	PRIVATE_GET_RATING         = "/private/get/admin/rating/0.0.0"
	PUBLIC_GET_RATING          = "/public/get/admin/rating/0.0.0"
	// moderation
	PUBLIC_POST_MODERATION_RESULT = "/public/post/moderate/result/0.0.0"
	PUBLIC_POST_REPORT            = "/public/post/report/0.0.0"
	// relay
	PUBLIC_POST_RELAY_REFUSE_RESERVATION = "/public/post/relay/refuse/reservation/0.0.0"
	// sponsored
	PRIVATE_POST_SPONSORED_TWEET = "/private/post/sponsored/tweet/0.0.0"
	PUBLIC_GET_SPONSORED_TWEET   = "/public/get/sponsored/tweet/0.0.0"
	PRIVATE_POST_SPONSORED_ORDER = "/private/post/sponsored/order/0.0.0"
	PRIVATE_GET_SPONSORED_QUOTE  = "/private/get/sponsored/quote/0.0.0"
	PUBLIC_POST_SPONSORED_ORDER  = "/public/post/sponsored/order/0.0.0"
	PRIVATE_GET_SPONSORED_BUYER  = "/private/get/sponsored/buyer/0.0.0"
	PRIVATE_GET_SPONSORED_ORDERS = "/private/get/sponsored/orders/0.0.0"
	PUBLIC_GET_SPONSORED_IMAGE   = "/public/get/sponsored/image/0.0.0"
	PUBLIC_GET_SPONSORED_VIDEO   = "/public/get/sponsored/video/0.0.0"
	// application
	PRIVATE_DELETE_CHAT                = "/private/delete/chat/0.0.0"
	PRIVATE_DELETE_MESSAGE             = "/private/delete/message/0.0.0"
	PRIVATE_DELETE_TWEET               = "/private/delete/tweet/0.0.0"
	PRIVATE_GET_CHAT                   = "/private/get/chat/0.0.0"
	PRIVATE_GET_CHATS                  = "/private/get/chats/0.0.0"
	PRIVATE_GET_NOTIFICATION           = "/private/get/notification/0.0.0"
	PRIVATE_GET_NOTIFICATIONS          = "/private/get/notifications/0.0.0"
	PRIVATE_GET_PUSHES                 = "/private/get/pushes/0.0.0"
	PRIVATE_POST_NOTIFICATION_READ     = "/private/post/notification/read/0.0.0"
	PRIVATE_POST_NOTIFICATIONS_READ    = "/private/post/notifications/read/0.0.0"
	PRIVATE_GET_SETTINGS_NOTIFICATION  = "/private/get/settings/notification/0.0.0"
	PRIVATE_POST_SETTINGS_NOTIFICATION = "/private/post/settings/notification/0.0.0"
	PRIVATE_GET_SETTINGS_GATEWAY       = "/private/get/settings/gateway/0.0.0"
	PRIVATE_POST_SETTINGS_GATEWAY      = "/private/post/settings/gateway/0.0.0"
	PRIVATE_GET_SETTINGS_RATELIMIT     = "/private/get/settings/ratelimit/0.0.0"
	PRIVATE_POST_SETTINGS_RATELIMIT    = "/private/post/settings/ratelimit/0.0.0"
	PRIVATE_GET_SETTINGS_SPONSORED     = "/private/get/settings/sponsored/0.0.0"
	PRIVATE_POST_SETTINGS_SPONSORED    = "/private/post/settings/sponsored/0.0.0"
	PRIVATE_GET_SETTINGS_NETWORK       = "/private/get/settings/network/0.0.0"
	PRIVATE_POST_SETTINGS_NETWORK      = "/private/post/settings/network/0.0.0"
	PRIVATE_GET_SETTINGS_WALLET        = "/private/get/settings/wallet/0.0.0"
	PRIVATE_POST_SETTINGS_WALLET       = "/private/post/settings/wallet/0.0.0"
	PRIVATE_GET_SETTINGS_MESHTASTIC    = "/private/get/settings/meshtastic/0.0.0"
	PRIVATE_POST_SETTINGS_MESHTASTIC   = "/private/post/settings/meshtastic/0.0.0"
	PRIVATE_GET_SETTINGS_RECOVERY      = "/private/get/settings/recovery/0.0.0"
	PRIVATE_GET_MESSAGE                = "/private/get/message/0.0.0"
	PRIVATE_GET_MESSAGES               = "/private/get/messages/0.0.0"
	PRIVATE_GET_TIMELINE               = "/private/get/timeline/0.0.0"
	PRIVATE_GET_TRUST                  = "/private/get/trust/0.0.0"
	PRIVATE_POST_LOGIN                 = "/private/post/login/0.0.0"
	PRIVATE_POST_LOGOUT                = "/private/post/logout/0.0.0"
	PRIVATE_POST_RESTORE               = "/private/post/restore/0.0.0"
	PRIVATE_GET_UPDATE                 = "/private/get/update/0.0.0"
	PRIVATE_POST_UPDATE                = "/private/post/update/0.0.0"
	PRIVATE_POST_TWEET                 = "/private/post/tweet/0.0.0"
	PRIVATE_GET_DELIVERY               = "/private/get/delivery/0.0.0"
	PRIVATE_GET_WALLET                 = "/private/get/wallet/0.0.0"
	PRIVATE_GET_WALLET_ADDRESS         = "/private/get/wallet/address/0.0.0"
	PRIVATE_GET_WALLET_CONTACTS        = "/private/get/wallet/contacts/0.0.0"
	PRIVATE_GET_WALLET_HISTORY         = "/private/get/wallet/history/0.0.0"
	PRIVATE_GET_WALLET_KEY             = "/private/get/wallet/key/0.0.0"
	PRIVATE_POST_WALLET_SEND           = "/private/post/wallet/send/0.0.0"
	PRIVATE_POST_WALLET_STAKE          = "/private/post/wallet/stake/0.0.0"
	PRIVATE_POST_WALLET_UNSTAKE        = "/private/post/wallet/unstake/0.0.0"
	PRIVATE_POST_WALLET_WITHDRAW       = "/private/post/wallet/withdraw/0.0.0"
	PUBLIC_POST_TIMELINE               = "/public/post/timeline/0.0.0"
	PUBLIC_DELETE_TIMELINE             = "/public/delete/timeline/0.0.0"
	PUBLIC_POST_MENTION                = "/public/post/mention/0.0.0"
	PUBLIC_POST_REPLY                  = "/public/post/reply/0.0.0"
	PUBLIC_POST_REPLY_EDIT             = "/public/post/reply/edit/0.0.0"
	PUBLIC_DELETE_REPLY                = "/public/delete/reply/0.0.0"
	PRIVATE_POST_IMPORT_TWITTER_TWEET  = "/private/post/import/twitter/tweet/0.0.0"
	PRIVATE_POST_USER                  = "/private/post/user/0.0.0"
	PRIVATE_GET_USER_STATUS            = "/private/get/user/status/0.0.0"
	PRIVATE_GET_USER_LINKED            = "/private/get/user/linked/0.0.0"
	PUBLIC_GET_FOLLOWINGS              = "/public/get/followings/0.0.0"
	PUBLIC_GET_WALLET_ADDRESS          = "/public/get/wallet/address/0.0.0"
	PUBLIC_GET_FOLLOWERS               = "/public/get/followers/0.0.0"
	PUBLIC_GET_INFO                    = "/public/get/info/0.0.0"
	PUBLIC_GET_REPLIES                 = "/public/get/replies/0.0.0"
	PUBLIC_GET_TWEET                   = "/public/get/tweet/0.0.0"
	PUBLIC_GET_TWEET_STATS             = "/public/get/tweetstats/0.0.0"
	PUBLIC_GET_TWEETS                  = "/public/get/tweets/0.0.0"
	PUBLIC_GET_USER                    = "/public/get/user/0.0.0"
	PUBLIC_GET_USERS                   = "/public/get/users/0.0.0"
	PUBLIC_GET_WHOTOFOLLOW             = "/public/get/whotofollow/0.0.0"
	PUBLIC_POST_CHAT                   = "/public/post/chat/0.0.0"
	PUBLIC_POST_FOLLOW                 = "/public/post/follow/0.0.0"
	PUBLIC_POST_REACT                  = "/public/post/react/0.0.0"
	PUBLIC_POST_MESSAGE                = "/public/post/message/0.0.0"
	PUBLIC_POST_RETWEET                = "/public/post/retweet/0.0.0"
	PUBLIC_POST_IS_FOLLOWING           = "/public/post/isfollowing/0.0.0"
	PUBLIC_POST_IS_FOLLOWER            = "/public/post/isfollower/0.0.0"
	PUBLIC_POST_UNFOLLOW               = "/public/post/unfollow/0.0.0"
	PUBLIC_POST_UNREACT                = "/public/post/unreact/0.0.0"
	PUBLIC_POST_UNRETWEET              = "/public/post/unretweet/0.0.0"
	PUBLIC_POST_VIEW                   = "/public/post/view/0.0.0"
	PRIVATE_POST_UPLOAD_IMAGE          = "/private/post/image/0.0.0"
	PUBLIC_GET_IMAGE                   = "/public/get/image/0.0.0"
	PRIVATE_POST_UPLOAD_VIDEO          = "/private/post/video/0.0.0"
	PUBLIC_GET_VIDEO                   = "/public/get/video/0.0.0"
	PRIVATE_POST_UPLOAD_CHAT_IMAGE     = "/private/post/chat/image/0.0.0"
	PUBLIC_GET_CHAT_IMAGE              = "/public/get/chat/image/0.0.0"
	PRIVATE_POST_UPLOAD_CHAT_VIDEO     = "/private/post/chat/video/0.0.0"
	PUBLIC_GET_CHAT_VIDEO              = "/public/get/chat/video/0.0.0"
	PRIVATE_POST_UPLOAD_VOICE          = "/private/post/voice/upload/0.0.0"
	PRIVATE_POST_VOICE_EDIT            = "/private/post/voice/edit/0.0.0"
	PRIVATE_POST_VOICE_MOVE            = "/private/post/voice/move/0.0.0"
	PRIVATE_POST_VOICE_COPY            = "/private/post/voice/copy/0.0.0"
	PRIVATE_POST_VOICE_ALBUM           = "/private/post/voice/album/0.0.0"
	PRIVATE_POST_VOICE_STATUS          = "/private/post/voice/status/0.0.0"
	PRIVATE_GET_VOICE_SEARCH           = "/private/get/voice/search/0.0.0"
	PRIVATE_GET_VOICE_UPDATES          = "/private/get/voice/updates/0.0.0"
	PRIVATE_DELETE_VOICE               = "/private/delete/voice/0.0.0"
	PRIVATE_DELETE_VOICE_ALBUM         = "/private/delete/voice/album/0.0.0"
	PUBLIC_GET_VOICES                  = "/public/get/voices/0.0.0"
	PUBLIC_GET_VOICE                   = "/public/get/voice/0.0.0"
	PUBLIC_GET_VOICE_AUDIO_TAGS        = "/public/get/voice/audiotags/0.0.0"
	PUBLIC_GET_VOICE_SEARCH            = "/public/get/voice/search/0.0.0"
	PUBLIC_GET_VOICE_AUDIO             = "/public/get/voice/audio/0.0.0"
	PUBLIC_GET_VOICE_STATUS            = "/public/get/voice/status/0.0.0"
	PUBLIC_POST_VOICE_UPDATE           = "/public/post/voice/update/0.0.0"
	PRIVATE_POST_BOOKMARK              = "/private/post/bookmark/0.0.0"
	PRIVATE_POST_UNBOOKMARK            = "/private/post/unbookmark/0.0.0"
	PRIVATE_GET_BOOKMARKS              = "/private/get/bookmarks/0.0.0"
	PUBLIC_POST_PIN                    = "/public/post/pin/0.0.0"
	PUBLIC_POST_UNPIN                  = "/public/post/unpin/0.0.0"

	PRIVATE_POST_SETTINGS_BLOCK   = "/private/post/settings/block/0.0.0"
	PRIVATE_POST_SETTINGS_UNBLOCK = "/private/post/settings/unblock/0.0.0"
	PRIVATE_GET_SETTINGS_BLOCKS   = "/private/get/settings/blocks/0.0.0"
	PRIVATE_POST_SETTINGS_MUTE    = "/private/post/settings/mute/0.0.0"
	PRIVATE_POST_SETTINGS_UNMUTE  = "/private/post/settings/unmute/0.0.0"
	PRIVATE_GET_SETTINGS_MUTES    = "/private/get/settings/mutes/0.0.0"

	PUBLIC_GET_TWEET_REACTORS   = "/public/get/tweet/reactors/0.0.0"
	PUBLIC_GET_TWEET_RETWEETERS = "/public/get/tweet/retweeters/0.0.0"
	PRIVATE_GET_REACTIONS       = "/private/get/reactions/0.0.0"

	PUBLIC_POST_POLL_VOTE = "/public/post/poll/vote/0.0.0"
	PUBLIC_GET_POLL       = "/public/get/poll/0.0.0"

	PRIVATE_POST_SUBSCRIBE_USER   = "/private/post/subscribe/user/0.0.0"
	PRIVATE_POST_UNSUBSCRIBE_USER = "/private/post/unsubscribe/user/0.0.0"

	PUBLIC_GET_USERS_SEARCH = "/public/get/users/search/0.0.0"

	PRIVATE_POST_TWEET_EDIT = "/private/post/tweet/edit/0.0.0"

	PRIVATE_GET_FOLLOW_REQUESTS           = "/private/get/follow/requests/0.0.0"
	PRIVATE_POST_FOLLOW_REQUEST_AUTHORIZE = "/private/post/follow/request/authorize/0.0.0"
	PRIVATE_POST_FOLLOW_REQUEST_REJECT    = "/private/post/follow/request/reject/0.0.0"

	PRIVATE_GET_SETTINGS_FILTER                 = "/private/get/settings/filter/0.0.0"
	PRIVATE_GET_SETTINGS_FILTERS                = "/private/get/settings/filters/0.0.0"
	PRIVATE_POST_SETTINGS_FILTER                = "/private/post/settings/filter/0.0.0"
	PRIVATE_POST_SETTINGS_FILTER_UPDATE         = "/private/post/settings/filter/update/0.0.0"
	PRIVATE_DELETE_SETTINGS_FILTER              = "/private/delete/settings/filter/0.0.0"
	PRIVATE_POST_SETTINGS_FILTER_KEYWORD        = "/private/post/settings/filter/keyword/0.0.0"
	PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE = "/private/post/settings/filter/keyword/update/0.0.0"
	PRIVATE_DELETE_SETTINGS_FILTER_KEYWORD      = "/private/delete/settings/filter/keyword/0.0.0"
)
