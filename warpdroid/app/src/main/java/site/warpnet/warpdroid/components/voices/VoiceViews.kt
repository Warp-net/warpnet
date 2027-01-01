/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import androidx.annotation.DrawableRes
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme.colorScheme
import androidx.compose.material3.Slider
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import androidx.media3.common.Player
import dagger.hilt.android.EntryPointAccessors
import java.util.Locale
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.di.VoicesEntryPoint
import site.warpnet.warpdroid.ui.preferences.textStyle
import site.warpnet.warpdroid.ui.warpdroidColors
import site.warpnet.warpdroid.voices.CopyState
import site.warpnet.warpdroid.voices.VoiceList
import site.warpnet.warpdroid.voices.VoicePlayer
import site.warpnet.warpdroid.voices.copyState
import timber.log.Timber

private const val POSITION_TICK_MS = 500L
private const val STATUS_REFRESH_MS = 30_000L

@Composable
fun rememberVoices(): VoicesEntryPoint {
    val context = LocalContext.current.applicationContext
    return remember(context) { EntryPointAccessors.fromApplication(context, VoicesEntryPoint::class.java) }
}

@Composable
fun rememberUserName(userId: String): String {
    val warpnet = rememberVoices().warpnetRepository()
    val unknown = stringResource(R.string.voice_owner_unknown)
    val name by produceState("…", userId) {
        value = try {
            warpnet.getTimelineUser(userId).name
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            unknown
        }
    }
    return name
}

fun formatDuration(milliseconds: Long): String {
    val seconds = milliseconds.coerceAtLeast(0) / 1000
    val minutes = seconds / 60
    return if (minutes < 60) {
        String.format(Locale.ROOT, "%d:%02d", minutes, seconds % 60)
    } else {
        String.format(Locale.ROOT, "%d:%02d:%02d", minutes / 60, minutes % 60, seconds % 60)
    }
}

@Composable
fun VoiceButton(
    @DrawableRes icon: Int,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    isEnabled: Boolean = true,
    tint: Color = warpdroidColors.tertiaryTextColor,
) {
    IconButton(onClick = onClick, enabled = isEnabled, modifier = modifier.size(40.dp)) {
        Icon(painterResource(icon), label, tint = if (isEnabled) tint else tint.copy(alpha = 0.4f))
    }
}

@Composable
private fun PlayButton(voice: WarpnetVoice, state: VoicePlayer.State, onClick: () -> Unit) {
    val isCurrent = state.voice?.key == voice.key
    if (isCurrent && state.isLoading) {
        val label = stringResource(R.string.voice_pause)
        IconButton(onClick = onClick, modifier = Modifier.size(40.dp).semantics { contentDescription = label }) {
            CircularProgressIndicator(strokeWidth = 2.dp, modifier = Modifier.size(20.dp))
        }
        return
    }
    val isPlaying = isCurrent && state.isPlaying
    VoiceButton(
        icon = if (isPlaying) R.drawable.ic_pause_24dp else R.drawable.ic_play_arrow_24dp,
        label = if (isPlaying) stringResource(R.string.voice_pause) else stringResource(R.string.voice_play, voice.name),
        onClick = onClick,
        tint = colorScheme.primary,
    )
}

@Composable
fun VoiceText(text: String, modifier: Modifier = Modifier, isTitle: Boolean = false, maxLines: Int = 1) {
    Text(
        text = text,
        style = textStyle(if (isTitle) 15.sp else 13.sp),
        fontWeight = if (isTitle) FontWeight.Medium else null,
        color = if (isTitle) warpdroidColors.primaryTextColor else warpdroidColors.tertiaryTextColor,
        maxLines = maxLines,
        overflow = TextOverflow.Ellipsis,
        modifier = modifier,
    )
}

@Composable
fun VoiceRow(
    voice: WarpnetVoice,
    list: () -> VoiceList,
    modifier: Modifier = Modifier,
    isSeekable: Boolean = false,
    note: @Composable () -> Unit = { if (voice.speaker.isNotEmpty()) VoiceText(voice.speaker) },
    actions: @Composable RowScope.() -> Unit = {},
) {
    val player = rememberVoices().voicePlayer()
    val state by player.state.collectAsStateWithLifecycle()
    Column(modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
            PlayButton(voice, state) { player.play(voice, list()) }
            Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
                VoiceText(voice.title, isTitle = true, maxLines = 2)
                note()
                if (voice.holders > 1) VoiceText(pluralStringResource(R.plurals.voice_holders, voice.holders, voice.holders))
            }
            actions()
            VoiceText(formatDuration(voice.durationMs))
        }
        if (isSeekable && state.voice?.key == voice.key) VoiceProgress(player, state, Modifier.padding(horizontal = 8.dp))
    }
}

@Composable
private fun VoiceProgress(player: VoicePlayer, state: VoicePlayer.State, modifier: Modifier = Modifier) {
    val voice = state.voice ?: return
    val duration = voice.durationMs.coerceAtLeast(1)
    var position by remember(voice.key) { mutableLongStateOf(player.position) }
    var dragged by remember(voice.key) { mutableStateOf<Float?>(null) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(voice.key, state.isPlaying, state.isLoading, state.positionMs) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            do {
                position = player.position
                delay(POSITION_TICK_MS)
            } while (state.isPlaying)
        }
    }
    val share = dragged ?: (position.toFloat() / duration).coerceIn(0f, 1f)
    val label = stringResource(R.string.voice_position)
    Row(verticalAlignment = Alignment.CenterVertically, modifier = modifier.fillMaxWidth()) {
        Slider(
            value = share,
            onValueChange = { dragged = it },
            onValueChangeFinished = {
                dragged?.let {
                    position = (it * duration).toLong()
                    player.seekTo(position)
                }
                dragged = null
            },
            modifier = Modifier.weight(1f).height(32.dp).semantics { contentDescription = label },
        )
        VoiceText("${formatDuration((share * duration).toLong())} / ${formatDuration(duration)}", Modifier.padding(start = 8.dp))
    }
}

@Composable
fun AddVoiceButton(voice: WarpnetVoice) {
    val voices = rememberVoices()
    if (voice.userId == voices.accountManager().activeAccount?.accountId) return
    val copier = voices.voiceCopier()
    LaunchedEffect(voice.audioKey) { copier.resume(voice) }
    val states by copier.states.collectAsStateWithLifecycle()
    val state = states[voice.audioKey] ?: when {
        voice.isAdded -> CopyState.ADDED
        voice.isCopying -> voice.copyState
        else -> CopyState.NONE
    }
    CopyMark(state, voice.userId) { copier.add(voice) }
}

@Composable
fun CopyMark(state: CopyState, ownerId: String, onAdd: () -> Unit = {}) {
    when (state) {
        CopyState.NONE -> VoiceButton(R.drawable.ic_add_24dp, stringResource(R.string.voice_add), onAdd)
        CopyState.ADDED -> VoiceButton(R.drawable.ic_check_24dp, stringResource(R.string.voice_is_added), {}, isEnabled = false)
        CopyState.WAITING -> VoiceText(
            text = stringResource(R.string.voice_waiting, rememberUserName(ownerId)),
            modifier = Modifier.widthIn(max = 120.dp).padding(horizontal = 4.dp),
            maxLines = 2,
        )
        CopyState.COPYING -> {
            val label = stringResource(R.string.voice_copying)
            Box(Modifier.size(40.dp).semantics { contentDescription = label }, contentAlignment = Alignment.Center) {
                CircularProgressIndicator(strokeWidth = 2.dp, modifier = Modifier.size(18.dp))
            }
        }
    }
}

@Composable
fun VoicePanel() {
    val player = rememberVoices().voicePlayer()
    val state by player.state.collectAsStateWithLifecycle()
    val voice = state.voice ?: return
    val active = colorScheme.primary
    val inactive = warpdroidColors.tertiaryTextColor
    var isOpen by rememberSaveable { mutableStateOf(false) }
    Surface(color = colorScheme.surface, shadowElevation = 8.dp, modifier = Modifier.fillMaxWidth()) {
        Column(Modifier.navigationBarsPadding().padding(horizontal = 8.dp, vertical = 4.dp)) {
            val label = stringResource(if (isOpen) R.string.voice_player_less else R.string.voice_player_more)
            Row(verticalAlignment = Alignment.CenterVertically) {
                PlayButton(voice, state, player::toggle)
                Column(Modifier.weight(1f).clickable(onClickLabel = label) { isOpen = !isOpen }.padding(8.dp)) {
                    VoiceText(voice.title, isTitle = true)
                    if (voice.speaker.isNotEmpty()) VoiceText(voice.speaker)
                }
                AddVoiceButton(voice)
                VoiceButton(R.drawable.ic_close_24dp, stringResource(R.string.voice_close_player), player::stop)
            }
            if (!isOpen) return@Column
            VoiceProgress(player, state, Modifier.padding(horizontal = 8.dp))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                VoiceButton(
                    icon = R.drawable.ic_shuffle_24dp,
                    label = stringResource(R.string.voice_shuffle),
                    onClick = player::toggleShuffle,
                    tint = if (state.isShuffled) active else inactive,
                )
                VoiceButton(R.drawable.ic_skip_previous_24dp, stringResource(R.string.voice_previous), player::previous)
                VoiceButton(R.drawable.ic_skip_next_24dp, stringResource(R.string.voice_next), player::next)
                VoiceButton(
                    icon = if (state.repeatMode == Player.REPEAT_MODE_ONE) R.drawable.ic_repeat_one_24dp else R.drawable.ic_repeat_24dp,
                    label = stringResource(
                        when (state.repeatMode) {
                            Player.REPEAT_MODE_ALL -> R.string.voice_repeat_all
                            Player.REPEAT_MODE_ONE -> R.string.voice_repeat_one
                            else -> R.string.voice_repeat_off
                        },
                    ),
                    onClick = player::toggleRepeat,
                    tint = if (state.repeatMode == Player.REPEAT_MODE_OFF) inactive else active,
                )
                VoiceButton(
                    icon = R.drawable.ic_broadcast_24dp,
                    label = stringResource(if (state.isShared) R.string.voice_shared else R.string.voice_share),
                    onClick = player::toggleShared,
                    tint = if (state.isShared) active else inactive,
                )
            }
        }
    }
}

@Composable
fun AttachedVoices(voices: List<WarpnetVoice>, listId: String, modifier: Modifier = Modifier) {
    if (voices.isEmpty()) return
    val repository = rememberVoices().voicesRepository()
    var deleted by rememberSaveable(listId) { mutableStateOf(emptyList<String>()) }
    var isChecked by rememberSaveable(listId) { mutableStateOf(false) }
    LaunchedEffect(listId, voices) {
        if (isChecked) return@LaunchedEffect
        deleted = voices.filter { repository.isDeleted(it) }.map { it.key }
        isChecked = true
    }
    Column(modifier.fillMaxWidth()) {
        voices.forEach { voice ->
            if (voice.key in deleted) {
                VoiceText(stringResource(R.string.voice_deleted), Modifier.padding(vertical = 8.dp))
            } else {
                VoiceRow(
                    voice = voice,
                    list = { VoiceList(listId, voices.filter { it.key !in deleted }) },
                    isSeekable = true,
                    actions = { AddVoiceButton(voice) },
                )
            }
        }
    }
}

@Composable
fun ChosenVoices(voices: List<WarpnetVoice>, onRemove: (WarpnetVoice) -> Unit, modifier: Modifier = Modifier) {
    Column(modifier.fillMaxWidth()) {
        voices.forEach { voice ->
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(start = 16.dp)) {
                Icon(painterResource(R.drawable.ic_voice_wave_24dp), null, tint = warpdroidColors.tertiaryTextColor)
                VoiceText(voice.name, Modifier.weight(1f).padding(horizontal = 12.dp), isTitle = true)
                VoiceButton(R.drawable.ic_close_24dp, stringResource(R.string.voice_remove_named, voice.name), { onRemove(voice) })
            }
        }
    }
}

@Composable
fun VoiceStatusLine(userId: String) {
    val repository = rememberVoices().voicesRepository()
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var voice by remember(userId) { mutableStateOf<WarpnetVoice?>(null) }
    LaunchedEffect(userId) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (true) {
                try {
                    voice = repository.getStatus(userId)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    Timber.tag("VoiceStatusLine").w(e, "failed to read the voice status")
                }
                delay(STATUS_REFRESH_MS)
            }
        }
    }
    voice?.let {
        Column(Modifier.fillMaxWidth()) {
            VoiceText(stringResource(R.string.voice_listening_now))
            VoiceRow(it, { VoiceList("status-$userId", listOf(it)) }, actions = { AddVoiceButton(it) })
        }
    }
}
