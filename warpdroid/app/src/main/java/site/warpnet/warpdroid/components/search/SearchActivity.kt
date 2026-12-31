/* Copyright 2017 Andrew Dawson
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

package site.warpnet.warpdroid.components.search

import android.app.SearchManager
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.Menu
import android.view.MenuInflater
import android.view.MenuItem
import android.view.MotionEvent
import androidx.activity.viewModels
import androidx.appcompat.widget.SearchView
import androidx.core.view.MenuProvider
import com.google.android.material.tabs.TabLayout
import com.google.android.material.tabs.TabLayoutMediator
import site.warpnet.warpdroid.BottomSheetActivity
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.components.voices.VoicePanel
import site.warpnet.warpdroid.components.voices.VoiceSearchViewModel
import site.warpnet.warpdroid.databinding.ActivitySearchBinding
import site.warpnet.warpdroid.settings.PrefKeys
import site.warpnet.warpdroid.ui.WarpdroidTheme
import site.warpnet.warpdroid.util.reduceSwipeSensitivity
import site.warpnet.warpdroid.util.viewBinding
import dagger.hilt.android.AndroidEntryPoint

@AndroidEntryPoint
class SearchActivity : BottomSheetActivity(), MenuProvider, SearchView.OnQueryTextListener {

    private val viewModel: SearchViewModel by viewModels()
    private val voiceSearch: VoiceSearchViewModel by viewModels()

    private val binding by viewBinding(ActivitySearchBinding::inflate)

    private lateinit var searchView: SearchView

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(binding.root)
        setSupportActionBar(binding.toolbar)
        supportActionBar?.apply {
            setDisplayHomeAsUpEnabled(true)
            setDisplayShowHomeEnabled(true)
            setDisplayShowTitleEnabled(false)
        }
        addMenuProvider(this)
        setupPages()
        handleIntent(intent)
    }

    private fun setupPages() {
        binding.pages.reduceSwipeSensitivity()
        binding.pages.adapter = SearchPagerAdapter(this)

        val enableSwipeForTabs = preferences.getBoolean(PrefKeys.ENABLE_SWIPE_FOR_TABS, true)
        binding.pages.isUserInputEnabled = enableSwipeForTabs

        TabLayoutMediator(binding.tabs, binding.pages) { tab, position ->
            tab.text = getPageTitle(position)
        }.attach()
        binding.searchVoicePanel.setContent {
            WarpdroidTheme { VoicePanel() }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleIntent(intent)
    }

    override fun onCreateMenu(menu: Menu, menuInflater: MenuInflater) {
        menuInflater.inflate(R.menu.search_toolbar, menu)
        val searchViewMenuItem = menu.findItem(R.id.action_search)
        searchViewMenuItem.expandActionView()
        searchView = searchViewMenuItem.actionView as SearchView
        setupSearchView()
        setupClearFocusOnClickListeners()
    }

    override fun onMenuItemSelected(menuItem: MenuItem): Boolean {
        return false
    }

    private fun getPageTitle(position: Int): CharSequence {
        return when (position) {
            0 -> getString(R.string.title_accounts)
            SearchPagerAdapter.VOICES_PAGE -> getString(R.string.title_voices)
            else -> throw IllegalArgumentException("Unknown page index: $position")
        }
    }

    private fun handleIntent(intent: Intent) {
        if (Intent.ACTION_SEARCH == intent.action) {
            viewModel.search(intent.getStringExtra(SearchManager.QUERY).orEmpty())
            searchView.clearFocus()
        }
    }

    private fun setupClearFocusOnClickListeners() {
        binding.overlayPagesClickView.setOnTouchListener { view, event ->
            if (event.action == MotionEvent.ACTION_DOWN) {
                searchView.clearFocus()
                view.performClick()
            }
            false
        }
        binding.toolbar.setOnClickListener {
            searchView.clearFocus()
        }
        binding.tabs.addOnTabSelectedListener(object : TabLayout.OnTabSelectedListener {
            override fun onTabSelected(p0: TabLayout.Tab?) {
                searchView.clearFocus()
                onPageShown()
            }

            override fun onTabUnselected(p0: TabLayout.Tab?) {}

            override fun onTabReselected(p0: TabLayout.Tab?) {
                searchView.clearFocus()
            }
        })
    }

    private fun setupSearchView() {
        searchView.setIconifiedByDefault(false)
        searchView.setSearchableInfo(
            (getSystemService(SEARCH_SERVICE) as? SearchManager)?.getSearchableInfo(componentName)
        )

        // SearchView has a bug. If it's displayed 'app:showAsAction="always"' it's too wide,
        // pushing other icons (including the options menu '...' icon) off the edge of the
        // screen.
        //
        // E.g., see:
        //
        // - https://stackoverflow.com/questions/41662373/android-toolbar-searchview-too-wide-to-move-other-items
        // - https://stackoverflow.com/questions/51525088/how-to-control-size-of-a-searchview-in-toolbar
        // - https://stackoverflow.com/questions/36976163/push-icons-away-when-expandig-searchview-in-android-toolbar
        // - https://issuetracker.google.com/issues/36976484
        //
        // The fix is to use 'app:showAsAction="ifRoom|collapseActionView"' and then immediately
        // expand it after inflating. That sets the width correctly.
        //
        // But if you do that code in AppCompatDelegateImpl activates, and when the user presses
        // the "Back" button the SearchView is first set to its collapsed state. The user has to
        // press "Back" again to exit the activity. This is clearly unacceptable.
        //
        // It appears to be impossible to override this behaviour on API level < 33.
        //
        // SearchView does allow you to specify the maximum width. So take the screen width,
        // subtract 48dp * 2 (for the menu icon and back icon on either side), convert to pixels,
        // and use that.
        val pxScreenWidth = resources.displayMetrics.widthPixels
        val pxBuffer = ((48 * 2) * resources.displayMetrics.density).toInt()
        searchView.maxWidth = pxScreenWidth - pxBuffer

        // Keep text that was entered also when switching to a different tab (before the search is executed)
        searchView.setOnQueryTextListener(this)
        searchView.setQuery(viewModel.currentSearchFieldContent ?: "", false)

        if (viewModel.currentSearchFieldContent == "") searchView.requestFocus()
        onPageShown()
    }

    private val isVoicesPage: Boolean
        get() = binding.tabs.selectedTabPosition == SearchPagerAdapter.VOICES_PAGE

    private fun onPageShown() {
        val query = viewModel.currentSearchFieldContent.orEmpty()
        searchView.queryHint = getString(if (isVoicesPage) R.string.voice_search else R.string.hint_search)
        if (isVoicesPage) {
            voiceSearch.search(query)
        } else if (query.isNotBlank() && query != viewModel.currentQuery.value) {
            viewModel.search(query)
        }
    }

    override fun onQueryTextSubmit(query: String?): Boolean {
        return false
    }

    override fun onQueryTextChange(newText: String?): Boolean {
        viewModel.currentSearchFieldContent = newText
        if (isVoicesPage) voiceSearch.search(newText.orEmpty())

        return false
    }

    companion object {
        const val TAG = "SearchActivity"
        fun getIntent(context: Context) = Intent(context, SearchActivity::class.java)
    }
}
