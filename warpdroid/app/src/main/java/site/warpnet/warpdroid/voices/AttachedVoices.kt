/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import site.warpnet.transport.WarpnetLimits.MAX_ATTACHED_VOICES
import site.warpnet.transport.dto.WarpnetVoice

fun List<WarpnetVoice>?.attachedBy(authorId: String): List<WarpnetVoice> = orEmpty()
    .filter { it.id.isNotEmpty() && it.title.isNotEmpty() && it.audioKey.isNotEmpty() }
    .take(MAX_ATTACHED_VOICES)
    .map { it.copy(userId = authorId) }

fun List<WarpnetVoice>.names(): String = joinToString("\n") { it.name }

fun String.withoutVoiceNames(voices: List<WarpnetVoice>?): String {
    if (voices.isNullOrEmpty()) return this
    val isOnlyNames = split("\n").withIndex().all { (index, line) -> line == voices.getOrNull(index)?.name }
    return if (isOnlyNames) "" else this
}
