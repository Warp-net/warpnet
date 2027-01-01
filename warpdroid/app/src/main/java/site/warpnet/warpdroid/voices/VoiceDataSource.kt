/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import android.net.Uri
import androidx.annotation.OptIn
import androidx.core.net.toUri
import androidx.media3.common.C
import androidx.media3.common.PlaybackException
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.BaseDataSource
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSourceException
import androidx.media3.datasource.DataSpec
import java.io.IOException
import java.io.InterruptedIOException
import kotlinx.coroutines.runBlocking
import site.warpnet.transport.dto.WarpnetVoice

fun WarpnetVoice.soundUri(): Uri = "warpnet://voice".toUri().buildUpon()
    .appendPath(userId)
    .appendPath(audioKey)
    .appendQueryParameter("size", size.toString())
    .build()

@OptIn(UnstableApi::class)
class VoiceDataSource(private val repository: VoicesRepository) : BaseDataSource(true) {

    private var uri: Uri? = null
    private var userId = ""
    private var audioKey = ""
    private var size = 0L
    private var position = 0L
    private var remaining = 0L
    private var part: SoundPart? = null
    private var sound = ByteArray(0)
    private var isOpened = false

    override fun open(dataSpec: DataSpec): Long {
        transferInitializing(dataSpec)
        val path = dataSpec.uri.pathSegments
        if (path.size != 2) throw IOException("not a voice: ${dataSpec.uri}")
        uri = dataSpec.uri
        userId = path[0]
        audioKey = path[1]
        size = dataSpec.uri.getQueryParameter("size")?.toLongOrNull() ?: 0
        if (dataSpec.position > size) {
            throw DataSourceException(PlaybackException.ERROR_CODE_IO_READ_POSITION_OUT_OF_RANGE)
        }
        position = dataSpec.position
        remaining = size - position
        if (dataSpec.length != C.LENGTH_UNSET.toLong()) remaining = minOf(remaining, dataSpec.length)
        isOpened = true
        transferStarted(dataSpec)
        return remaining
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (length == 0) return 0
        if (remaining == 0L) return C.RESULT_END_OF_INPUT
        val wanted = partAt(position, size)
        if (wanted != part) load(wanted)
        val from = (position - wanted.offset).toInt()
        val count = minOf(length.toLong(), remaining, (sound.size - from).toLong()).toInt()
        sound.copyInto(buffer, offset, from, from + count)
        position += count
        remaining -= count
        bytesTransferred(count)
        return count
    }

    private fun load(wanted: SoundPart) {
        sound = try {
            runBlocking { repository.getSound(userId, audioKey, size, wanted) }
        } catch (_: InterruptedException) {
            throw InterruptedIOException()
        } catch (e: IOException) {
            throw e
        } catch (e: Exception) {
            throw IOException("a voice could not be loaded", e)
        }
        part = wanted
    }

    override fun getUri(): Uri? = uri

    override fun close() {
        uri = null
        part = null
        sound = ByteArray(0)
        if (isOpened) {
            isOpened = false
            transferEnded()
        }
    }

    class Factory(private val repository: VoicesRepository) : DataSource.Factory {
        override fun createDataSource(): DataSource = VoiceDataSource(repository)
    }
}
