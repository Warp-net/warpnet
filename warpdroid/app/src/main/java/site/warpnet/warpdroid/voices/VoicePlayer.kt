/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import android.content.Context
import android.content.Intent
import android.widget.Toast
import androidx.annotation.OptIn
import androidx.core.content.ContextCompat
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.RenderersFactory
import androidx.media3.exoplayer.source.ProgressiveMediaSource
import androidx.media3.exoplayer.source.ShuffleOrder.DefaultShuffleOrder
import androidx.media3.exoplayer.upstream.DefaultLoadErrorHandlingPolicy
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import androidx.media3.extractor.ExtractorsFactory
import androidx.media3.extractor.mp3.Mp3Extractor
import dagger.hilt.android.qualifiers.ApplicationContext
import javax.inject.Inject
import javax.inject.Provider
import javax.inject.Singleton
import kotlin.random.Random
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChangedBy
import kotlinx.coroutines.flow.dropWhile
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.di.ApplicationScope
import timber.log.Timber

data class VoiceList(
    val id: String = "",
    val voices: List<WarpnetVoice> = emptyList(),
    val loadMore: (suspend (offset: Int) -> VoicesPage)? = null,
)

@Singleton
@OptIn(UnstableApi::class)
class VoicePlayer @Inject constructor(
    @ApplicationContext private val context: Context,
    private val repository: VoicesRepository,
    private val renderersFactory: Provider<RenderersFactory>,
    @ApplicationScope private val scope: CoroutineScope,
) : Player.Listener {

    data class State(
        val voice: WarpnetVoice? = null,
        val isPlaying: Boolean = false,
        val isLoading: Boolean = false,
        val isShuffled: Boolean = false,
        val repeatMode: Int = Player.REPEAT_MODE_OFF,
        val isShared: Boolean = false,
        val positionMs: Long = 0,
    )

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    private val player: ExoPlayer by lazy(LazyThreadSafetyMode.NONE, ::buildPlayer)

    private var list = VoiceList()
    private var loading: Job? = null
    private var stalled: Job? = null
    private var preparing: Job? = null
    private var prepared = emptyList<WarpnetVoice>()
    private val failed = mutableSetOf<String>()

    @Volatile
    private var hasLoadFailed = false

    val position: Long
        get() = if (state.value.voice == null) 0 else player.currentPosition

    init {
        scope.launch {
            state.map { it.voice?.takeIf { _ -> it.isShared && it.isPlaying } }
                .distinctUntilChangedBy { it?.key }
                .dropWhile { it == null }
                .collectLatest(::share)
        }
    }

    private suspend fun share(voice: WarpnetVoice?) {
        do {
            try {
                repository.setStatus(voice)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "failed to change the voice status")
            }
            delay(STATUS_REFRESH_MS)
        } while (voice != null)
    }

    private fun buildPlayer(): ExoPlayer {
        val sources = ProgressiveMediaSource.Factory(
            VoiceDataSource.Factory(repository),
            ExtractorsFactory { arrayOf(Mp3Extractor()) },
        ).setLoadErrorHandlingPolicy(Retrying())
        val speech = AudioAttributes.Builder()
            .setUsage(C.USAGE_MEDIA)
            .setContentType(C.AUDIO_CONTENT_TYPE_SPEECH)
            .build()
        return ExoPlayer.Builder(context, renderersFactory.get(), sources)
            .setAudioAttributes(speech, true)
            .setHandleAudioBecomingNoisy(true)
            .setWakeMode(C.WAKE_MODE_NETWORK)
            .build()
            .also { it.addListener(this) }
    }

    private inner class Retrying : DefaultLoadErrorHandlingPolicy(Int.MAX_VALUE) {
        override fun getRetryDelayMsFor(loadErrorInfo: LoadErrorHandlingPolicy.LoadErrorInfo): Long {
            hasLoadFailed = true
            return if (super.getRetryDelayMsFor(loadErrorInfo) == C.TIME_UNSET) C.TIME_UNSET else LOAD_RETRY_MS
        }
    }

    fun play(voice: WarpnetVoice, from: VoiceList) {
        failed.clear()
        if (state.value.voice?.key == voice.key) {
            toggle()
            list = list.copy(id = from.id)
            relist(from)
            return
        }
        loading?.cancel()
        list = from
        player.setMediaItems(from.voices.map(::toMediaItem), from.voices.indexOfFirst { it.key == voice.key }.coerceAtLeast(0), 0)
        if (player.shuffleModeEnabled) shuffle()
        start()
        loadAhead()
    }

    fun toggle() {
        if (state.value.voice == null) return
        if (state.value.isPlaying) {
            player.pause()
        } else {
            failed.clear()
            start()
        }
    }

    fun resume() {
        if (!state.value.isPlaying) toggle()
    }

    fun pause() {
        if (state.value.voice != null) player.pause()
    }

    private fun start() {
        if (player.playbackState == Player.STATE_IDLE) player.prepare()
        player.play()
        publish()
        ContextCompat.startForegroundService(context, Intent(context, VoicePlaybackService::class.java))
    }

    fun next() {
        if (state.value.voice == null) return
        failed.clear()
        if (player.hasNextMediaItem()) {
            player.seekToNextMediaItem()
        } else {
            player.seekToDefaultPosition(player.currentTimeline.getFirstWindowIndex(player.shuffleModeEnabled))
        }
        start()
    }

    fun previous() {
        if (state.value.voice == null) return
        failed.clear()
        player.seekToPrevious()
        start()
    }

    fun seekTo(positionMs: Long) {
        if (state.value.voice != null) player.seekTo(positionMs)
    }

    fun toggleShuffle() {
        player.shuffleModeEnabled = !player.shuffleModeEnabled
        if (player.shuffleModeEnabled) shuffle()
        loadAhead()
    }

    fun toggleRepeat() {
        player.repeatMode = when (player.repeatMode) {
            Player.REPEAT_MODE_OFF -> Player.REPEAT_MODE_ALL
            Player.REPEAT_MODE_ALL -> Player.REPEAT_MODE_ONE
            else -> Player.REPEAT_MODE_OFF
        }
    }

    fun toggleShared() = _state.update { it.copy(isShared = !it.isShared) }

    fun stop() {
        if (state.value.voice == null) return
        loading?.cancel()
        list = VoiceList()
        failed.clear()
        player.stop()
        player.clearMediaItems()
        publish()
    }

    fun reset() {
        stop()
        _state.update { it.copy(isShared = false) }
    }

    fun relist(fresh: VoiceList) {
        val current = state.value.voice ?: return
        if (fresh.id != list.id) return
        val place = fresh.voices.indexOfFirst { it.key == current.key }
        if (place < 0) return
        val known = list.voices.size
        val isGrown = fresh.voices.take(known) == list.voices
        list = fresh
        if (isGrown && fresh.voices.size == known) return
        if (isGrown) {
            player.addMediaItems(fresh.voices.drop(known).map(::toMediaItem))
        } else {
            player.removeMediaItems(player.currentMediaItemIndex + 1, player.mediaItemCount)
            player.removeMediaItems(0, player.currentMediaItemIndex)
            player.replaceMediaItem(0, toMediaItem(fresh.voices[place]))
            player.addMediaItems(fresh.voices.drop(place + 1).map(::toMediaItem))
            player.addMediaItems(0, fresh.voices.take(place).map(::toMediaItem))
        }
        if (player.shuffleModeEnabled) shuffle()
    }

    fun update(voice: WarpnetVoice) {
        list = list.copy(voices = list.voices.map { if (it.key == voice.key) voice else it })
        placesOf(voice).forEach { player.replaceMediaItem(it, toMediaItem(voice)) }
    }

    fun forget(voice: WarpnetVoice) {
        if (state.value.voice?.key == voice.key) {
            stop()
            return
        }
        list = list.copy(voices = list.voices.filter { it.key != voice.key })
        placesOf(voice).reversed().forEach(player::removeMediaItem)
    }

    private fun placesOf(voice: WarpnetVoice): List<Int> =
        if (state.value.voice == null) emptyList() else (0 until player.mediaItemCount).filter { player.getMediaItemAt(it).mediaId == voice.key }

    private fun shuffle() {
        if (player.mediaItemCount == 0) return
        val current = player.currentMediaItemIndex
        val order = listOf(current) + (0 until player.mediaItemCount).filter { it != current }.shuffled()
        player.setShuffleOrder(DefaultShuffleOrder(order.toIntArray(), Random.nextLong()))
    }

    private fun loadAhead() {
        val isNearEnd = player.shuffleModeEnabled || player.currentMediaItemIndex >= player.mediaItemCount - 2
        if (list.loadMore == null || !isNearEnd || loading?.isActive == true) return
        loading = scope.launch {
            do {
                val isGrown = loadPage()
            } while (isGrown && player.shuffleModeEnabled)
            if (player.playbackState == Player.STATE_ENDED) onEnded()
        }
    }

    private suspend fun loadPage(): Boolean {
        val current = list
        val loadMore = current.loadMore ?: return false
        val page = try {
            loadMore(current.voices.size)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Timber.tag(TAG).w(e, "failed to load more voices")
            return false
        }
        if (list !== current) return false
        val voices = current.voices.plusNew(page.voices)
        val isGrown = voices.size > current.voices.size
        relist(current.copy(voices = voices, loadMore = loadMore.takeIf { isGrown && page.hasMore }))
        return isGrown && list !== current
    }

    private fun onEnded() {
        if (player.hasNextMediaItem()) {
            player.seekToNextMediaItem()
        } else {
            player.pause()
            player.seekToDefaultPosition(player.currentMediaItemIndex)
        }
    }

    private suspend fun giveUp() {
        val voice = state.value.voice ?: return
        failed += voice.key
        hasLoadFailed = false
        if (findAvailable() == C.INDEX_UNSET && player.repeatMode != Player.REPEAT_MODE_ONE) loadPage()
        if (state.value.voice?.key != voice.key || !player.playWhenReady) return
        val next = findAvailable()
        if (next == C.INDEX_UNSET) {
            player.pause()
            player.stop()
            tell(R.string.voice_error_play, voice)
        } else {
            player.seekToDefaultPosition(next)
            player.prepare()
            tell(R.string.voice_skipped, voice)
        }
    }

    private fun findAvailable(): Int {
        if (player.repeatMode == Player.REPEAT_MODE_ONE) return C.INDEX_UNSET
        var index = player.currentMediaItemIndex
        repeat(player.mediaItemCount) {
            index = player.currentTimeline.getNextWindowIndex(index, player.repeatMode, player.shuffleModeEnabled)
            if (index == C.INDEX_UNSET || player.getMediaItemAt(index).mediaId !in failed) return index
        }
        return C.INDEX_UNSET
    }

    private fun tell(text: Int, voice: WarpnetVoice) =
        Toast.makeText(context, context.getString(text, voice.name), Toast.LENGTH_LONG).show()

    private fun watchStall() {
        val isStalled = player.playWhenReady && !isSuppressed && player.playbackState == Player.STATE_BUFFERING
        if (!isStalled) {
            stalled?.cancel()
            stalled = null
            return
        }
        if (stalled != null) return
        stalled = scope.launch {
            delay(GIVE_UP_MS)
            if (!hasLoadFailed) delay(GIVE_UP_MS)
            stalled = null
            giveUp()
        }
    }

    private fun prepareAhead() {
        val wanted = if (state.value.isPlaying) {
            listOf(player.currentMediaItemIndex, player.nextMediaItemIndex)
                .filter { it != C.INDEX_UNSET }
                .mapNotNull { voiceOf(player.getMediaItemAt(it)) }
                .distinctBy { it.audioKey }
        } else {
            emptyList()
        }
        if (wanted == prepared) return
        prepared = wanted
        preparing?.cancel()
        preparing = scope.launch { wanted.forEach { repository.prepare(it) } }
    }

    private val isSuppressed: Boolean
        get() = player.playbackSuppressionReason != Player.PLAYBACK_SUPPRESSION_REASON_NONE

    override fun onMediaItemTransition(mediaItem: MediaItem?, reason: Int) {
        stalled?.cancel()
        stalled = null
        hasLoadFailed = false
        publish()
        loadAhead()
    }

    override fun onPlaybackStateChanged(playbackState: Int) {
        if (playbackState == Player.STATE_READY) {
            hasLoadFailed = false
            if (player.playWhenReady) failed.clear()
        }
        if (playbackState == Player.STATE_ENDED && player.mediaItemCount > 0 && loading?.isActive != true) onEnded()
    }

    override fun onPlayerError(error: PlaybackException) {
        Timber.tag(TAG).w(error, "voice playback failed")
        scope.launch { giveUp() }
    }

    override fun onEvents(player: Player, events: Player.Events) = publish()

    private fun publish() {
        val voice = player.currentMediaItem?.let(::voiceOf)
        val isPlaying = voice != null && player.playWhenReady && !isSuppressed && player.playbackState != Player.STATE_ENDED
        _state.update {
            it.copy(
                voice = voice,
                isPlaying = isPlaying,
                isLoading = isPlaying && player.playbackState != Player.STATE_READY,
                isShuffled = player.shuffleModeEnabled,
                repeatMode = player.repeatMode,
                positionMs = player.currentPosition,
            )
        }
        watchStall()
        prepareAhead()
    }

    private fun voiceOf(item: MediaItem) = item.localConfiguration?.tag as? WarpnetVoice

    private fun toMediaItem(voice: WarpnetVoice): MediaItem = MediaItem.Builder()
        .setMediaId(voice.key)
        .setUri(voice.soundUri())
        .setTag(voice)
        .build()

    private companion object {
        const val TAG = "VoicePlayer"
        const val STATUS_REFRESH_MS = 60_000L
        const val GIVE_UP_MS = 30_000L
        const val LOAD_RETRY_MS = 2_000L
    }
}
