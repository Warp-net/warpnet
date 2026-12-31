/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.voices

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.ComposeView
import androidx.compose.ui.platform.ViewCompositionStrategy
import androidx.compose.ui.platform.rememberNestedScrollInteropConnection
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.fragment.app.Fragment
import androidx.fragment.app.activityViewModels
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import dagger.hilt.android.AndroidEntryPoint
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.ui.WarpdroidTheme
import site.warpnet.warpdroid.ui.preferences.textStyle
import site.warpnet.warpdroid.ui.warpdroidColors

@AndroidEntryPoint
class SearchVoicesFragment : Fragment() {

    private val viewModel: VoiceSearchViewModel by activityViewModels()

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View =
        ComposeView(inflater.context).apply {
            setViewCompositionStrategy(ViewCompositionStrategy.DisposeOnViewTreeLifecycleDestroyed)
            setContent {
                WarpdroidTheme { FoundVoices(viewModel) }
            }
        }
}

@Composable
private fun FoundVoices(viewModel: VoiceSearchViewModel) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val groups = listOf(R.string.voice_search_near to state.near, R.string.voice_search_network to state.network)
    LazyColumn(
        contentPadding = PaddingValues(bottom = 160.dp),
        modifier = Modifier
            .fillMaxSize()
            .background(warpdroidColors.windowBackground)
            .nestedScroll(rememberNestedScrollInteropConnection()),
    ) {
        for ((title, voices) in groups) {
            if (voices.isEmpty()) continue
            item(key = title) {
                Text(
                    text = stringResource(title),
                    style = textStyle(14.sp),
                    fontWeight = FontWeight.Bold,
                    color = warpdroidColors.tertiaryTextColor,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                )
            }
            items(voices, key = { "$title-${it.key}" }) { voice ->
                VoiceRow(
                    voice = voice,
                    list = viewModel::currentList,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                    actions = { AddVoiceButton(voice) },
                )
            }
        }
        item(key = "progress") {
            val text = when (state.progress) {
                SearchProgress.IDLE -> stringResource(R.string.voice_search_idle)
                SearchProgress.SHORT -> stringResource(R.string.voice_search_short)
                SearchProgress.ASKING -> stringResource(R.string.voice_search_asking)
                SearchProgress.LIMITED -> stringResource(R.string.voice_search_limited)
                SearchProgress.FAILED -> state.error
                SearchProgress.DONE -> if (groups.all { it.second.isEmpty() }) stringResource(R.string.voice_nothing_found) else ""
            }
            VoiceNotice(text)
        }
    }
}
