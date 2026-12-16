/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package site.warpnet.warpdroid.util

import android.app.Activity
import android.app.Application
import android.content.SharedPreferences
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.WindowManager
import androidx.core.content.edit
import java.util.Collections
import java.util.WeakHashMap
import site.warpnet.warpdroid.settings.PrefKeys

class ScreenCaptureGuard(
    private val preferences: SharedPreferences,
) : Application.ActivityLifecycleCallbacks {

    private val mainHandler = Handler(Looper.getMainLooper())
    private val activities: MutableSet<Activity> = Collections.newSetFromMap(WeakHashMap())

    @Volatile
    private var isForbidden = preferences.getBoolean(PrefKeys.SCREEN_CAPTURE_FORBIDDEN, false)

    fun setForbidden(value: Boolean) {
        if (value == isForbidden) return
        isForbidden = value
        preferences.edit { putBoolean(PrefKeys.SCREEN_CAPTURE_FORBIDDEN, value) }
        mainHandler.post { activities.forEach(::applyTo) }
    }

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {
        activities.add(activity)
        applyTo(activity)
    }

    override fun onActivityDestroyed(activity: Activity) {
        activities.remove(activity)
    }

    override fun onActivityStarted(activity: Activity) = Unit

    override fun onActivityResumed(activity: Activity) = Unit

    override fun onActivityPaused(activity: Activity) = Unit

    override fun onActivityStopped(activity: Activity) = Unit

    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit

    private fun applyTo(activity: Activity) {
        if (isForbidden) {
            activity.window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        } else {
            activity.window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
        }
    }
}
