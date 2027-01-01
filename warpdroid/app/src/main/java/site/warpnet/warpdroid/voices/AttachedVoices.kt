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
