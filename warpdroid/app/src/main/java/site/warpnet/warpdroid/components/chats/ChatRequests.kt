/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.chats

import android.content.SharedPreferences
import androidx.core.content.edit
import javax.inject.Inject
import javax.inject.Singleton
import site.warpnet.transport.dto.Trust
import site.warpnet.warpdroid.warpnet.WarpnetRepository

/**
 * Chats with people outside the owner's circle that the owner neither
 * started nor answered wait as message requests, like the desktop's
 * chat-requests mixin. Accepted chats are remembered on this device.
 */
@Singleton
class ChatRequests @Inject constructor(
    private val repo: WarpnetRepository,
    private val preferences: SharedPreferences,
) {
    fun accept(userId: String) {
        if (userId.isNotEmpty()) preferences.edit { putBoolean(ACCEPTED_PREFIX + userId, true) }
    }

    /** Which of [userIds] are unfamiliar; an unanswered trust lookup counts as familiar. */
    suspend fun unfamiliar(userIds: Collection<String>): Set<String> =
        unfamiliar(userIds, { preferences.getBoolean(ACCEPTED_PREFIX + it, false) }, repo::getTrust)

    companion object {
        private const val ACCEPTED_PREFIX = "chat_accepted::"
        private const val TRUST_BATCH = 100

        internal suspend fun unfamiliar(
            userIds: Collection<String>,
            isAccepted: (String) -> Boolean,
            getTrust: suspend (List<String>) -> Map<String, Trust>,
        ): Set<String> {
            val asked = userIds.filter { it.isNotEmpty() && !isAccepted(it) }.distinct()
            val trust = asked.chunked(TRUST_BATCH).flatMap { batch ->
                runCatching { getTrust(batch) }.getOrNull().orEmpty().entries
            }.associate { it.key to it.value }
            return asked.filterTo(HashSet()) { trust[it]?.isTrusted == false }
        }
    }
}
