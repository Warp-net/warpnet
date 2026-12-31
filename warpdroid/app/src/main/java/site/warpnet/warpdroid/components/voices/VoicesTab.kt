/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme.colorScheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.rememberNestedScrollInteropConnection
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import java.time.Instant
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.ui.WarpdroidButton
import site.warpnet.warpdroid.ui.WarpdroidButtonSize
import site.warpnet.warpdroid.ui.WarpdroidOutlinedButton
import site.warpnet.warpdroid.ui.preferences.textStyle
import site.warpnet.warpdroid.ui.warpdroidColors
import site.warpnet.warpdroid.util.getRelativeTimeSpanString
import site.warpnet.warpdroid.voices.VoiceAlbum
import site.warpnet.warpdroid.voices.VoiceSpeaker
import site.warpnet.warpdroid.voices.bySpeakers
import site.warpnet.warpdroid.voices.byUpdates
import site.warpnet.warpdroid.voices.copyState
import site.warpnet.warpdroid.voices.isSameAlbum
import site.warpnet.warpdroid.voices.isSameSpeaker

private val ROW = Modifier.padding(horizontal = 8.dp, vertical = 6.dp)

private class RowDialogs {
    var edited by mutableStateOf<WarpnetVoice?>(null)
    var album by mutableStateOf<WarpnetVoice?>(null)
    var removed by mutableStateOf<WarpnetVoice?>(null)
}

@Composable
fun VoicesTab(viewModel: VoicesViewModel, onOpenAccount: (String) -> Unit) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val player = rememberVoices().voicePlayer()
    val dialogs = remember { RowDialogs() }
    val upload = rememberVoiceUpload(viewModel::onSaved)

    WatchCopying(viewModel, viewModel.isSelf && !state.isUpdates && state.voices.any { it.isCopying })
    Dialogs(dialogs, viewModel)
    LazyColumn(
        horizontalAlignment = Alignment.CenterHorizontally,
        contentPadding = PaddingValues(bottom = 160.dp),
        modifier = Modifier
            .fillMaxSize()
            .background(warpdroidColors.windowBackground)
            .nestedScroll(rememberNestedScrollInteropConnection()),
    ) {
        item(key = "header") { Header(state, viewModel.isSelf, viewModel::show, upload) }
        if (state.isUpdates) {
            state.voices.byUpdates().forEach { voices -> updates(voices, viewModel, onOpenAccount) }
        } else {
            state.voices.bySpeakers().forEach { speaker ->
                item(key = "speaker-${speaker.voices.first().key}") {
                    SpeakerHeader(speaker) {
                        player.play(speaker.voices.first(), viewModel.groupList(speaker.voices, speaker.name, WarpnetVoice::isSameSpeaker))
                    }
                }
                speaker.albums.forEach { album -> album(album, viewModel, dialogs) }
            }
        }
        item(key = "footer") {
            LaunchedEffect(state.voices.size, state.isLoading) { if (!state.isFailed) viewModel.loadMore() }
            Footer(state, viewModel.isSelf, viewModel::refresh)
        }
    }
}

@Composable
private fun WatchCopying(viewModel: VoicesViewModel, isCopying: Boolean) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(isCopying) {
        if (isCopying) lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) { viewModel.watchCopying() }
    }
}

@Composable
private fun Dialogs(dialogs: RowDialogs, viewModel: VoicesViewModel) {
    dialogs.edited?.let { voice -> EditVoiceDialog(voice, viewModel::onSaved) { dialogs.edited = null } }
    dialogs.album?.let { voice ->
        AlbumDialog(
            album = voice.album,
            onRename = { viewModel.renameAlbum(voice, it) },
            onDelete = { viewModel.deleteAlbum(voice) },
            onDismiss = { dialogs.album = null },
        )
    }
    dialogs.removed?.let { voice ->
        AskDialog(
            text = stringResource(R.string.voice_delete_question, voice.name),
            confirm = stringResource(R.string.action_delete),
            onConfirm = { viewModel.delete(voice) },
            onDismiss = { dialogs.removed = null },
        )
    }
}

private fun LazyListScope.album(album: VoiceAlbum, viewModel: VoicesViewModel, dialogs: RowDialogs) {
    items(album.voices, key = { it.key }) { voice ->
        val player = rememberVoices().voicePlayer()
        VoiceRow(
            voice = voice,
            list = viewModel::currentList,
            modifier = ROW,
            note = {
                if (album.name.isNotEmpty()) {
                    val label = stringResource(R.string.voice_play_album, album.name)
                    VoiceText(
                        text = album.name,
                        modifier = Modifier.clickable(onClickLabel = label) {
                            player.play(
                                album.voices.first(),
                                viewModel.groupList(album.voices, "${voice.speaker}-${album.name}", WarpnetVoice::isSameAlbum),
                            )
                        },
                    )
                }
            },
            actions = {
                AddVoiceButton(voice)
                if (viewModel.isSelf) {
                    if (voice.isCopying) CopyMark(voice.copyState, voice.sourceUserId.orEmpty())
                    VoiceMenu(album, voice, viewModel, dialogs)
                }
            },
        )
    }
}

private fun LazyListScope.updates(voices: List<WarpnetVoice>, viewModel: VoicesViewModel, onOpenAccount: (String) -> Unit) {
    item(key = "update-${voices.first().key}") { UpdateHeader(voices, onOpenAccount) }
    items(voices, key = { it.key }) { voice ->
        VoiceRow(voice, viewModel::currentList, ROW, actions = { AddVoiceButton(voice) })
    }
}

@Composable
private fun GroupTitle(text: String, modifier: Modifier = Modifier) {
    Text(
        text = text,
        style = textStyle(16.sp),
        fontWeight = FontWeight.Bold,
        color = colorScheme.primary,
        modifier = modifier,
    )
}

@Composable
private fun SpeakerHeader(speaker: VoiceSpeaker, onPlay: () -> Unit) {
    val name = speaker.name.ifEmpty { stringResource(R.string.voice_no_speaker) }
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(start = 16.dp, end = 8.dp, top = 8.dp)) {
        GroupTitle(name, Modifier.weight(1f))
        VoiceButton(R.drawable.ic_play_arrow_24dp, stringResource(R.string.voice_play_all, name), onPlay)
    }
}

@Composable
private fun UpdateHeader(voices: List<WarpnetVoice>, onOpenAccount: (String) -> Unit) {
    val first = voices.first()
    val added = runCatching { Instant.parse(first.createdAt).toEpochMilli() }.getOrNull()
    val age = added?.let { getRelativeTimeSpanString(LocalContext.current, it, System.currentTimeMillis()) }.orEmpty()
    val count = pluralStringResource(R.plurals.voices_count, voices.size, voices.size)
    Column(
        Modifier
            .fillMaxWidth()
            .clickable { onOpenAccount(first.userId) }
            .padding(horizontal = 16.dp, vertical = 8.dp),
    ) {
        GroupTitle(rememberUserName(first.userId))
        VoiceText("$count, $age")
    }
}

@Composable
private fun Header(state: VoicesViewModel.State, isSelf: Boolean, onShow: (Boolean) -> Unit, onUpload: () -> Unit) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp)) {
        if (isSelf) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FilterChip(!state.isUpdates, { onShow(false) }, label = { Text(stringResource(R.string.voice_mine)) })
                FilterChip(state.isUpdates, { onShow(true) }, label = { Text(stringResource(R.string.voice_updates)) })
            }
        }
        if (!state.isUpdates) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                val total = state.page.total
                VoiceText(if (total > 0) pluralStringResource(R.plurals.voices_count, total, total) else "", Modifier.weight(1f))
                if (isSelf) WarpdroidButton(stringResource(R.string.voice_upload), onUpload, size = WarpdroidButtonSize.Small)
            }
        }
        val notice = when {
            state.voices.isEmpty() -> null
            state.isFailed -> R.string.voice_saved_shown
            state.page.isOffline -> R.string.voice_owner_offline
            else -> null
        }
        if (notice != null) VoiceText(stringResource(notice), maxLines = 4)
    }
}

@Composable
private fun VoiceMenu(album: VoiceAlbum, voice: WarpnetVoice, viewModel: VoicesViewModel, dialogs: RowDialogs) {
    var isOpen by remember { mutableStateOf(false) }
    val place = album.voices.indexOf(voice)
    val isLast = place == album.voices.lastIndex && !viewModel.state.value.page.hasMore
    val items = listOfNotNull(
        Triple(R.string.voice_edit, true) { dialogs.edited = voice },
        if (voice.album.isEmpty()) null else Triple(R.string.voice_album_edit, true) { dialogs.album = voice },
        Triple(R.string.voice_move_up, place > 0) { viewModel.move(voice, -1) },
        Triple(R.string.voice_move_down, !isLast) { viewModel.move(voice, 1) },
        Triple(R.string.voice_delete, true) { dialogs.removed = voice },
    )
    Box {
        VoiceButton(R.drawable.ic_more_vert_24dp, stringResource(R.string.voice_menu), { isOpen = true })
        DropdownMenu(expanded = isOpen, onDismissRequest = { isOpen = false }) {
            items.forEach { (text, isEnabled, onClick) ->
                DropdownMenuItem(
                    text = { Text(stringResource(text)) },
                    enabled = isEnabled,
                    onClick = {
                        isOpen = false
                        onClick()
                    },
                )
            }
        }
    }
}

@Composable
private fun Footer(state: VoicesViewModel.State, isSelf: Boolean, onRetry: () -> Unit) {
    if (state.isLoading) {
        Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        return
    }
    if (state.voices.isNotEmpty()) return
    if (state.isFailed) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.fillMaxWidth()) {
            VoiceNotice(stringResource(R.string.voice_error_load))
            WarpdroidOutlinedButton(stringResource(R.string.action_retry), onRetry)
        }
        return
    }
    val reason = when {
        state.isUpdates -> R.string.voice_empty_updates
        state.page.isUnsupported -> R.string.voice_empty_old
        state.page.isOffline -> R.string.voice_empty_offline
        isSelf -> R.string.voice_empty_own
        else -> R.string.voice_empty_foreign
    }
    VoiceNotice(stringResource(reason))
}

@Composable
fun VoiceNotice(text: String) {
    Text(
        text = text,
        style = textStyle(14.sp),
        color = warpdroidColors.tertiaryTextColor,
        textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(24.dp),
    )
}
