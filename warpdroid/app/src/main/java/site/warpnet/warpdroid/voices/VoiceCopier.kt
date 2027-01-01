/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import android.content.Context
import android.widget.Toast
import dagger.hilt.android.qualifiers.ApplicationContext
import javax.inject.Inject
import javax.inject.Singleton
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.di.ApplicationScope
import timber.log.Timber

enum class CopyState { NONE, COPYING, WAITING, ADDED }

@Singleton
class VoiceCopier @Inject constructor(
    @ApplicationContext private val context: Context,
    private val repository: VoicesRepository,
    @ApplicationScope private val scope: CoroutineScope,
) {
    private val _states = MutableStateFlow<Map<String, CopyState>>(emptyMap())
    val states: StateFlow<Map<String, CopyState>> = _states.asStateFlow()

    private val watched = mutableMapOf<String, WarpnetVoice>()
    private var watching: Job? = null

    fun add(voice: WarpnetVoice) {
        keep(voice, CopyState.COPYING)
        scope.launch {
            try {
                val state = repository.copy(voice).voice.copyState
                keep(voice, state)
                if (state != CopyState.ADDED) watch(voice)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Timber.tag(TAG).w(e, "failed to add a voice")
                _states.update { it - voice.audioKey }
                Toast.makeText(context, e.voiceText(context, R.string.voice_error_add), Toast.LENGTH_LONG).show()
            }
        }
    }

    fun resume(voice: WarpnetVoice) {
        if (!voice.isCopying || voice.audioKey in _states.value) return
        keep(voice, voice.copyState)
        watch(voice)
    }

    fun forget(voice: WarpnetVoice) {
        watched.remove(voice.audioKey)
        _states.update { it - voice.audioKey }
    }

    fun reset() {
        watching?.cancel()
        watched.clear()
        _states.value = emptyMap()
    }

    private fun keep(voice: WarpnetVoice, state: CopyState) = _states.update { it + (voice.audioKey to state) }

    private fun watch(voice: WarpnetVoice) {
        watched[voice.audioKey] = voice
        if (watching?.isActive == true) return
        watching = scope.launch {
            while (watched.isNotEmpty()) {
                delay(CHECK_MS)
                watched.values.toList().forEach { check(it) }
            }
        }
    }

    private suspend fun check(voice: WarpnetVoice) {
        val state = try {
            repository.copy(voice).voice.copyState
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Timber.tag(TAG).w(e, "failed to check a voice being copied")
            return
        }
        if (voice.audioKey !in watched) return
        keep(voice, state)
        if (state == CopyState.ADDED) watched.remove(voice.audioKey)
    }

    private companion object {
        const val TAG = "VoiceCopier"
        const val CHECK_MS = 2_000L
    }
}

val WarpnetVoice.copyState: CopyState
    get() = when {
        isWaiting -> CopyState.WAITING
        isCopying -> CopyState.COPYING
        else -> CopyState.ADDED
    }
