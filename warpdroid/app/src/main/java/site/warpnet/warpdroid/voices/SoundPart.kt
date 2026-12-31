/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import site.warpnet.transport.WarpnetLimits.FIRST_SOUND_PART_BYTES
import site.warpnet.transport.WarpnetLimits.NEXT_SOUND_PART_BYTES

data class SoundPart(val offset: Long, val size: Int)

fun partAt(position: Long, soundSize: Long): SoundPart {
    if (position < FIRST_SOUND_PART_BYTES) return SoundPart(0, minOf(FIRST_SOUND_PART_BYTES.toLong(), soundSize).toInt())
    val offset = position - (position - FIRST_SOUND_PART_BYTES) % NEXT_SOUND_PART_BYTES
    return SoundPart(offset, minOf(NEXT_SOUND_PART_BYTES.toLong(), soundSize - offset).toInt())
}

fun partsOf(soundSize: Long): Sequence<SoundPart> = sequence {
    var offset = 0L
    while (offset < soundSize) {
        val part = partAt(offset, soundSize)
        yield(part)
        offset += part.size
    }
}
