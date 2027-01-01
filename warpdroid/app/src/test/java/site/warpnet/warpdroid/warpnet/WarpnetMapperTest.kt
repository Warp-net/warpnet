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
import site.warpnet.transport.dto.WarpnetModeration
import site.warpnet.transport.dto.WarpnetPrice
import site.warpnet.transport.dto.WarpnetTweet
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.warpnet.WarpnetMapper.toTweet

class WarpnetMapperTest {
    private val author = "01HZY3K8Q4V9W2X5B7C1D3E6F8"

    private fun tweet(
        text: String = "hello",
        userId: String = author,
        imageKeys: List<String>? = null,
        videoKey: String? = null,
        moderation: WarpnetModeration? = null,
        price: WarpnetPrice? = null,
    ) = WarpnetTweet(
        id = "t1",
        createdAt = "2026-01-01T00:00:00Z",
        text = text,
        userId = userId,
        username = "alice",
        imageKeys = imageKeys,
        videoKey = videoKey,
        moderation = moderation,
        price = price,
    )

    @Test
    fun `a hidden tweet carries the reason and its text apart from the content`() {
        val hidden = tweet(imageKeys = listOf("k"), moderation = WarpnetModeration(isOk = false, reason = " spam ")).toTweet(null)
        assertEquals("spam", hidden.hiddenReason)
        assertEquals("", hidden.content)
        assertTrue(hidden.hiddenText.isNotEmpty())
        assertTrue(hidden.attachments.isEmpty())
        assertEquals("", tweet().toTweet(null).hiddenText)

        assertEquals("", tweet(moderation = WarpnetModeration(isOk = false)).toTweet(null).hiddenReason)
        assertNull(tweet(moderation = WarpnetModeration(isOk = true, reason = "fine")).toTweet(null).hiddenReason)
        assertNull(tweet().toTweet(null).hiddenReason)
    }

    @Test
    fun `a priced tweet without content is a sponsored teaser`() {
        assertTrue(tweet(text = "", price = WarpnetPrice("10")).toTweet(null).sponsoredTeaser)
        assertFalse(tweet(text = "paid post", price = WarpnetPrice("10")).toTweet(null).sponsoredTeaser)
        assertFalse(tweet(text = "").toTweet(null).sponsoredTeaser)
        assertFalse(
            tweet(text = "", price = WarpnetPrice("10"), moderation = WarpnetModeration(isOk = false)).toTweet(null).sponsoredTeaser
        )
    }

    @Test
    fun `attached voices are shown instead of their names`() {
        val voices = listOf(WarpnetVoice(id = "v1", userId = "somebody", title = "note", audioKey = "a"))
        val shown = tweet(text = "note").copy(voices = voices).toTweet(null)
        assertEquals("", shown.content.toString())
        assertEquals(listOf(author), shown.voices.map { it.userId })

        val hidden = tweet(moderation = WarpnetModeration(isOk = false)).copy(voices = voices).toTweet(null)
        assertTrue(hidden.voices.isEmpty())
    }

    @Test
    fun `the pin survives the mapping`() {
        assertTrue(tweet().copy(pinned = true).toTweet(null).pinned)
        assertFalse(tweet().toTweet(null).pinned)
    }

    @Test
    fun `threads posts do not accept replies`() {
        assertFalse(tweet(userId = "zuck@threads.net").toTweet(null).acceptsReplies)
        assertTrue(tweet().toTweet(null).acceptsReplies)
    }
}
