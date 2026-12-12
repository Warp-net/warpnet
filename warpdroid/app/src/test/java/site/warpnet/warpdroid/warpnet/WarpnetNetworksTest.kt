/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 *
 * This program is free software: you can redistribute it and/or modify it
 * under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or (at
 * your option) any later version.
 */
package site.warpnet.warpdroid.warpnet

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import site.warpnet.transport.dto.WarpnetTweet

class WarpnetNetworksTest {
    private val owner = "01HZY3K8Q4V9W2X5B7C1D3E6F8"

    private fun boost(id: String, userId: String, booster: String?) =
        WarpnetTweet(id = id, text = "", userId = userId, username = "", retweetedBy = booster)

    @Test
    fun `the network comes from the tag, else from the id shape`() {
        assertEquals("", WarpnetNetworks.networkOf("warpnet", "alice@mastodon.social"))
        assertEquals("", WarpnetNetworks.networkOf("Testnet", null))
        assertEquals("bluesky", WarpnetNetworks.networkOf("Bluesky", owner))
        assertEquals("", WarpnetNetworks.networkOf(null, owner))
        assertEquals("", WarpnetNetworks.networkOf("", ""))
        assertEquals("mastodon", WarpnetNetworks.networkOf(null, "alice@mastodon.social"))
        assertEquals("threads", WarpnetNetworks.networkOf(null, "zuck@threads.net"))
        assertEquals("threads", WarpnetNetworks.networkOf(null, "zuck@www.threads.com"))
        assertEquals("mastodon", WarpnetNetworks.networkOf(null, "a@notthreads.net"))
    }

    @Test
    fun `threads posts do not accept replies`() {
        assertFalse(WarpnetNetworks.acceptsReplies(null, "zuck@threads.net"))
        assertFalse(WarpnetNetworks.acceptsReplies("threads", owner))
        assertTrue(WarpnetNetworks.acceptsReplies(null, "alice@mastodon.social"))
        assertTrue(WarpnetNetworks.acceptsReplies("", owner))
    }

    @Test
    fun `a fediverse boost of the owner's own tweet is an echo`() {
        assertTrue(WarpnetNetworks.isOwnTweetEcho(boost("t1", owner, "bob@mastodon.social"), owner))
        assertTrue(WarpnetNetworks.isOwnTweetEcho(boost("t2", "$owner@bridge.example", "bob@mastodon.social"), owner))
        assertTrue(
            WarpnetNetworks.isOwnTweetEcho(
                boost("https://bridge.example/users/$owner/statuses/1", "x@bridge.example", "bob@mastodon.social"),
                owner,
            )
        )
        assertFalse(WarpnetNetworks.isOwnTweetEcho(boost("t3", owner, null), owner))
        assertFalse(WarpnetNetworks.isOwnTweetEcho(boost("t4", owner, "01HZY3K8Q4V9W2X5B7C1D3E6F9"), owner))
        assertFalse(WarpnetNetworks.isOwnTweetEcho(boost("t5", "carol@mastodon.social", "bob@mastodon.social"), owner))
        assertFalse(WarpnetNetworks.isOwnTweetEcho(boost("t6", owner, "bob@mastodon.social"), ""))
    }

    @Test
    fun `handles, profile urls and npubs normalise to user at host`() {
        val npub = "npub1" + "qpzry9x8gf2tvdw0s3jn54khce6mua7l".repeat(2).take(58)
        assertEquals("alice@mastodon.social", WarpnetNetworks.fediverseHandle(" @alice@Mastodon.Social "))
        assertEquals("bob@mastodon.social", WarpnetNetworks.fediverseHandle("https://mastodon.social/@bob/"))
        assertEquals("$npub@nostr.com", WarpnetNetworks.fediverseHandle(npub))
        assertEquals("$npub@nostr.com", WarpnetNetworks.fediverseHandle("nostr:$npub"))
        assertEquals("$npub@nostr.com", WarpnetNetworks.fediverseHandle(npub.uppercase()))
        assertNull(WarpnetNetworks.fediverseHandle("alice"))
        assertNull(WarpnetNetworks.fediverseHandle("npub1short"))
    }
}
