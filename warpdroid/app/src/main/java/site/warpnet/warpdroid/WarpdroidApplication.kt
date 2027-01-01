/* Copyright 2020 Warpdroid Contributors
 *
 * This file is a part of Warpdroid.
 *
 * This program is free software; you can redistribute it and/or modify it under the terms of the
 * GNU General Public License as published by the Free Software Foundation; either version 3 of the
 * License, or (at your option) any later version.
 *
 * Warpdroid is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even
 * the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General
 * Public License for more details.
 *
 * You should have received a copy of the GNU General Public License along with Warpdroid; if not,
 * see <http://www.gnu.org/licenses>. */

package site.warpnet.warpdroid

import android.app.Application
import android.app.NotificationManager
import android.content.Intent
import android.content.SharedPreferences
import android.os.Build
import android.os.StrictMode
import androidx.core.content.edit
import androidx.hilt.work.HiltWorkerFactory
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import androidx.work.Configuration
import androidx.work.WorkManager
import site.warpnet.warpdroid.components.pairing.PairedNodeStore
import site.warpnet.warpdroid.components.pairing.PairingActivity
import site.warpnet.warpdroid.components.systemnotifications.NotificationHelper
import site.warpnet.warpdroid.service.WarpnetNotificationService
import site.warpnet.warpdroid.settings.AppTheme
import site.warpnet.warpdroid.settings.NEW_INSTALL_SCHEMA_VERSION
import site.warpnet.warpdroid.settings.PrefKeys
import site.warpnet.warpdroid.settings.PrefKeys.APP_THEME
import site.warpnet.warpdroid.settings.SCHEMA_VERSION
import site.warpnet.warpdroid.util.LocaleManager
import site.warpnet.warpdroid.util.ScreenCaptureGuard
import site.warpnet.warpdroid.warpnet.WarpnetRepository
import site.warpnet.warpdroid.util.setAppNightMode
import dagger.hilt.android.HiltAndroidApp
import de.c1710.filemojicompat_defaults.DefaultEmojiPackList
import de.c1710.filemojicompat_ui.helpers.EmojiPackHelper
import de.c1710.filemojicompat_ui.helpers.EmojiPreference
import java.security.Security
import javax.inject.Inject
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.conscrypt.Conscrypt
import site.warpnet.transport.ConnectionState
import site.warpnet.transport.WarpnetClient
import site.warpnet.warpdroid.components.logviewer.LogBuffer
import site.warpnet.warpdroid.components.logviewer.LogBufferTree
import site.warpnet.warpdroid.voices.VoicePlayer
import site.warpnet.warpdroid.worker.PairRefreshWorker
import timber.log.Timber

@HiltAndroidApp
class WarpdroidApplication :
    Application(),
    Configuration.Provider {

    @Inject
    lateinit var workerFactory: HiltWorkerFactory

    @Inject
    lateinit var localeManager: LocaleManager

    @Inject
    lateinit var preferences: SharedPreferences

    @Inject
    lateinit var notificationManager: NotificationManager

    @Inject
    lateinit var warpnetClient: WarpnetClient

    @Inject
    lateinit var connectionMonitor: site.warpnet.transport.ConnectionMonitor

    @Inject
    lateinit var notificationHelper: NotificationHelper

    @Inject
    lateinit var pairedNodeStore: PairedNodeStore

    @Inject
    lateinit var logBuffer: LogBuffer

    @Inject
    lateinit var warpnetRepository: WarpnetRepository

    @Inject
    lateinit var voicePlayer: VoicePlayer

    private val transportScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onCreate() {
        // Surface main-thread disk/network IO in debug builds so we can
        // see what's blocking onCreate / Activity lifecycle (bindApplication
        // currently runs ~2s on cold start). Release builds run with
        // StrictMode off — penalties are intentionally log-only so a
        // missed read doesn't crash a user.
        if (BuildConfig.DEBUG) {
            val threadPolicy = StrictMode.ThreadPolicy.Builder()
                .detectDiskReads()
                .detectDiskWrites()
                .detectNetwork()
                .penaltyLog()
            // detectUnbufferedIo requires API 26 (O); minSdk is 24 so
            // guarding it avoids NoSuchMethodError on Android 7.x.
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                threadPolicy.detectUnbufferedIo()
            }
            StrictMode.setThreadPolicy(threadPolicy.build())
            StrictMode.setVmPolicy(
                StrictMode.VmPolicy.Builder()
                    .detectLeakedClosableObjects()
                    .detectLeakedRegistrationObjects()
                    .detectActivityLeaks()
                    .penaltyLog()
                    .build()
            )
        }
        super.onCreate()

        // Mirror Kotlin-side Timber logs into the in-memory buffer behind
        // Preferences → Developer tools → Logs; the Go node feeds the same
        // buffer through the gomobile LogSink (see di/WarpnetModule).
        Timber.plant(LogBufferTree(logBuffer))
        if (BuildConfig.DEBUG) {
            Timber.plant(Timber.DebugTree())
        }

        Security.insertProviderAt(Conscrypt.newProvider(), 1)

        val workManager = WorkManager.getInstance(this)

        // Migrate shared preference keys and defaults from version to version.
        val oldVersion = preferences.getInt(
            PrefKeys.SCHEMA_VERSION,
            NEW_INSTALL_SCHEMA_VERSION
        )
        if (oldVersion != SCHEMA_VERSION) {
            if (oldVersion < 2025021701) {
                // A new periodic work request is enqueued by unique name (and not tag anymore): stop the old one
                workManager.cancelAllWorkByTag("pullNotifications")
            }
            if (oldVersion < 2025032401 && Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                // delete old now unused notification channels. CHANNEL_BOOST*
                // and CHANNEL_FAVOURITE* are the on-device names from installs
                // that predate the Mastodon -> Warpnet vocabulary rename;
                // CHANNEL_RETWEET / CHANNEL_LIKE are the renamed forms that
                // this same migration block deletes for installs that
                // registered channels under the new names before the category
                // was retired.
                for (channel in notificationManager.notificationChannels) {
                    if (channel.id.startsWith("CHANNEL_SIGN_UP") ||
                        channel.id.startsWith("CHANNEL_REPORT") ||
                        channel.id.startsWith("CHANNEL_RETWEET") ||
                        channel.id.startsWith("CHANNEL_BOOST") ||
                        channel.id.startsWith("CHANNEL_LIKE") ||
                        channel.id.startsWith("CHANNEL_FAVOURITE")
                    ) {
                        notificationManager.deleteNotificationChannel(channel.id)
                    }
                }
            }

            upgradeSharedPreferences(oldVersion, SCHEMA_VERSION)
        }

        // In this case, we want to have the emoji preferences merged with the other ones
        // Copied from PreferenceManager.getDefaultSharedPreferenceName
        EmojiPreference.sharedPreferenceName = packageName + "_preferences"
        EmojiPackHelper.init(this, DefaultEmojiPackList.get(this), allowPackImports = false)

        // init night mode
        val theme = preferences.getString(APP_THEME, AppTheme.DEFAULT.value)
        setAppNightMode(theme)

        localeManager.setLocale()

        // Warpdroid: no local cache to prune — PruneCacheWorker removed with Room.

        // Refresh the fat node's public addresses periodically so the
        // peerstore stays current when the desktop moves networks. The
        // worker is a no-op until a pairing exists.
        PairRefreshWorker.schedule(this)

        val screenCaptureGuard = ScreenCaptureGuard(preferences)
        registerActivityLifecycleCallbacks(screenCaptureGuard)
        transportScope.launch {
            warpnetClient.paired.collect {
                runCatching { warpnetRepository.getSponsoredOrders() }
                    .onSuccess { orders -> screenCaptureGuard.setForbidden(orders.any { it.txId.isNotEmpty() || it.confirmed }) }
                    .onFailure { Timber.tag(TAG).w(it, "sponsored orders check failed") }
            }
        }

        transportScope.launch {
            warpnetClient.unpaired.collect {
                if (warpnetClient.state.value == ConnectionState.Uninitialised) return@collect
                Timber.tag(TAG).w("desktop node no longer knows this device; resetting pairing")
                withContext(Dispatchers.Main) { voicePlayer.reset() }
                pairedNodeStore.clear()
                warpnetClient.shutdown()
                startActivity(
                    Intent(this@WarpdroidApplication, PairingActivity::class.java)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK),
                )
            }
        }

        // Drive the libp2p host through background/foreground transitions so
        // open streams don't hold the radio awake when the user leaves the
        // app, and reconnect to known peers when they come back. The binding
        // is a no-op until :initialise has run.
        ProcessLifecycleOwner.get().lifecycle.addObserver(
            object : DefaultLifecycleObserver {
                override fun onStart(owner: LifecycleOwner) {
                    Timber.tag(TAG).i("app foregrounded — resuming libp2p host")
                    transportScope.launch {
                        warpnetClient.resume()
                        notificationHelper.fetchNotificationsNow()
                        // Polling has to come back after the host is
                        // re-dialled or the very first poll observes
                        // the still-Disconnected binding and triggers a
                        // pointless reconnect race against resume().
                        connectionMonitor.start()
                    }
                    notificationHelper.startOpportunisticRefresh()
                }

                override fun onStop(owner: LifecycleOwner) {
                    // Keep the host connected in the background while the push
                    // service runs; otherwise pause to let the radio sleep.
                    if (WarpnetNotificationService.isRunning) {
                        Timber.tag(TAG).i("app backgrounded — push service active, keeping libp2p host alive")
                        return
                    }
                    notificationHelper.stopOpportunisticRefresh()
                    if (voicePlayer.state.value.isPlaying) return
                    Timber.tag(TAG).i("app backgrounded — pausing libp2p host")
                    transportScope.launch { pauseHost() }
                }
            },
        )

        transportScope.launch {
            voicePlayer.state.map { it.isPlaying }.distinctUntilChanged().drop(1).collect { isPlaying ->
                val isShown = ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
                if (isShown || WarpnetNotificationService.isRunning) return@collect
                if (isPlaying) resumeHost() else pauseHost()
            }
        }
    }

    private suspend fun resumeHost() {
        warpnetClient.resume()
        connectionMonitor.start()
    }

    private suspend fun pauseHost() {
        connectionMonitor.stop()
        warpnetClient.pause()
    }

    override val workManagerConfiguration: Configuration
        get() = Configuration.Builder()
            .setWorkerFactory(workerFactory)
            .build()

    private fun upgradeSharedPreferences(oldVersion: Int, newVersion: Int) {
        Timber.tag(TAG).d("Upgrading shared preferences: $oldVersion -> $newVersion")
        preferences.edit {
            if (oldVersion < 2023022701) {
                // These preferences are (now) handled in AccountPreferenceHandler. Remove them from shared for clarity.

                remove(PrefKeys.ALWAYS_OPEN_SPOILER)
                remove(PrefKeys.ALWAYS_SHOW_SENSITIVE_MEDIA)
                remove(PrefKeys.MEDIA_PREVIEW_ENABLED)
            }

            if (oldVersion != NEW_INSTALL_SCHEMA_VERSION && oldVersion < 2023082301) {
                // Default value for appTheme is now THEME_SYSTEM. If the user is upgrading and
                // didn't have an explicit preference set use the previous default, so the
                // theme does not unexpectedly change.
                if (!preferences.contains(APP_THEME)) {
                    putString(APP_THEME, AppTheme.NIGHT.value)
                }
            }

            if (oldVersion < 2023112001) {
                remove(PrefKeys.TAB_FILTER_HOME_REPLIES)
                remove(PrefKeys.TAB_FILTER_HOME_RETWEETS)
                remove(PrefKeys.TAB_SHOW_HOME_SELF_RETWEETS)
            }

            if (oldVersion < 2024060201) {
                remove(PrefKeys.Deprecated.FAB_HIDE)
            }

            putInt(PrefKeys.SCHEMA_VERSION, newVersion)
        }
    }

    companion object {
        private const val TAG = "WarpdroidApplication"
    }
}
