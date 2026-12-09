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

import kotlin.coroutines.cancellation.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import site.warpnet.transport.dto.WarpnetTweet

class HomeTimelineMergerTest {
    private fun tweet(id: String, minute: Int) = WarpnetTweet(
        id = id,
        createdAt = "2026-01-01T00:%02d:00Z".format(minute),
        text = id,
        userId = "u",
        username = "u",
    )

    // Serves [pages] in order; the last one is marked as the end.
    private class Pages(vararg pages: List<WarpnetTweet>) {
        val cursors = mutableListOf<String>()
        private val left = ArrayDeque(pages.toList())

        suspend fun fetch(cursor: String): Pair<List<WarpnetTweet>, String> {
            cursors += cursor
            val page = left.removeFirstOrNull().orEmpty()
            return page to if (left.isEmpty()) HomeTimelineMerger.END_CURSOR else "c${cursors.size}"
        }
    }

    private fun HomeTimelineMerger.Page.ids() = tweets.map { it.id }

    @Test
    fun `sources interleave newest first without duplicates`() = runBlocking {
        val local = Pages(listOf(tweet("L1", 10), tweet("L2", 5)))
        val bridged = Pages(listOf(tweet("L1", 10), tweet("B1", 8), tweet("B2", 1)))
        val merger = HomeTimelineMerger(
            listOf(HomeTimelineMerger.Source("local", fetchPage = local::fetch), HomeTimelineMerger.Source("b", fetchPage = bridged::fetch)),
            pageSize = 10,
        )

        val page = merger.nextPage()

        assertEquals(listOf("L1", "B1", "L2", "B2"), page.ids())
        assertTrue(page.done)
    }

    @Test
    fun `each source pages on with its own cursor`() = runBlocking {
        val local = Pages(listOf(tweet("L1", 10), tweet("L2", 9)), listOf(tweet("L3", 4)))
        val bridged = Pages(listOf(tweet("B1", 7)), listOf(tweet("B2", 3)))
        val merger = HomeTimelineMerger(
            listOf(HomeTimelineMerger.Source("local", fetchPage = local::fetch), HomeTimelineMerger.Source("b", fetchPage = bridged::fetch)),
            pageSize = 2,
        )

        val first = merger.nextPage()
        val second = merger.nextPage()
        val third = merger.nextPage()

        assertEquals(listOf("L1", "L2"), first.ids())
        assertFalse(first.done)
        assertEquals(listOf("B1", "L3"), second.ids())
        assertFalse(second.done)
        assertEquals(listOf("B2"), third.ids())
        assertTrue(third.done)
        assertEquals(listOf("", "c1"), local.cursors)
        assertEquals(listOf("", "c1"), bridged.cursors)
    }

    @Test
    fun `a source that keeps failing is written off and the feed ends`() = runBlocking {
        val local = Pages(listOf(tweet("L1", 5)))
        var failures = 0
        val merger = HomeTimelineMerger(
            listOf(
                HomeTimelineMerger.Source("local", fetchPage = local::fetch),
                HomeTimelineMerger.Source("dead") { failures++; throw IllegalStateException("gateway down") },
            ),
        )

        val first = merger.nextPage()
        val second = merger.nextPage()
        val third = merger.nextPage()

        assertEquals(listOf("L1"), first.ids())
        assertFalse(first.done)
        assertTrue(second.tweets.isEmpty())
        assertTrue(second.done)
        assertTrue(third.done)
        assertEquals(HomeTimelineMerger.MAX_CONSECUTIVE_FAILURES, failures)
    }

    @Test
    fun `a refresh brings only newer posts of refreshable sources`() = runBlocking {
        var localCalls = 0
        var refreshed = false
        val merger = HomeTimelineMerger(
            listOf(
                HomeTimelineMerger.Source("local", skipRefresh = true) {
                    localCalls++
                    listOf(tweet("L1", 5)) to HomeTimelineMerger.END_CURSOR
                },
                HomeTimelineMerger.Source("b") {
                    if (refreshed) {
                        listOf(tweet("B0", 7), tweet("B1", 6), tweet("Bold", 2)) to "next"
                    } else {
                        listOf(tweet("B1", 6)) to HomeTimelineMerger.END_CURSOR
                    }
                },
            ),
        )
        assertEquals(listOf("B1", "L1"), merger.nextPage().ids())

        refreshed = true
        val fresh = merger.refreshNewest()

        assertEquals(listOf("B0"), fresh.map { it.id })
        assertEquals(1, localCalls)
        assertTrue(merger.refreshNewest().isEmpty())
    }

    @Test
    fun `a first page outlives a caller that stopped waiting`() = runBlocking {
        val gate = CompletableDeferred<Unit>()
        val merger = HomeTimelineMerger(
            listOf(
                HomeTimelineMerger.Source("local") { listOf(tweet("L1", 5)) to HomeTimelineMerger.END_CURSOR },
                HomeTimelineMerger.Source("slow") {
                    gate.await()
                    listOf(tweet("B1", 7)) to HomeTimelineMerger.END_CURSOR
                },
            ),
        )

        val pending = merger.nextFilledPageAsync()
        assertNull(withTimeoutOrNull(100) { pending.await() })
        gate.complete(Unit)

        assertEquals(listOf("B1", "L1"), pending.await().ids())
        merger.close()
    }

    @Test
    fun `closing the merger cancels a pending page`() = runBlocking {
        val merger = HomeTimelineMerger(listOf(HomeTimelineMerger.Source("stuck") { awaitCancellation() }))

        val pending = merger.nextFilledPageAsync()
        merger.close()

        assertTrue(runCatching { pending.await() }.exceptionOrNull() is CancellationException)
    }
}
