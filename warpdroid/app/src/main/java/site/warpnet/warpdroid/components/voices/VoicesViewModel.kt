/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import android.content.Context
import androidx.annotation.StringRes
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import dagger.hilt.android.qualifiers.ApplicationContext
import javax.inject.Inject
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.db.AccountManager
import site.warpnet.warpdroid.voices.VoiceCopier
import site.warpnet.warpdroid.voices.VoiceList
import site.warpnet.warpdroid.voices.VoicePlayer
import site.warpnet.warpdroid.voices.VoicesPage
import site.warpnet.warpdroid.voices.VoicesRepository
import site.warpnet.warpdroid.voices.isSameAlbum
import site.warpnet.warpdroid.voices.plusNew
import site.warpnet.warpdroid.voices.shifted
import site.warpnet.warpdroid.voices.voiceText
import timber.log.Timber

@HiltViewModel
class VoicesViewModel @Inject constructor(
    @ApplicationContext private val context: Context,
    private val repository: VoicesRepository,
    private val player: VoicePlayer,
    private val copier: VoiceCopier,
    accountManager: AccountManager,
) : ViewModel() {

    data class State(
        val isUpdates: Boolean = false,
        val page: VoicesPage = VoicesPage(emptyList()),
        val isLoading: Boolean = false,
        val isFailed: Boolean = false,
    ) {
        val voices: List<WarpnetVoice>
            get() = page.voices
    }

    private val ownId = accountManager.activeAccount?.accountId.orEmpty()
    private var userId = ""

    val isSelf: Boolean
        get() = userId == ownId

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    private val _messages = Channel<String>(Channel.BUFFERED)
    val messages = _messages.receiveAsFlow()

    private var loading: Job? = null

    fun open(accountId: String) {
        if (userId.isNotEmpty()) return
        userId = accountId
        show(false)
    }

    fun show(isUpdates: Boolean) {
        _state.value = State(isUpdates)
        load {
            val saved = repository.savedVoices(listId(isUpdates))
            if (saved != null) _state.update { it.copy(page = saved) }
            fetch(0)
        }
    }

    fun refresh() {
        if (userId.isNotEmpty()) load { reload() }
    }

    fun loadMore() {
        val state = _state.value
        if (state.isLoading || !state.page.hasMore) return
        load { fetch(state.voices.size) }
    }

    fun currentList(): VoiceList {
        val state = _state.value
        val isUpdates = state.isUpdates
        val loadMore: suspend (Int) -> VoicesPage = { offset -> request(isUpdates, offset) }
        return VoiceList(listId(isUpdates), state.voices, loadMore.takeIf { state.page.hasMore })
    }

    fun groupList(
        voices: List<WarpnetVoice>,
        name: String,
        isSame: (WarpnetVoice, WarpnetVoice) -> Boolean,
    ): VoiceList {
        val state = _state.value
        val first = voices.first()
        val start = state.voices.indexOf(first)
        val isCut = state.page.hasMore && start + voices.size == state.voices.size
        val loadMore: suspend (Int) -> VoicesPage = { offset ->
            val page = request(false, start + offset)
            val same = page.voices.takeWhile { isSame(it, first) }
            page.copy(voices = same, hasMore = page.hasMore && same.size == page.voices.size)
        }
        return VoiceList("${listId(false)}-$name", voices, loadMore.takeIf { isCut })
    }

    private suspend fun request(isUpdates: Boolean, offset: Int): VoicesPage =
        if (isUpdates) repository.getUpdates(offset) else repository.getVoices(userId, offset)

    private fun listId(isUpdates: Boolean) = if (isUpdates) "updates-$ownId" else "voices-$userId"

    private fun load(block: suspend () -> Unit) {
        loading?.cancel()
        loading = viewModelScope.launch {
            _state.update { it.copy(isLoading = true, isFailed = false) }
            try {
                block()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "failed to load voices")
                _state.update { it.copy(isFailed = true) }
            }
            _state.update { it.copy(isLoading = false) }
        }
    }

    private suspend fun fetch(offset: Int) {
        val shown = _state.value.voices
        val page = request(_state.value.isUpdates, offset)
        if (page.isOffline && page.voices.isEmpty() && shown.isNotEmpty()) {
            _state.update { it.copy(page = it.page.copy(isOffline = true, hasMore = false)) }
            return
        }
        keep(if (offset == 0) page else page.copy(voices = shown.plusNew(page.voices)))
    }

    private suspend fun reload() {
        val isUpdates = _state.value.isUpdates
        val wanted = _state.value.voices.size
        var page = request(isUpdates, 0)
        if (page.isOffline && page.voices.isEmpty() && wanted > 0) {
            _state.update { it.copy(page = it.page.copy(isOffline = true, hasMore = false)) }
            return
        }
        while (page.hasMore && page.voices.size < wanted) {
            val more = request(isUpdates, page.voices.size)
            val voices = page.voices.plusNew(more.voices)
            if (voices.size == page.voices.size) break
            page = more.copy(voices = voices)
        }
        keep(page)
        player.relist(currentList())
    }

    private suspend fun keep(page: VoicesPage) {
        _state.update { it.copy(page = page) }
        repository.saveVoices(listId(_state.value.isUpdates), page)
    }

    suspend fun watchCopying() {
        while (true) {
            delay(COPY_CHECK_MS)
            if (loading?.isActive == true) continue
            try {
                reload()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "failed to check the copied voices")
            }
        }
    }

    fun onSaved(voice: WarpnetVoice) {
        player.update(voice)
        refresh()
    }

    fun delete(voice: WarpnetVoice) = change(R.string.voice_error_delete) {
        repository.delete(voice.id)
        player.forget(voice)
        copier.forget(voice)
        val page = _state.value.page
        keep(page.copy(voices = page.voices.filter { it.key != voice.key }, total = page.total - 1))
    }

    fun move(voice: WarpnetVoice, step: Int) = change(R.string.voice_error_order) {
        if (step > 0 && _state.value.page.hasMore && _state.value.voices.lastOrNull()?.key == voice.key) fetch(_state.value.voices.size)
        val page = _state.value.page
        val voices = page.voices.shifted(voice, step)
        if (voices === page.voices) return@change
        val next = voices.getOrNull(voices.indexOfFirst { it.key == voice.key } + 1)
        repository.move(voice.id, next?.takeIf { it.isSameAlbum(voice) }?.id.orEmpty())
        keep(page.copy(voices = voices))
        player.relist(currentList())
    }

    fun renameAlbum(voice: WarpnetVoice, title: String) = change(R.string.voice_error_save) {
        repository.renameAlbum(voice.speaker, voice.album, title)
        reload()
    }

    fun deleteAlbum(voice: WarpnetVoice) = change(R.string.voice_error_save) {
        repository.deleteAlbum(voice.speaker, voice.album)
        reload()
    }

    private fun change(@StringRes failure: Int, block: suspend () -> Unit) {
        viewModelScope.launch {
            try {
                block()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "a voices request failed")
                _messages.trySend(e.voiceText(context, failure))
            }
        }
    }

    private companion object {
        const val TAG = "VoicesViewModel"
        const val COPY_CHECK_MS = 2_000L
    }
}
