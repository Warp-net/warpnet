/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.warpnet

import site.warpnet.transport.dto.WarpnetTweet

/** Which network an account or tweet comes from; mirrors frontend/src/lib/network.js. */
object WarpnetNetworks {
    const val THREADS = "threads"
    private const val MASTODON = "mastodon"
    private const val NOSTR_HANDLE_HOST = "nostr.com"
    private val NATIVE_NETWORKS = setOf("warpnet", "testnet", "mainnet")
    private val ULID_RE = Regex("[0-9A-HJKMNP-TV-Z]{26}", RegexOption.IGNORE_CASE)
    private val THREADS_HOST_RE = Regex("""(^|\.)threads\.(net|com)$""")
    private val FEDI_HANDLE_RE = Regex("""@?([\w.-]+)@([a-z0-9-]+(?:\.[a-z0-9-]+)+)""", RegexOption.IGNORE_CASE)
    private val FEDI_PROFILE_RE = Regex("""https?://(?:www\.)?([a-z0-9-]+(?:\.[a-z0-9-]+)+)/@([\w.-]+)/?""", RegexOption.IGNORE_CASE)
    private val BARE_NPUB_RE = Regex("""(?:nostr:)?(npub1[02-9ac-hj-np-z]{58})""", RegexOption.IGNORE_CASE)

    /** The foreign network behind [tag], "" for native Warpnet; untagged rows fall back to the id shape. */
    fun networkOf(tag: String?, id: String?): String {
        val tagged = tag.orEmpty().trim().lowercase()
        if (tagged.isNotEmpty()) return if (tagged in NATIVE_NETWORKS) "" else tagged
        if (id.isNullOrEmpty() || ULID_RE.matches(id)) return ""
        val at = id.lastIndexOf('@')
        val host = if (at > 0) id.substring(at + 1) else ""
        if (host.isEmpty()) return ""
        return if (THREADS_HOST_RE.containsMatchIn(host)) THREADS else MASTODON
    }

    fun isBridgedId(id: String): Boolean = networkOf(null, id).isNotEmpty()

    // Threads shows fediverse replies only under posts whose author opted in, and nothing
    // on the wire says which, so a reply could be dropped silently.
    fun acceptsReplies(network: String?, userId: String?): Boolean = networkOf(network, userId) != THREADS

    /** The owner's own tweet coming back as a fediverse boost of it. */
    fun isOwnTweetEcho(tweet: WarpnetTweet, ownerId: String): Boolean {
        val booster = tweet.retweetedBy
        if (ownerId.isEmpty() || booster.isNullOrEmpty() || !isBridgedId(booster)) return false
        return tweet.userId == ownerId ||
            tweet.userId.startsWith("$ownerId@") ||
            tweet.id.contains("/$ownerId/statuses/")
    }

    /** "user@host" for a fediverse handle, profile URL or (nostr:)npub, null otherwise. */
    fun fediverseHandle(query: String): String? {
        val q = query.trim()
        BARE_NPUB_RE.matchEntire(q)?.let { return "${it.groupValues[1].lowercase()}@$NOSTR_HANDLE_HOST" }
        FEDI_HANDLE_RE.matchEntire(q)?.let { return "${it.groupValues[1]}@${it.groupValues[2].lowercase()}" }
        return FEDI_PROFILE_RE.matchEntire(q)?.let { "${it.groupValues[2]}@${it.groupValues[1].lowercase()}" }
    }
}
