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
import android.widget.Toast
import androidx.compose.ui.platform.ComposeView
import androidx.compose.ui.platform.ViewCompositionStrategy
import androidx.fragment.app.Fragment
import androidx.fragment.app.viewModels
import androidx.lifecycle.lifecycleScope
import dagger.hilt.android.AndroidEntryPoint
import kotlinx.coroutines.launch
import site.warpnet.warpdroid.interfaces.RefreshableFragment
import site.warpnet.warpdroid.ui.WarpdroidTheme
import site.warpnet.warpdroid.util.viewAccount

@AndroidEntryPoint
class VoicesFragment :
    Fragment(),
    RefreshableFragment {

    private val viewModel: VoicesViewModel by viewModels()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        viewModel.open(requireArguments().getString(ACCOUNT_ID_ARG).orEmpty())
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View =
        ComposeView(inflater.context).apply {
            setViewCompositionStrategy(ViewCompositionStrategy.DisposeOnViewTreeLifecycleDestroyed)
            setContent {
                WarpdroidTheme { VoicesTab(viewModel) { requireContext().viewAccount(it) } }
            }
        }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        viewLifecycleOwner.lifecycleScope.launch {
            viewModel.messages.collect { Toast.makeText(requireContext(), it, Toast.LENGTH_LONG).show() }
        }
    }

    override fun refreshContent() = viewModel.refresh()

    companion object {
        private const val ACCOUNT_ID_ARG = "account_id"

        fun newInstance(accountId: String) = VoicesFragment().apply {
            arguments = Bundle().apply { putString(ACCOUNT_ID_ARG, accountId) }
        }
    }
}
