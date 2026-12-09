/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.chats

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import javax.inject.Inject
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import site.warpnet.transport.dto.WarpnetChat
import site.warpnet.warpdroid.db.AccountManager
import site.warpnet.warpdroid.entity.TimelineUser
import site.warpnet.warpdroid.warpnet.WarpnetRepository

@HiltViewModel
class ChatsViewModel @Inject constructor(
    private val repo: WarpnetRepository,
    private val accountManager: AccountManager,
    private val chatRequests: ChatRequests,
) : ViewModel() {

    suspend fun isOnline(userId: String): Boolean? = repo.isUserOnline(userId)

    data class ChatRow(
        val chat: WarpnetChat,
        // The counterpart's user id from the owner's perspective. GetUserChats
        // returns chats started by either side, so otherUserId is only the
        // counterpart when we created the chat; when they did, the chat is
        // stored as {ownerId: them, otherUserId: me} and we must use ownerId.
        val otherUserId: String,
        val other: TimelineUser?,
        // A message request: from outside the circle, neither started nor answered by the owner.
        val isRequest: Boolean = false,
    )

    data class State(
        val chats: List<ChatRow> = emptyList(),
        val loading: Boolean = true,
        val error: Throwable? = null,
        val showRequests: Boolean = false,
    ) {
        val requestCount: Int get() = chats.count { it.isRequest }
        val visibleChats: List<ChatRow> get() = chats.filter { it.isRequest == showRequests }
    }

    // New-chat composer: a user search that, on pick, creates the 1:1 chat
    // and reports the resulting chat id back so the screen can open it.
    data class NewChatState(
        val visible: Boolean = false,
        val query: String = "",
        val results: List<TimelineUser> = emptyList(),
        val searching: Boolean = false,
    )

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    private val _newChat = MutableStateFlow(NewChatState())
    val newChat: StateFlow<NewChatState> = _newChat.asStateFlow()

    private var loadJob: Job? = null
    private var searchJob: Job? = null

    init {
        reload()
    }

    fun showNewChat() = _newChat.update { NewChatState(visible = true) }

    fun toggleRequests() = _state.update { it.copy(showRequests = !it.showRequests) }

    fun hideNewChat() {
        searchJob?.cancel()
        _newChat.update { NewChatState(visible = false) }
    }

    fun onNewChatQuery(query: String) {
        searchJob?.cancel()
        // Drop the previous query's results right away so a stale user can't be
        // picked while the new search is debouncing or in flight.
        _newChat.update { it.copy(query = query, results = emptyList(), searching = query.isNotBlank()) }
        if (query.isBlank()) return
        searchJob = viewModelScope.launch {
            delay(300) // debounce keystrokes before hitting the fat node
            val users = try {
                // Bridged accounts (Mastodon) have no direct messages, so they
                // are not offered as chat partners.
                repo.searchAccounts(query).first.distinctBy { it.id }.filterNot { it.isBridged }
            } catch (e: CancellationException) {
                throw e // a superseded search must stay cancelled, not fall through
            } catch (e: Throwable) {
                emptyList()
            }
            // Apply only if this is still the active query, so an out-of-order
            // response can't overwrite results for a newer one.
            _newChat.update { if (it.query == query) it.copy(results = users, searching = false) else it }
        }
    }

    fun startChat(other: TimelineUser, onOpen: (chatId: String, otherUserId: String, name: String) -> Unit) {
        if (other.isBridged) return
        val userId = accountManager.activeAccount?.accountId ?: return
        chatRequests.accept(other.id)
        viewModelScope.launch {
            val chat = runCatching { repo.createChat(ownerId = userId, otherUserId = other.id) }.getOrNull()
            if (chat != null && chat.id.isNotEmpty()) {
                _newChat.update { NewChatState(visible = false) }
                onOpen(chat.id, other.id, other.name)
                reload()
            }
        }
    }

    fun reload() {
        loadJob?.cancel()
        loadJob = viewModelScope.launch {
            val userId = accountManager.activeAccount?.accountId
            if (userId.isNullOrEmpty()) {
                _state.update { it.copy(loading = false) }
                return@launch
            }
            _state.update { it.copy(loading = true, error = null) }
            try {
                val (chats, _) = repo.getChats(userId)
                val rows = chats.distinctBy { it.id }.map { chat ->
                    val otherUserId = if (chat.ownerId == userId) chat.otherUserId else chat.ownerId
                    val other = try {
                        repo.getTimelineUser(otherUserId)
                    } catch (e: CancellationException) {
                        throw e // let a superseded reload cancel promptly
                    } catch (e: Throwable) {
                        null
                    }
                    ChatRow(chat = chat, otherUserId = otherUserId, other = other)
                }.filterNot { it.other?.isBridged == true }
                // A chat the owner created is one they started.
                val unfamiliar = chatRequests.unfamiliar(rows.filter { it.chat.ownerId != userId }.map { it.otherUserId })
                val marked = rows.map { it.copy(isRequest = it.otherUserId in unfamiliar) }
                _state.update { s ->
                    s.copy(chats = marked, loading = false, showRequests = s.showRequests && marked.any { it.isRequest })
                }
            } catch (e: Throwable) {
                _state.update { it.copy(loading = false, error = e) }
            }
        }
    }

    fun deleteChat(chatId: String) {
        viewModelScope.launch {
            val userId = accountManager.activeAccount?.accountId ?: return@launch
            runCatching { repo.deleteChat(userId, chatId) }
                .onSuccess {
                    _state.update { s -> s.copy(chats = s.chats.filter { it.chat.id != chatId }) }
                }
        }
    }
}
