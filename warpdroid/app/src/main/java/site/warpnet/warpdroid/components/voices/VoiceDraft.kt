/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import android.widget.Toast
import androidx.annotation.StringRes
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.text.Normalizer
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import site.warpnet.transport.WarpnetLimits.MAX_VOICE_BYTES
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.voices.VoicesRepository
import site.warpnet.warpdroid.voices.voiceText
import timber.log.Timber

class VoiceDraft(
    private val context: Context,
    private val repository: VoicesRepository,
    private val scope: CoroutineScope,
    private val onSaved: (WarpnetVoice) -> Unit,
    private val onClose: () -> Unit,
) {
    var stored by mutableStateOf<WarpnetVoice?>(null)
        private set
    var speaker by mutableStateOf("")
        private set
    var title by mutableStateOf("")
        private set
    var album by mutableStateOf("")
        private set
    var isUploading by mutableStateOf(false)
        private set
    var isSaving by mutableStateOf(false)
        private set
    var isNew by mutableStateOf(false)
        private set

    private var isSpeakerTouched = false
    private var isTitleTouched = false
    private var isClosed = false

    val isReady: Boolean
        get() = !isUploading && !isSaving && title.isNotBlank()

    fun edit(voice: WarpnetVoice) {
        stored = voice
        speaker = voice.speaker
        title = voice.title
        album = voice.album
    }

    fun changeSpeaker(text: String) {
        speaker = text
        isSpeakerTouched = true
    }

    fun changeTitle(text: String) {
        title = text
        isTitleTouched = true
    }

    fun changeAlbum(text: String) {
        album = text
    }

    fun upload(uri: Uri) {
        isNew = true
        isUploading = true
        scope.launch {
            try {
                val (name, sound) = withContext(Dispatchers.IO) { read(uri) }
                if (sound == null) {
                    say(context.getString(R.string.voice_error_too_large))
                    close()
                    return@launch
                }
                nameFromFile(name).let { (speaker, title) -> fill(speaker, title) }
                val added = repository.upload(name, sound)
                if (added.isDuplicate) {
                    if (!isClosed) {
                        say(context.getString(R.string.voice_already_added))
                        onSaved(added.voice)
                        close()
                    }
                    return@launch
                }
                stored = added.voice
                if (isClosed) discard() else fill(added.voice.speaker, added.voice.title)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                fail(e, R.string.voice_error_upload)
                close()
            } finally {
                isUploading = false
            }
        }
    }

    fun save() {
        val voice = stored ?: return
        if (!isReady) return
        isSaving = true
        scope.launch {
            try {
                onSaved(repository.edit(voice.id, speaker, title, album))
                close()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                fail(e, R.string.voice_error_save)
            } finally {
                isSaving = false
            }
        }
    }

    fun cancel() {
        if (isSaving) return
        close()
        if (isNew) scope.launch { discard() }
    }

    private fun fill(speaker: String, title: String) {
        if (!isSpeakerTouched) this.speaker = speaker
        if (!isTitleTouched) this.title = title
    }

    private suspend fun discard() {
        val voice = stored ?: return
        try {
            repository.delete(voice.id)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Timber.tag(TAG).w(e, "failed to drop a cancelled voice")
        }
    }

    private fun read(uri: Uri): Pair<String, ByteArray?> {
        val resolver = context.contentResolver
        val name = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)
            ?.use { if (it.moveToFirst()) it.getString(0) else null }
            .orEmpty()
        val input = resolver.openInputStream(uri) ?: throw IOException("the file cannot be opened")
        val limit = MAX_VOICE_BYTES.toInt()
        val sound = input.use { it.readAtMost(limit + 1) }
        return name to sound.takeIf { it.size <= limit }
    }

    private fun close() {
        if (isClosed) return
        isClosed = true
        onClose()
    }

    private fun fail(e: Exception, @StringRes text: Int) {
        Timber.tag(TAG).w(e, "a voice was not saved")
        if (!isClosed) say(e.voiceText(context, text))
    }

    private fun say(text: String) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()

    private companion object {
        const val TAG = "VoiceDraft"
    }
}

private fun InputStream.readAtMost(limit: Int): ByteArray {
    val output = ByteArrayOutputStream()
    val buffer = ByteArray(64 * 1024)
    while (output.size() < limit) {
        val count = read(buffer, 0, minOf(buffer.size, limit - output.size()))
        if (count < 0) break
        output.write(buffer, 0, count)
    }
    return output.toByteArray()
}

private val SPACES = Regex("\\s+")
private val SEPARATOR = Regex(" [-–—] ")

internal fun nameFromFile(fileName: String): Pair<String, String> {
    val bare = fileName.replace(Regex("\\.mp3$", RegexOption.IGNORE_CASE), "").replace('_', ' ')
    val name = Normalizer.normalize(bare.split(SPACES).filter(String::isNotEmpty).joinToString(" "), Normalizer.Form.NFC)
    val dash = SEPARATOR.find(name) ?: return "" to name
    return name.take(dash.range.first).trim() to name.drop(dash.range.last + 1).trim()
}
