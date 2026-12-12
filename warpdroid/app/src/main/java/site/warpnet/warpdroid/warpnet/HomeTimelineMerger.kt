/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.warpnet

import java.time.Instant
import kotlin.coroutines.cancellation.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.cancel
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import site.warpnet.transport.dto.WarpnetTweet
import timber.log.Timber

/**
 * K-way merge of the local home timeline and one source per followed
 * fediverse handle, ported from frontend/src/lib/unified-timeline.js. Each
 * source keeps its own opaque cursor. A page takes the newest created_at
 * among the sources' heads; a source that misses the page's time budget sits
 * that page out while its fetch keeps filling its buffer for the next one.
 */
class HomeTimelineMerger(
    sources: List<Source>,
    private val pageSize: Int = PAGE_SIZE,
    private val primeTimeoutMs: Long = PRIME_TIMEOUT_MS,
    private val concurrency: Int = CONCURRENCY,
    // One thread owns the merge state, as the event loop does for the original.
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default.limitedParallelism(1),
) {
    class Source(
        val id: String,
        val skipRefresh: Boolean = false,
        val fetchPage: suspend (cursor: String) -> Pair<List<WarpnetTweet>, String>,
    )

    data class Page(val tweets: List<WarpnetTweet>, val done: Boolean)

    private class SourceState(val source: Source) {
        val buffer = ArrayDeque<WarpnetTweet>()
        var cursor = ""
        var exhausted = false
        var failed = false
        var inFlight: Deferred<Unit>? = null
        var newestTs = 0L
        var cycleFetches = 0
        var consecutiveFailures = 0
    }

    private val scope = CoroutineScope(SupervisorJob() + dispatcher)
    private val states = sources.map(::SourceState)
    private val seenIds = HashSet<String>()

    private val SourceState.isLive: Boolean
        get() = !exhausted && !failed && consecutiveFailures < MAX_CONSECUTIVE_FAILURES

    private fun fetchOnce(s: SourceState): Deferred<Unit> {
        s.inFlight?.let { return it }
        s.cycleFetches++
        val job = scope.async {
            try {
                val (items, cursor) = s.source.fetchPage(s.cursor)
                val valid = items.filter { it.id.isNotEmpty() }
                valid.forEach { s.newestTs = maxOf(s.newestTs, it.timestamp()) }
                s.buffer.addAll(valid)
                s.cursor = cursor.ifEmpty { END_CURSOR }
                if (s.cursor == END_CURSOR) s.exhausted = true
                s.consecutiveFailures = 0
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                s.failed = true
                s.consecutiveFailures++
                Timber.tag(TAG).w(e, "timeline source ${s.source.id} failed")
            } finally {
                s.inFlight = null
            }
        }
        s.inFlight = job
        return job
    }

    // Fetch [list] in pool-sized batches until the deadline; a source that
    // misses it goes into [late] and is skipped for this page.
    private suspend fun prime(list: List<SourceState>, deadline: Long, late: MutableSet<SourceState>) {
        for (start in list.indices step concurrency) {
            val remaining = deadline - System.currentTimeMillis()
            if (remaining <= 0) {
                late.addAll(list.subList(start, list.size))
                return
            }
            val batch = list.subList(start, minOf(start + concurrency, list.size)).map(::fetchOnce)
            if (withTimeoutOrNull(remaining) { batch.awaitAll() } == null) {
                list.filterTo(late) { it.isLive && it.buffer.isEmpty() }
                return
            }
        }
    }

    suspend fun nextPage(): Page = withContext(dispatcher) {
        val deadline = System.currentTimeMillis() + primeTimeoutMs
        val late = HashSet<SourceState>()
        states.forEach {
            it.failed = false
            it.cycleFetches = 0
        }
        val emitted = ArrayList<WarpnetTweet>()
        while (emitted.size < pageSize) {
            val empties = states.filter {
                it.isLive && it !in late && it.buffer.isEmpty() && it.cycleFetches < MAX_FETCHES_PER_CYCLE
            }
            if (empties.isNotEmpty()) {
                prime(empties, deadline, late)
                continue
            }
            val best = states.filter { it.buffer.isNotEmpty() }.maxByOrNull { it.buffer.first().timestamp() } ?: break
            val item = best.buffer.removeFirst()
            if (seenIds.add(item.id)) emitted.add(item)
        }
        Page(emitted, isDone())
    }

    // An empty page ends paging for the list, so one that is empty only because a
    // source missed the time budget is asked again.
    suspend fun nextFilledPage(): Page {
        var page = nextPage()
        repeat(2) { if (page.tweets.isEmpty() && !page.done) page = nextPage() }
        return page
    }

    /** [nextFilledPage] in the merger's own scope, so it outlives the caller until [close]. */
    fun nextFilledPageAsync(): Deferred<Page> = scope.async { nextFilledPage() }

    /**
     * The first page of every refreshable source, keeping only posts newer
     * than anything that source produced before. Paging cursors don't move,
     * and a source that never yielded anything is left to [nextPage].
     */
    suspend fun refreshNewest(): List<WarpnetTweet> = withContext(dispatcher) {
        val targets = states.filter { !it.source.skipRefresh && (it.newestTs > 0 || it.exhausted) }
        val collected = ArrayList<Pair<SourceState, List<WarpnetTweet>>>()
        for (batch in targets.chunked(concurrency)) {
            val pages = batch.map { s -> scope.async { runCatching { s.source.fetchPage("") }.getOrNull() } }.awaitAll()
            pages.forEachIndexed { n, page ->
                val s = batch[n]
                val fresh = page?.first.orEmpty().filter {
                    it.id.isNotEmpty() && it.id !in seenIds && it.timestamp() > s.newestTs
                }
                if (fresh.isNotEmpty()) collected.add(s to fresh)
            }
        }
        val result = ArrayList<WarpnetTweet>()
        for ((s, items) in collected) {
            for (t in items) {
                s.newestTs = maxOf(s.newestTs, t.timestamp())
                if (seenIds.add(t.id)) result.add(t)
            }
        }
        result.sortedByDescending { it.timestamp() }
    }

    fun close() = scope.cancel()

    private fun isDone(): Boolean = states.all {
        (it.exhausted || it.consecutiveFailures >= MAX_CONSECUTIVE_FAILURES) &&
            it.inFlight == null && it.buffer.isEmpty()
    }

    private fun WarpnetTweet.timestamp(): Long =
        createdAt?.let { runCatching { Instant.parse(it).toEpochMilli() }.getOrNull() } ?: 0L

    companion object {
        private const val TAG = "HomeTimelineMerger"
        const val END_CURSOR = "end"
        const val PAGE_SIZE = 20
        const val PRIME_TIMEOUT_MS = 3_500L
        const val CONCURRENCY = 4

        // A source returning empty but unfinished pages is refetched at most this often per page.
        const val MAX_FETCHES_PER_CYCLE = 3

        // This many failing cycles in a row write a source off, so a dead gateway can't keep the feed open.
        const val MAX_CONSECUTIVE_FAILURES = 2
    }
}
