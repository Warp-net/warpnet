/* Copyright 2017 Andrew Dawson
 *
 * This file is a part of Warpdroid.
 *
 * This program is free software; you can redistribute it and/or modify it under the terms of the
 * GNU General Public License as published by the Free Software Foundation; either version 3 of the
 * License, or (at your option) any later version.
 *
 * Warpdroid is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even
 * the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General
 * Public License for more details.
 *
 * You should have received a copy of the GNU General Public License along with Warpdroid; if not,
 * see <http://www.gnu.org/licenses>. */

package site.warpnet.warpdroid.entity

import site.warpnet.warpdroid.settings.QuotePolicy
import com.squareup.moshi.Json
import com.squareup.moshi.JsonClass
import java.util.Date

@JsonClass(generateAdapter = true)
data class User(
    val id: String,
    @Json(name = "username") val localUsername: String,
    @Json(name = "acct") val username: String,
    // should never be null per Api definition, but some servers break the contract
    @Json(name = "display_name") val displayName: String? = null,
    @Json(name = "created_at") val createdAt: Date,
    val note: String,
    val url: String,
    val avatar: String,
    val header: String,
    val locked: Boolean = false,
    @Json(name = "followers_count") val followersCount: Int = 0,
    @Json(name = "following_count") val followingCount: Int = 0,
    @Json(name = "statuses_count") val statusesCount: Int = 0,
    val source: AccountSource? = null,
    val bot: Boolean = false,
    // default value for backward compatibility
    val emojis: List<Emoji> = emptyList(),
    // default value for backward compatibility
    val fields: List<Field> = emptyList(),
    val moved: User? = null,
    val roles: List<Role> = emptyList(),
    // Origin network of the account ("warpnet"/"mainnet"/"testnet" for
    // native peers, or a bridged foreign network like "mastodon"). Empty
    // on older nodes. Drives the foreign-network safety banner.
    val network: String = "",
    // Peer ID of the node hosting this account; required to address a
    // moderation report at the offender's home node.
    @Json(name = "node_id") val nodeId: String = "",
    /** Set when Warpnet moderators hid the profile: their reason, "" when none was given. */
    @Json(name = "hidden_reason") val hiddenReason: String? = null
) {

    val name: String
        get() = if (displayName.isNullOrEmpty()) {
            localUsername
        } else {
            displayName
        }

    val isRemote: Boolean
        get() = this.username != this.localUsername

    /** See [TimelineUser.isBridged]. */
    val isBridged: Boolean
        get() = if (network.isNotBlank()) network !in WARPNET_NETWORKS else id.contains('@')
}

@JsonClass(generateAdapter = true)
data class AccountSource(
    val privacy: Tweet.Visibility = Tweet.Visibility.PUBLIC,
    val sensitive: Boolean? = null,
    val note: String? = null,
    val fields: List<StringField> = emptyList(),
    val language: String? = null,
    @Json(name = "quote_policy")
    val quotePolicy: QuotePolicy = QuotePolicy.FOLLOWERS,
)

@JsonClass(generateAdapter = true)
data class Field(
    val name: String,
    val value: String,
    @Json(name = "verified_at") val verifiedAt: Date? = null
)

@JsonClass(generateAdapter = true)
data class StringField(
    val name: String,
    val value: String
)

@JsonClass(generateAdapter = true)
data class Role(
    val name: String,
    val color: String
)
