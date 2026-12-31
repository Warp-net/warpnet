/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import com.squareup.moshi.JsonReader
import com.squareup.moshi.Moshi
import com.squareup.moshi.adapter
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import javax.inject.Inject
import javax.inject.Singleton
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import okio.Buffer
import okio.ByteString.Companion.decodeBase64
import okio.ByteString.Companion.toByteString
import site.warpnet.transport.ConnectionState
import site.warpnet.transport.ProtocolIds
import site.warpnet.transport.WarpnetClient
import site.warpnet.transport.dto.AddedVoiceResponse
import site.warpnet.transport.dto.CopyVoiceEvent
import site.warpnet.transport.dto.DeleteAlbumEvent
import site.warpnet.transport.dto.DeleteVoiceEvent
import site.warpnet.transport.dto.EditVoiceEvent
import site.warpnet.transport.dto.GetVoiceEvent
import site.warpnet.transport.dto.GetVoiceSoundEvent
import site.warpnet.transport.dto.GetVoiceStatusEvent
import site.warpnet.transport.dto.GetVoiceUpdatesEvent
import site.warpnet.transport.dto.GetVoicesEvent
import site.warpnet.transport.dto.MoveVoiceEvent
import site.warpnet.transport.dto.RenameAlbumEvent
import site.warpnet.transport.dto.SearchVoicesEvent
import site.warpnet.transport.dto.SearchVoicesResponse
import site.warpnet.transport.dto.SetVoiceStatusEvent
import site.warpnet.transport.dto.UploadVoiceEvent
import site.warpnet.transport.dto.VoiceStatusResponse
import site.warpnet.transport.dto.VoicesResponse
import site.warpnet.transport.dto.WarpnetVoice

private const val PAGE_SIZE = 50
private const val END_CURSOR = "end"
private const val CONNECTION_WAIT_MS = 10_000L
private const val RETRY_MS = 2_000L
private const val SOUND_REPLACED = "voices: the sound was replaced, start over"
private const val VOICE_NOT_FOUND = "voice not found"

data class VoicesPage(
    val voices: List<WarpnetVoice>,
    val total: Int = voices.size,
    val hasMore: Boolean = false,
    val isOffline: Boolean = false,
    val isUnsupported: Boolean = false,
)

@Singleton
@OptIn(ExperimentalStdlibApi::class)
class VoicesRepository @Inject constructor(
    private val client: WarpnetClient,
    private val store: VoiceStore,
    private val moshi: Moshi,
) {
    private val fetches = ConcurrentHashMap<String, Mutex>()

    suspend fun getVoices(userId: String, offset: Int): VoicesPage =
        ask<GetVoicesEvent, VoicesResponse>(ProtocolIds.PUBLIC_GET_VOICES, GetVoicesEvent(userId, PAGE_SIZE, offset.toString())).toPage()

    suspend fun getUpdates(offset: Int): VoicesPage =
        ask<GetVoiceUpdatesEvent, VoicesResponse>(
            ProtocolIds.PRIVATE_GET_VOICE_UPDATES,
            GetVoiceUpdatesEvent(PAGE_SIZE, offset.toString()),
        ).toPage()

    suspend fun search(query: String, isNetwork: Boolean): SearchVoicesResponse =
        ask(ProtocolIds.PRIVATE_GET_VOICE_SEARCH, SearchVoicesEvent(query, isNetwork))

    suspend fun getStatus(userId: String): WarpnetVoice? =
        ask<GetVoiceStatusEvent, VoiceStatusResponse>(ProtocolIds.PUBLIC_GET_VOICE_STATUS, GetVoiceStatusEvent(userId)).voice

    suspend fun setStatus(voice: WarpnetVoice?) = send(ProtocolIds.PRIVATE_POST_VOICE_STATUS, SetVoiceStatusEvent(voice))

    suspend fun isDeleted(voice: WarpnetVoice): Boolean = try {
        send(ProtocolIds.PUBLIC_GET_VOICE, GetVoiceEvent(voice.userId, voice.id))
        false
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        e.isFromNode(VOICE_NOT_FOUND)
    }

    suspend fun copy(voice: WarpnetVoice): AddedVoiceResponse = ask(ProtocolIds.PRIVATE_POST_VOICE_COPY, CopyVoiceEvent(voice))

    suspend fun upload(fileName: String, sound: ByteArray): AddedVoiceResponse = withContext(Dispatchers.IO) {
        ask(ProtocolIds.PRIVATE_POST_VOICE_UPLOAD, UploadVoiceEvent(fileName, sound.toByteString().base64()))
    }

    suspend fun edit(voiceId: String, speaker: String, title: String, album: String): WarpnetVoice =
        ask(ProtocolIds.PRIVATE_POST_VOICE_EDIT, EditVoiceEvent(voiceId, speaker, title, album))

    suspend fun move(voiceId: String, beforeId: String) = send(ProtocolIds.PRIVATE_POST_VOICE_MOVE, MoveVoiceEvent(voiceId, beforeId))

    suspend fun delete(voiceId: String) = send(ProtocolIds.PRIVATE_DELETE_VOICE, DeleteVoiceEvent(voiceId))

    suspend fun renameAlbum(speaker: String, album: String, title: String) =
        send(ProtocolIds.PRIVATE_POST_VOICE_ALBUM, RenameAlbumEvent(speaker, album, title))

    suspend fun deleteAlbum(speaker: String, album: String) =
        send(ProtocolIds.PRIVATE_DELETE_VOICE_ALBUM, DeleteAlbumEvent(speaker, album))

    suspend fun getSound(userId: String, audioKey: String, size: Long, part: SoundPart): ByteArray = withContext(Dispatchers.IO) {
        fetches.computeIfAbsent("$audioKey/${part.offset}") { Mutex() }.withLock {
            store.read(audioKey, part) ?: fetchSound(userId, audioKey, size, part).also { store.write(audioKey, part, it) }
        }
    }

    suspend fun prepare(voice: WarpnetVoice) = withContext(Dispatchers.IO) {
        for (part in partsOf(voice.size)) {
            while (!store.has(voice.audioKey, part)) {
                try {
                    getSound(voice.userId, voice.audioKey, voice.size, part)
                    if (!store.has(voice.audioKey, part)) return@withContext
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    delay(RETRY_MS)
                }
            }
        }
    }

    private suspend fun fetchSound(userId: String, audioKey: String, size: Long, part: SoundPart): ByteArray {
        withTimeoutOrNull(CONNECTION_WAIT_MS) { client.state.first { it is ConnectionState.Connected } }
        val answer = try {
            client.requestBytes(
                ProtocolIds.PUBLIC_GET_VOICE_AUDIO,
                moshi.adapter<GetVoiceSoundEvent>().toJson(GetVoiceSoundEvent(userId, audioKey, part.offset)),
            )
        } catch (e: Exception) {
            if (e.isFromNode(SOUND_REPLACED)) store.drop(audioKey)
            throw e
        }
        val sound = readData(answer)
        if (sound?.size != part.size) throw IOException("a part of $audioKey ($size) at ${part.offset} is damaged")
        return sound
    }

    suspend fun savedVoices(name: String): VoicesPage? = withContext(Dispatchers.IO) {
        store.readList(name)?.let { json -> runCatching { moshi.adapter<VoicesResponse>().fromJson(json) }.getOrNull() }?.toPage()
    }

    suspend fun saveVoices(name: String, page: VoicesPage) = withContext(Dispatchers.IO) {
        store.writeList(name, moshi.adapter<VoicesResponse>().toJson(VoicesResponse(page.voices, page.total, END_CURSOR)))
    }

    private suspend inline fun <reified E> send(path: String, event: E) {
        client.request(path, moshi.adapter<E>().toJson(event))
    }

    private suspend inline fun <reified E, reified R : Any> ask(path: String, event: E): R =
        moshi.adapter<R>().fromJson(client.request(path, moshi.adapter<E>().toJson(event)))
            ?: throw IOException("empty answer to $path")
}

internal fun VoicesResponse.toPage() = VoicesPage(
    voices = voices.orEmpty(),
    total = total,
    hasMore = cursor.isNotEmpty() && cursor != END_CURSOR,
    isOffline = isOffline,
    isUnsupported = isUnsupported,
)

internal fun readData(raw: ByteArray): ByteArray? {
    val reader = JsonReader.of(Buffer().write(raw))
    reader.beginObject()
    while (reader.hasNext()) {
        if (reader.nextName() == "data") return reader.nextString().decodeBase64()?.toByteArray()
        reader.skipValue()
    }
    return null
}
