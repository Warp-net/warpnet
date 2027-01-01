/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import android.content.Context
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import dagger.hilt.android.qualifiers.ApplicationContext
import javax.inject.Inject
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.voices.VoiceList
import site.warpnet.warpdroid.voices.VoicePlayer
import site.warpnet.warpdroid.voices.VoicesRepository
import site.warpnet.warpdroid.voices.plusNew
import site.warpnet.warpdroid.voices.voiceText
import timber.log.Timber

enum class SearchProgress { IDLE, SHORT, ASKING, LIMITED, FAILED, DONE }

@HiltViewModel
class VoiceSearchViewModel @Inject constructor(
    @ApplicationContext private val context: Context,
    private val repository: VoicesRepository,
    private val player: VoicePlayer,
) : ViewModel() {

    data class State(
        val query: String = "",
        val near: List<WarpnetVoice> = emptyList(),
        val network: List<WarpnetVoice> = emptyList(),
        val progress: SearchProgress = SearchProgress.IDLE,
        val error: String = "",
    )

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    private var searching: Job? = null

    fun currentList(): VoiceList = _state.value.let { VoiceList("search-${it.query}", it.near.plusNew(it.network)) }

    fun search(text: String) {
        val query = text.trim()
        if (query == _state.value.query) return
        searching?.cancel()
        if (query.isEmpty()) {
            _state.value = State()
            return
        }
        val isLongEnough = query.count(Char::isLetterOrDigit) >= MIN_LETTERS
        _state.update { it.copy(query = query, progress = if (isLongEnough) SearchProgress.ASKING else SearchProgress.SHORT) }
        searching = viewModelScope.launch {
            try {
                delay(TYPING_PAUSE_MS)
                find(query, false)
                if (!isLongEnough) return@launch
                delay(NETWORK_PAUSE_MS)
                while (find(query, true)) {
                    _state.update { it.copy(progress = SearchProgress.LIMITED) }
                    delay(LIMITED_PAUSE_MS)
                }
                _state.update { it.copy(progress = SearchProgress.DONE) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "failed to search voices")
                _state.update { it.copy(progress = SearchProgress.FAILED, error = e.voiceText(context, R.string.voice_error_search)) }
            }
        }
    }

    private suspend fun find(query: String, isNetwork: Boolean): Boolean {
        val found = repository.search(query, isNetwork)
        _state.update { it.copy(near = found.near.orEmpty(), network = found.network.orEmpty()) }
        player.relist(currentList())
        return found.isLimited
    }

    private companion object {
        const val TAG = "VoiceSearchViewModel"
        const val TYPING_PAUSE_MS = 150L
        const val NETWORK_PAUSE_MS = 250L
        const val LIMITED_PAUSE_MS = 6_000L
        const val MIN_LETTERS = 3
    }
}
