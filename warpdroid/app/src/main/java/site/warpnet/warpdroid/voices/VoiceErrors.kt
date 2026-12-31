/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import android.content.Context
import androidx.annotation.StringRes
import site.warpnet.transport.WarpnetException
import site.warpnet.warpdroid.R

private val NODE_TEXTS = mapOf(
    "This voice message is already in your voices" to R.string.voice_already_added,
    "Less than 1 GB of free disk space is left, the voice message was not added" to R.string.voice_error_disk,
    "The voice message is too large: 36 MB is the maximum" to R.string.voice_error_too_large,
    "Only mp3 files can be added" to R.string.voice_error_not_mp3,
    "The voice message needs a title" to R.string.voice_error_no_title,
    "The album needs a name" to R.string.voice_error_no_album_name,
    "The search text is too long" to R.string.voice_error_long_search,
)

fun Throwable.voiceText(context: Context, @StringRes fallback: Int): String {
    val text = when (val error = warpnetError()) {
        is WarpnetException.ProtocolError -> NODE_TEXTS[error.serverMessage]
        is WarpnetException.NotConnected,
        is WarpnetException.NotInitialised,
        is WarpnetException.TransportFailure,
        -> R.string.voice_error_no_node
        else -> null
    }
    return context.getString(text ?: fallback)
}

fun Throwable.isFromNode(text: String): Boolean = (warpnetError() as? WarpnetException.ProtocolError)?.serverMessage == text

private fun Throwable.warpnetError(): WarpnetException? =
    generateSequence(this) { it.cause }.filterIsInstance<WarpnetException>().firstOrNull()
