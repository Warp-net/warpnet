/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.drawable.Icon
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Build
import android.os.Bundle
import android.os.IBinder
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.core.app.ServiceCompat
import dagger.hilt.android.AndroidEntryPoint
import javax.inject.Inject
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R

@AndroidEntryPoint
class VoicePlaybackService : Service() {

    @Inject
    lateinit var voicePlayer: VoicePlayer

    private val scope = MainScope()
    private lateinit var session: MediaSession

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(CHANNEL_ID, getString(R.string.title_voices), NotificationManager.IMPORTANCE_LOW)
            getSystemService(NotificationManager::class.java)?.createNotificationChannel(channel)
        }
        session = MediaSession(this, CHANNEL_ID).apply {
            setCallback(Buttons())
            isActive = true
        }
        scope.launch {
            voicePlayer.state.collect { state ->
                val voice = state.voice
                if (voice == null) stopSelf() else show(voice, state)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val state = voicePlayer.state.value
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK else 0
        ServiceCompat.startForeground(this, NOTIFICATION_ID, notificationOf(state.voice ?: WarpnetVoice(), state.isPlaying), type)
        if (state.voice == null) stopSelf()
        when (intent?.action) {
            ACTION_PREVIOUS -> voicePlayer.previous()
            ACTION_TOGGLE -> voicePlayer.toggle()
            ACTION_NEXT -> voicePlayer.next()
            ACTION_CLOSE -> voicePlayer.stop()
        }
        return START_NOT_STICKY
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        if (!voicePlayer.state.value.isPlaying) voicePlayer.stop()
    }

    override fun onDestroy() {
        scope.cancel()
        session.release()
        super.onDestroy()
    }

    private fun show(voice: WarpnetVoice, state: VoicePlayer.State) {
        session.setMetadata(
            MediaMetadata.Builder()
                .putString(MediaMetadata.METADATA_KEY_TITLE, voice.title)
                .putString(MediaMetadata.METADATA_KEY_ARTIST, voice.speaker)
                .putString(MediaMetadata.METADATA_KEY_ALBUM, voice.album)
                .putLong(MediaMetadata.METADATA_KEY_DURATION, voice.durationMs)
                .build(),
        )
        val mode = when {
            state.isLoading -> PlaybackState.STATE_BUFFERING
            state.isPlaying -> PlaybackState.STATE_PLAYING
            else -> PlaybackState.STATE_PAUSED
        }
        session.setPlaybackState(
            PlaybackState.Builder()
                .setActions(BUTTONS)
                .setState(mode, state.positionMs, if (mode == PlaybackState.STATE_PLAYING) 1f else 0f)
                .addCustomAction(ACTION_CLOSE, getString(R.string.voice_close_player), R.drawable.ic_close_24dp)
                .build(),
        )
        getSystemService(NotificationManager::class.java)?.notify(NOTIFICATION_ID, notificationOf(voice, state.isPlaying))
    }

    private fun notificationOf(voice: WarpnetVoice, isPlaying: Boolean): Notification {
        val builder = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Notification.Builder(this, CHANNEL_ID)
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(this)
        }
        val toggle = if (isPlaying) {
            actionOf(ACTION_TOGGLE, R.drawable.ic_pause_24dp, R.string.voice_pause)
        } else {
            actionOf(ACTION_TOGGLE, R.drawable.ic_play_arrow_24dp, R.string.voice_resume)
        }
        return builder
            .setSmallIcon(R.drawable.warpdroid_notification_icon)
            .setContentTitle(voice.title)
            .setContentText(voice.speaker)
            .setContentIntent(openApp())
            .setDeleteIntent(intentOf(ACTION_CLOSE))
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setShowWhen(false)
            .setOngoing(isPlaying)
            .addAction(actionOf(ACTION_PREVIOUS, R.drawable.ic_skip_previous_24dp, R.string.voice_previous))
            .addAction(toggle)
            .addAction(actionOf(ACTION_NEXT, R.drawable.ic_skip_next_24dp, R.string.voice_next))
            .addAction(actionOf(ACTION_CLOSE, R.drawable.ic_close_24dp, R.string.voice_close_player))
            .setStyle(Notification.MediaStyle().setMediaSession(session.sessionToken).setShowActionsInCompactView(0, 1, 2))
            .build()
    }

    private fun actionOf(action: String, @DrawableRes icon: Int, @StringRes title: Int): Notification.Action =
        Notification.Action.Builder(Icon.createWithResource(this, icon), getString(title), intentOf(action)).build()

    private fun intentOf(action: String): PendingIntent =
        PendingIntent.getService(this, 0, Intent(this, VoicePlaybackService::class.java).setAction(action), PendingIntent.FLAG_IMMUTABLE)

    private fun openApp(): PendingIntent? = packageManager.getLaunchIntentForPackage(packageName)?.let {
        PendingIntent.getActivity(this, 0, it, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    private inner class Buttons : MediaSession.Callback() {
        override fun onPlay() = voicePlayer.resume()

        override fun onPause() = voicePlayer.pause()

        override fun onSkipToNext() = voicePlayer.next()

        override fun onSkipToPrevious() = voicePlayer.previous()

        override fun onSeekTo(pos: Long) = voicePlayer.seekTo(pos)

        override fun onStop() = voicePlayer.stop()

        override fun onCustomAction(action: String, extras: Bundle?) {
            if (action == ACTION_CLOSE) voicePlayer.stop()
        }
    }

    private companion object {
        const val CHANNEL_ID = "voices"
        const val NOTIFICATION_ID = 7301
        const val ACTION_PREVIOUS = "voice.previous"
        const val ACTION_TOGGLE = "voice.toggle"
        const val ACTION_NEXT = "voice.next"
        const val ACTION_CLOSE = "voice.close"
        const val BUTTONS = PlaybackState.ACTION_PLAY or
            PlaybackState.ACTION_PAUSE or
            PlaybackState.ACTION_PLAY_PAUSE or
            PlaybackState.ACTION_SKIP_TO_NEXT or
            PlaybackState.ACTION_SKIP_TO_PREVIOUS or
            PlaybackState.ACTION_SEEK_TO or
            PlaybackState.ACTION_STOP
    }
}
