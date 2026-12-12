/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package site.warpnet.warpdroid.util

import android.app.Activity
import androidx.appcompat.app.AlertDialog
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.databinding.DialogMediaTraceBinding

object MediaTraceNotice {

    private var isAcknowledged = false

    fun ask(activity: Activity, onAccepted: () -> Unit) {
        if (isAcknowledged) {
            onAccepted()
            return
        }
        val binding = DialogMediaTraceBinding.inflate(activity.layoutInflater)
        val dialog = AlertDialog.Builder(activity)
            .setTitle(R.string.warpnet_media_trace_title)
            .setView(binding.root)
            .setNegativeButton(android.R.string.cancel, null)
            .setPositiveButton(R.string.warpnet_media_trace_continue) { _, _ ->
                isAcknowledged = true
                onAccepted()
            }
            .show()
        val proceed = dialog.getButton(AlertDialog.BUTTON_POSITIVE)
        proceed.isEnabled = false
        binding.understood.setOnCheckedChangeListener { _, isChecked -> proceed.isEnabled = isChecked }
    }
}
