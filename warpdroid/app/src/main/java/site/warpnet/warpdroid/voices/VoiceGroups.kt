/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import site.warpnet.transport.dto.WarpnetVoice

data class VoiceAlbum(val name: String, val voices: List<WarpnetVoice>)

data class VoiceSpeaker(val name: String, val albums: List<VoiceAlbum>) {
    val voices: List<WarpnetVoice>
        get() = albums.flatMap { it.voices }
}

fun WarpnetVoice.isSameSpeaker(other: WarpnetVoice) = speaker.lowercase() == other.speaker.lowercase()

fun WarpnetVoice.isSameAlbum(other: WarpnetVoice) = isSameSpeaker(other) && album.lowercase() == other.album.lowercase()

fun List<WarpnetVoice>.bySpeakers(): List<VoiceSpeaker> = runs(WarpnetVoice::isSameSpeaker).map { voices ->
    VoiceSpeaker(voices.first().speaker, voices.runs(WarpnetVoice::isSameAlbum).map { VoiceAlbum(it.first().album, it) })
}

fun List<WarpnetVoice>.byUpdates(): List<List<WarpnetVoice>> =
    runs { a, b -> a.userId == b.userId && a.createdAt == b.createdAt }

fun List<WarpnetVoice>.plusNew(more: List<WarpnetVoice>): List<WarpnetVoice> {
    val known = mapTo(HashSet()) { it.key }
    return this + more.filter { known.add(it.key) }
}

fun List<WarpnetVoice>.shifted(voice: WarpnetVoice, step: Int): List<WarpnetVoice> {
    val from = indexOfFirst { it.key == voice.key }
    val to = from + step
    if (from < 0 || getOrNull(to)?.isSameAlbum(voice) != true) return this
    return toMutableList().apply { add(to, removeAt(from)) }
}

private fun List<WarpnetVoice>.runs(isSame: (WarpnetVoice, WarpnetVoice) -> Boolean): List<List<WarpnetVoice>> {
    val runs = mutableListOf<MutableList<WarpnetVoice>>()
    for (voice in this) {
        val last = runs.lastOrNull()
        if (last != null && isSame(last.last(), voice)) last += voice else runs += mutableListOf(voice)
    }
    return runs
}
