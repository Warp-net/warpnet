/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.di

import android.content.Context
import android.content.SharedPreferences
import dagger.Module
import dagger.Provides
import dagger.hilt.EntryPoint
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import java.io.File
import javax.inject.Singleton
import site.warpnet.warpdroid.db.AccountManager
import site.warpnet.warpdroid.settings.PrefKeys
import site.warpnet.warpdroid.settings.VOICE_CACHE_SIZES_MB
import site.warpnet.warpdroid.voices.VoiceCopier
import site.warpnet.warpdroid.voices.VoicePlayer
import site.warpnet.warpdroid.voices.VoiceStore
import site.warpnet.warpdroid.voices.VoicesRepository
import site.warpnet.warpdroid.warpnet.WarpnetRepository

@Module
@InstallIn(SingletonComponent::class)
object VoicesModule {
    @Provides
    @Singleton
    fun providesVoiceStore(@ApplicationContext context: Context, preferences: SharedPreferences) = VoiceStore(
        findLimit = {
            val megabytes = preferences.getString(PrefKeys.VOICE_CACHE_MB, null)?.toLongOrNull() ?: VOICE_CACHE_SIZES_MB.max()
            megabytes * 1_000_000
        },
        findRoot = { File(context.filesDir, "voices") },
    )
}

@EntryPoint
@InstallIn(SingletonComponent::class)
interface VoicesEntryPoint {
    fun voicePlayer(): VoicePlayer
    fun voiceCopier(): VoiceCopier
    fun voicesRepository(): VoicesRepository
    fun warpnetRepository(): WarpnetRepository
    fun accountManager(): AccountManager
}
