/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.transport.dto

import android.os.Parcelable
import com.squareup.moshi.Json
import com.squareup.moshi.JsonClass
import kotlinx.parcelize.Parcelize

@Parcelize
@JsonClass(generateAdapter = true)
data class WarpnetVoice(
    val id: String = "",
    @Json(name = "user_id") val userId: String = "",
    @Json(name = "audio_key") val audioKey: String = "",
    val speaker: String = "",
    val title: String = "",
    val album: String = "",
    @Json(name = "duration_ms") val durationMs: Long = 0,
    val size: Long = 0,
    @Json(name = "is_copying") val isCopying: Boolean = false,
    @Json(name = "is_waiting") val isWaiting: Boolean = false,
    @Json(name = "is_added") val isAdded: Boolean = false,
    val holders: Int = 0,
    @Json(name = "source_user_id") val sourceUserId: String? = null,
    @Json(name = "created_at") val createdAt: String? = null,
) : Parcelable {
    val key: String
        get() = "$userId/$id"

    val name: String
        get() = if (speaker.isEmpty()) title else "$speaker — $title"
}

@JsonClass(generateAdapter = true)
data class UploadVoiceEvent(
    @Json(name = "file_name") val fileName: String,
    val data: String,
)

@JsonClass(generateAdapter = true)
data class CopyVoiceEvent(
    val voice: WarpnetVoice,
)

@JsonClass(generateAdapter = true)
data class AddedVoiceResponse(
    val voice: WarpnetVoice = WarpnetVoice(),
    @Json(name = "is_duplicate") val isDuplicate: Boolean = false,
)

@JsonClass(generateAdapter = true)
data class EditVoiceEvent(
    @Json(name = "voice_id") val voiceId: String,
    val speaker: String,
    val title: String,
    val album: String,
)

@JsonClass(generateAdapter = true)
data class MoveVoiceEvent(
    @Json(name = "voice_id") val voiceId: String,
    @Json(name = "before_id") val beforeId: String,
)

@JsonClass(generateAdapter = true)
data class DeleteVoiceEvent(
    @Json(name = "voice_id") val voiceId: String,
)

@JsonClass(generateAdapter = true)
data class RenameAlbumEvent(
    val speaker: String,
    val album: String,
    val title: String,
)

@JsonClass(generateAdapter = true)
data class DeleteAlbumEvent(
    val speaker: String,
    val album: String,
)

@JsonClass(generateAdapter = true)
data class SetVoiceStatusEvent(
    val voice: WarpnetVoice? = null,
)

@JsonClass(generateAdapter = true)
data class GetVoiceStatusEvent(
    @Json(name = "user_id") val userId: String,
)

@JsonClass(generateAdapter = true)
data class VoiceStatusResponse(
    val voice: WarpnetVoice? = null,
)

@JsonClass(generateAdapter = true)
data class GetVoiceEvent(
    @Json(name = "user_id") val userId: String,
    @Json(name = "voice_id") val voiceId: String,
)

@JsonClass(generateAdapter = true)
data class GetVoicesEvent(
    @Json(name = "user_id") val userId: String,
    val limit: Int,
    val cursor: String,
)

@JsonClass(generateAdapter = true)
data class GetVoiceUpdatesEvent(
    val limit: Int,
    val cursor: String,
)

@JsonClass(generateAdapter = true)
data class VoicesResponse(
    val voices: List<WarpnetVoice>? = null,
    val total: Int = 0,
    val cursor: String = "",
    @Json(name = "is_offline") val isOffline: Boolean = false,
    @Json(name = "is_unsupported") val isUnsupported: Boolean = false,
)

@JsonClass(generateAdapter = true)
data class GetVoiceSoundEvent(
    @Json(name = "user_id") val userId: String,
    @Json(name = "audio_key") val audioKey: String,
    val offset: Long,
)

@JsonClass(generateAdapter = true)
data class SearchVoicesEvent(
    val query: String,
    @Json(name = "is_network") val isNetwork: Boolean,
)

@JsonClass(generateAdapter = true)
data class SearchVoicesResponse(
    val near: List<WarpnetVoice>? = null,
    val network: List<WarpnetVoice>? = null,
    @Json(name = "is_limited") val isLimited: Boolean = false,
)
