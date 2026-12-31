/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.MainScope
import site.warpnet.transport.WarpnetLimits.MAX_ATTACHED_VOICES
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.voices.plusNew
import site.warpnet.warpdroid.voices.voiceText

private const val MP3 = "audio/mpeg"

@Composable
private fun Cancel(onDismiss: () -> Unit) = TextButton(onClick = onDismiss) { Text(stringResource(android.R.string.cancel)) }

@Composable
fun AskDialog(text: String, confirm: String, onConfirm: () -> Unit, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        text = { Text(text) },
        confirmButton = {
            TextButton(
                onClick = {
                    onConfirm()
                    onDismiss()
                },
            ) { Text(confirm) }
        },
        dismissButton = { Cancel(onDismiss) },
    )
}

@Composable
fun AlbumDialog(album: String, onRename: (String) -> Unit, onDelete: () -> Unit, onDismiss: () -> Unit) {
    var title by rememberSaveable { mutableStateOf(album) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.voice_album_edit)) },
        text = {
            Column {
                OutlinedTextField(title, { title = it }, label = { Text(stringResource(R.string.voice_album_name)) }, singleLine = true)
                VoiceText(stringResource(R.string.voice_album_delete_note), Modifier.padding(top = 8.dp), maxLines = 4)
                TextButton(
                    onClick = {
                        onDelete()
                        onDismiss()
                    },
                ) { Text(stringResource(R.string.voice_album_delete)) }
            }
        },
        confirmButton = {
            TextButton(
                enabled = title.isNotBlank(),
                onClick = {
                    onRename(title)
                    onDismiss()
                },
            ) { Text(stringResource(R.string.action_save)) }
        },
        dismissButton = { Cancel(onDismiss) },
    )
}

@Composable
fun EditVoiceDialog(voice: WarpnetVoice, onSaved: (WarpnetVoice) -> Unit, onDismiss: () -> Unit) {
    val draft = rememberDraft(onSaved, onDismiss)
    remember(voice.key) { draft.edit(voice) }
    DraftDialog(draft)
}

@Composable
fun rememberVoiceUpload(onSaved: (WarpnetVoice) -> Unit): () -> Unit {
    var file by remember { mutableStateOf<Uri?>(null) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { file = it }
    file?.let { uri ->
        val draft = rememberDraft(onSaved) { file = null }
        LaunchedEffect(uri) { draft.upload(uri) }
        DraftDialog(draft)
    }
    return { picker.launch(MP3) }
}

@Composable
private fun rememberDraft(onSaved: (WarpnetVoice) -> Unit, onClose: () -> Unit): VoiceDraft {
    val context = LocalContext.current.applicationContext
    val repository = rememberVoices().voicesRepository()
    val saved by rememberUpdatedState(onSaved)
    val closed by rememberUpdatedState(onClose)
    return remember { VoiceDraft(context, repository, MainScope(), { saved(it) }, { closed() }) }
}

@Composable
private fun DraftDialog(draft: VoiceDraft) {
    AlertDialog(
        onDismissRequest = draft::cancel,
        title = { Text(stringResource(if (draft.isNew) R.string.voice_new else R.string.voice_edit)) },
        text = {
            Column {
                OutlinedTextField(
                    value = draft.speaker,
                    onValueChange = draft::changeSpeaker,
                    label = { Text(stringResource(R.string.voice_speaker)) },
                    singleLine = true,
                )
                if (!draft.isUploading && draft.speaker.isBlank()) VoiceText(stringResource(R.string.voice_speaker_hint), maxLines = 3)
                OutlinedTextField(
                    value = draft.title,
                    onValueChange = draft::changeTitle,
                    label = { Text(stringResource(R.string.voice_title)) },
                    singleLine = true,
                )
                OutlinedTextField(
                    value = draft.album,
                    onValueChange = draft::changeAlbum,
                    label = { Text(stringResource(R.string.voice_album_optional)) },
                    singleLine = true,
                )
                if (draft.isUploading) VoiceText(stringResource(R.string.voice_uploading), Modifier.padding(top = 8.dp))
            }
        },
        confirmButton = {
            TextButton(enabled = draft.isReady, onClick = draft::save) { Text(stringResource(R.string.action_save)) }
        },
        dismissButton = { Cancel(draft::cancel) },
    )
}

@Composable
fun AttachVoicesDialog(initial: List<WarpnetVoice>, onDone: (List<WarpnetVoice>) -> Unit, onDismiss: () -> Unit) {
    val context = LocalContext.current
    val voices = rememberVoices()
    var own by remember { mutableStateOf(emptyList<WarpnetVoice>()) }
    var isLoading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var chosen by rememberSaveable { mutableStateOf(initial) }
    val isFull = chosen.size >= MAX_ATTACHED_VOICES
    val upload = rememberVoiceUpload { voice ->
        own = listOf(voice).plusNew(own)
        if (!voice.isCopying && chosen.size < MAX_ATTACHED_VOICES) chosen = chosen.plusNew(listOf(voice))
    }

    LaunchedEffect(Unit) {
        val userId = voices.accountManager().activeAccount?.accountId.orEmpty()
        var offset = 0
        try {
            do {
                val page = voices.voicesRepository().getVoices(userId, offset)
                offset += page.voices.size
                own = own.plusNew(page.voices)
            } while (page.hasMore && page.voices.isNotEmpty())
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.voiceText(context, R.string.voice_error_load)
        }
        isLoading = false
    }

    val shown = own.filter { !it.isCopying }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.voice_attach)) },
        text = {
            Column {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    VoiceText(stringResource(R.string.voice_chosen, chosen.size, MAX_ATTACHED_VOICES), Modifier.weight(1f))
                    TextButton(enabled = !isFull, onClick = upload) { Text(stringResource(R.string.voice_upload)) }
                }
                error?.let { Text(it, Modifier.padding(vertical = 16.dp)) }
                if (isLoading && shown.isEmpty()) {
                    Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
                } else if (error == null && shown.isEmpty()) {
                    Text(stringResource(R.string.voice_empty), Modifier.padding(vertical = 16.dp))
                }
                LazyColumn(Modifier.heightIn(max = 320.dp)) {
                    items(shown, key = { it.key }) { voice ->
                        val isChosen = chosen.any { it.key == voice.key }
                        ChoiceRow(voice, isChosen, isChosen || !isFull) {
                            chosen = if (isChosen) chosen.filter { it.key != voice.key } else chosen + voice
                        }
                    }
                }
            }
        },
        confirmButton = {
            TextButton(
                onClick = {
                    onDone(chosen)
                    onDismiss()
                },
            ) { Text(stringResource(R.string.voice_attach_done)) }
        },
        dismissButton = { Cancel(onDismiss) },
    )
}

@Composable
private fun ChoiceRow(voice: WarpnetVoice, isChosen: Boolean, isEnabled: Boolean, onToggle: () -> Unit) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .toggleable(value = isChosen, enabled = isEnabled, role = Role.Checkbox, onValueChange = { onToggle() })
            .padding(vertical = 10.dp),
    ) {
        Checkbox(checked = isChosen, onCheckedChange = null, enabled = isEnabled)
        VoiceText(voice.name, Modifier.weight(1f).padding(horizontal = 12.dp), isTitle = true)
        VoiceText(formatDuration(voice.durationMs))
    }
}
