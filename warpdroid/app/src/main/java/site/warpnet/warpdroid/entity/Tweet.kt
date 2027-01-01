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

import android.text.SpannableStringBuilder
import android.text.style.URLSpan
import androidx.compose.runtime.Immutable
import site.warpnet.warpdroid.json.Guarded
import site.warpnet.warpdroid.util.parseAsWarpnetHtml
import com.squareup.moshi.Json
import com.squareup.moshi.JsonClass
import java.util.Date
import site.warpnet.transport.dto.WarpnetVoice

@Immutable
@JsonClass(generateAdapter = true)
data class Tweet(
    val id: String,
    // not present if it's retweet
    val url: String? = null,
    val account: TimelineUser,
    @Json(name = "in_reply_to_id") val inReplyToId: String? = null,
    @Json(name = "in_reply_to_account_id") val inReplyToAccountId: String? = null,
    val retweet: Tweet? = null,
    val content: String,
    @Json(name = "created_at") val createdAt: Date,
    @Json(name = "edited_at") val editedAt: Date? = null,
    val emojis: List<Emoji>,
    @Json(name = "retweets_count") val retweetsCount: Int,
    @Json(name = "reactions_count") val reactionsCount: Int,
    @Json(name = "replies_count") val repliesCount: Int,
    @Json(name = "quotes_count") val quotesCount: Int = 0,
    /** Warpnet view counter, populated by the `tweet_stats` lookup.
     *  Defaults to zero so Warpnet-shaped JSON without this key still
     *  decodes cleanly via Moshi. */
    @Json(name = "views_count") val viewsCount: Int = 0,
    val retweeted: Boolean = false,
    val reacted: Boolean = false,
    /** Per-emoji breakdown of [reactionsCount]; empty on a node that predates
     *  reactions, where the count is hearts only. */
    val reactions: Map<String, Long> = emptyMap(),
    /** The reaction this user holds on the tweet, "" when none. A user has
     *  at most one, so reacting again replaces it. */
    @Json(name = "my_reaction") val myReaction: String = "",
    val bookmarked: Boolean = false,
    val sensitive: Boolean,
    @Json(name = "spoiler_text") val spoilerText: String,
    val visibility: Visibility,
    @Json(name = "media_attachments") val attachments: List<Attachment>,
    val voices: List<WarpnetVoice> = emptyList(),
    val mentions: List<Mention>,
    // Use null to mark the absence of tags because of semantic differences in LinkHelper
    val tags: List<HashTag> = emptyList(),
    val application: Application? = null,
    val pinned: Boolean = false,
    val muted: Boolean = false,
    /** Preview card for links included within status content. */
    val card: PreviewCard? = null,
    /** ISO 639 language code for this status. */
    val language: String? = null,
    /** If the current token has an authorized user: The filter and keywords that matched this status.
     *  Iceshrimp and maybe other implementations explicitly send filtered=null so we can't default to empty list. */
    val filtered: List<FilterResult>? = null,
    /** Some implementations have a incompatible quote format, we ignore those quotes */
    @Guarded val quote: Quote?,
    val poll: Poll? = null,
    /** False for a post its network won't take a reply to from here (Threads). */
    @Json(name = "accepts_replies") val acceptsReplies: Boolean = true,
    /** Set when Warpnet moderators hid the post: their reason, "" when none was given. */
    @Json(name = "hidden_reason") val hiddenReason: String? = null,
    /** The text of a post that [hiddenReason] hides, for the reader who asks to see it. */
    @Json(name = "hidden_text") val hiddenText: String = "",
    /** A sponsored post's teaser: its content is sold and can't be opened here. */
    @Json(name = "sponsored_teaser") val sponsoredTeaser: Boolean = false,
    @Json(name = "is_sponsored") val isSponsored: Boolean = false
) {

    val actionableId: String
        get() = retweet?.id ?: id

    val actionableStatus: Tweet
        get() = retweet ?: this

    val isReply: Boolean
        get() = inReplyToId != null

    @JsonClass(generateAdapter = false)
    enum class Visibility(val int: Int) {
        UNKNOWN(0),

        @Json(name = "public")
        PUBLIC(1),

        @Json(name = "unlisted")
        UNLISTED(2),

        @Json(name = "private")
        PRIVATE(3),

        @Json(name = "direct")
        DIRECT(4);

        val stringValue: String
            get() = when (this) {
                PUBLIC -> "public"
                UNLISTED -> "unlisted"
                PRIVATE -> "private"
                DIRECT -> "direct"
                UNKNOWN -> "unknown"
            }

        companion object {
            fun fromInt(int: Int): Visibility {
                return when (int) {
                    4 -> DIRECT
                    3 -> PRIVATE
                    2 -> UNLISTED
                    1 -> PUBLIC
                    0 -> UNKNOWN
                    else -> UNKNOWN
                }
            }

            fun fromStringValue(s: String): Visibility {
                return when (s) {
                    "public" -> PUBLIC
                    "unlisted" -> UNLISTED
                    "private" -> PRIVATE
                    "direct" -> DIRECT
                    "unknown" -> UNKNOWN
                    else -> UNKNOWN
                }
            }
        }
    }

    val isRetweetgingAllowed: Boolean
        get() {
            return (visibility != Visibility.DIRECT && visibility != Visibility.UNKNOWN)
        }

    fun toDeletedTweet(): DeletedTweet {
        return DeletedTweet(
            text = getEditableText(),
            inReplyToId = inReplyToId,
            spoilerText = spoilerText,
            visibility = visibility,
            sensitive = sensitive,
            attachments = attachments,
            createdAt = createdAt,
            language = language
        )
    }

    private fun getEditableText(): String {
        val contentSpanned = content.parseAsWarpnetHtml()
        val builder = SpannableStringBuilder(content.parseAsWarpnetHtml())
        for (span in contentSpanned.getSpans(0, content.length, URLSpan::class.java)) {
            val url = span.url
            for ((_, url1, username) in mentions) {
                if (url == url1) {
                    val start = builder.getSpanStart(span)
                    val end = builder.getSpanEnd(span)
                    if (start >= 0 && end >= 0) {
                        builder.replace(start, end, "@$username")
                    }
                    break
                }
            }
        }
        return builder.toString()
    }

    fun getApplicableFilter(kind: Filter.Kind): Filter? =
        actionableStatus.filtered?.filter { it.filter.context.contains(kind) }?.maxByOrNull { it.filter.action.ordinal }?.filter

    fun shouldShowContent(alwayShowSensitiveContent: Boolean, context: Filter.Kind): Boolean =
        alwayShowSensitiveContent || (!actionableStatus.sensitive && getApplicableFilter(context)?.action != Filter.Action.BLUR)

    @Immutable
    @JsonClass(generateAdapter = true)
    data class Mention(
        val id: String,
        val url: String,
        @Json(name = "acct") val username: String,
        @Json(name = "username") val localUsername: String
    )

    @Immutable
    @JsonClass(generateAdapter = true)
    data class Application(
        val name: String,
        val website: String? = null
    )

    companion object {
        const val MAX_MEDIA_ATTACHMENTS = 4
        const val MAX_POLL_OPTIONS = 4
    }
}
