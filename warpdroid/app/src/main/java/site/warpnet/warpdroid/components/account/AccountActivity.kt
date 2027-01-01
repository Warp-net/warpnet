/* Copyright 2018 Conny Duck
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

package site.warpnet.warpdroid.components.account

import android.animation.ArgbEvaluator
import android.content.Context
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.os.Build
import android.os.Bundle
import android.text.SpannableStringBuilder
import android.text.style.StyleSpan
import android.view.Menu
import android.view.MenuInflater
import android.view.MenuItem
import android.view.View
import android.view.ViewGroup
import androidx.activity.viewModels
import androidx.annotation.ColorInt
import androidx.annotation.DrawableRes
import androidx.annotation.Px
import androidx.appcompat.R as appcompatR
import androidx.appcompat.content.res.AppCompatResources
import androidx.core.app.ActivityOptionsCompat
import androidx.core.graphics.ColorUtils
import androidx.core.graphics.toColorInt
import androidx.core.view.MenuProvider
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat.Type.systemBars
import androidx.core.view.updateLayoutParams
import androidx.core.view.updatePadding
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.viewpager2.widget.MarginPageTransformer
import com.google.android.material.R as materialR
import com.google.android.material.appbar.AppBarLayout
import com.google.android.material.chip.Chip
import com.google.android.material.color.MaterialColors
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.floatingactionbutton.FloatingActionButton
import com.google.android.material.shape.MaterialShapeDrawable
import com.google.android.material.shape.ShapeAppearanceModel
import com.google.android.material.snackbar.Snackbar
import com.google.android.material.tabs.TabLayout
import com.google.android.material.tabs.TabLayoutMediator
import site.warpnet.warpdroid.BottomSheetActivity
import site.warpnet.warpdroid.EditProfileActivity
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.TweetListActivity
import site.warpnet.warpdroid.ViewMediaActivity
import site.warpnet.warpdroid.components.accountlist.AccountListActivity
import site.warpnet.warpdroid.components.chats.ChatMessagesActivity
import site.warpnet.warpdroid.components.compose.ComposeActivity
import site.warpnet.warpdroid.components.voices.VoicePanel
import site.warpnet.warpdroid.components.voices.VoiceStatusLine
import site.warpnet.warpdroid.databinding.ActivityAccountBinding
import site.warpnet.warpdroid.db.DraftsAlert
import site.warpnet.warpdroid.db.entity.AccountEntity
import site.warpnet.warpdroid.entity.User
import site.warpnet.warpdroid.entity.Relationship
import site.warpnet.warpdroid.interfaces.AccountSelectionListener
import site.warpnet.warpdroid.interfaces.ActionButtonActivity
import site.warpnet.warpdroid.interfaces.LinkListener
import site.warpnet.warpdroid.interfaces.ReselectableFragment
import site.warpnet.warpdroid.settings.PrefKeys
import site.warpnet.warpdroid.ui.WarpdroidTheme
import site.warpnet.warpdroid.util.Error
import site.warpnet.warpdroid.util.Loading
import site.warpnet.warpdroid.util.Success
import site.warpnet.warpdroid.util.copyToClipboard
import site.warpnet.warpdroid.util.ensureBottomMargin
import site.warpnet.warpdroid.util.getDomain
import site.warpnet.warpdroid.util.hide
import site.warpnet.warpdroid.util.loadAvatar
import site.warpnet.warpdroid.util.loadHeader
import site.warpnet.warpdroid.util.parseAsWarpnetHtml
import site.warpnet.warpdroid.util.reduceSwipeSensitivity
import site.warpnet.warpdroid.util.setClickableText
import site.warpnet.warpdroid.util.show
import site.warpnet.warpdroid.util.startActivityWithSlideInAnimation
import site.warpnet.warpdroid.util.viewBinding
import site.warpnet.warpdroid.util.visible
import site.warpnet.warpdroid.view.showMuteAccountDialog
import dagger.hilt.android.AndroidEntryPoint
import java.text.NumberFormat
import java.text.ParseException
import java.text.SimpleDateFormat
import java.util.Locale
import javax.inject.Inject
import kotlin.math.abs
import kotlinx.coroutines.launch

@AndroidEntryPoint
class AccountActivity : BottomSheetActivity(), ActionButtonActivity, MenuProvider, LinkListener {

    @Inject
    lateinit var draftsAlert: DraftsAlert

    private val viewModel: AccountViewModel by viewModels()

    private val binding: ActivityAccountBinding by viewBinding(ActivityAccountBinding::inflate)

    private lateinit var accountFieldAdapter: AccountFieldAdapter

    private var followState: FollowState = FollowState.NOT_FOLLOWING
    private var blocking: Boolean = false
    private var muting: Boolean = false
    private var showingRetweets: Boolean = false
    private var subscribing: Boolean = false
    private var loadedAccount: User? = null

    private var animateAvatar: Boolean = false
    private var animateEmojis: Boolean = false

    // for scroll animation
    private var oldOffset: Int = 0

    @ColorInt
    private var toolbarColor: Int = 0

    @ColorInt
    private var statusBarColorTransparent: Int = 0

    @ColorInt
    private var statusBarColorOpaque: Int = 0

    private var avatarSize: Float = 0f

    @Px
    private var titleVisibleHeight: Int = 0
    private lateinit var domain: String

    private enum class FollowState {
        NOT_FOLLOWING,
        FOLLOWING,
        REQUESTED
    }

    private lateinit var adapter: AccountPagerAdapter

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        loadResources()
        makeNotificationBarTransparent()
        setContentView(binding.root)
        addMenuProvider(this)

        // Obtain information to fill out the profile.
        viewModel.setAccountInfo(intent.getStringExtra(KEY_ACCOUNT_ID)!!)

        animateAvatar = preferences.getBoolean(PrefKeys.ANIMATE_GIF_AVATARS, false)
        animateEmojis = preferences.getBoolean(PrefKeys.ANIMATE_CUSTOM_EMOJIS, false)

        handleWindowInsets()
        setupToolbar()
        setupTabs()
        binding.accountVoiceStatus.setContent {
            WarpdroidTheme { VoiceStatusLine(viewModel.accountId) }
        }
        binding.accountVoicePanel.setContent {
            WarpdroidTheme { VoicePanel() }
        }
        setupAccountViews()
        setupRefreshLayout()
        subscribeObservables()

        if (viewModel.isSelf) {
            updateButtons()
        }
    }

    /**
     * Load colors and dimensions from resources
     */
    private fun loadResources() {
        toolbarColor = MaterialColors.getColor(binding.accountToolbar, materialR.attr.colorSurface)
        statusBarColorTransparent = getColor(R.color.transparent_statusbar_background)
        statusBarColorOpaque = MaterialColors.getColor(binding.accountToolbar, appcompatR.attr.colorPrimaryDark)
        avatarSize = resources.getDimension(R.dimen.account_activity_avatar_size)
        titleVisibleHeight = resources.getDimensionPixelSize(R.dimen.account_activity_scroll_title_visible_height)
    }

    /**
     * Setup account widgets visibility and actions
     */
    private fun setupAccountViews() {
        // Initialise the default UI states.
        binding.accountFloatingActionButton.hide()
        binding.accountFollowButton.hide()
        binding.accountMuteButton.hide()
        binding.accountMessageButton.hide()
        binding.accountFollowsYouTextView.hide()

        // setup the RecyclerView for the account fields
        accountFieldAdapter = AccountFieldAdapter(this, animateEmojis)
        binding.accountFieldList.isNestedScrollingEnabled = false
        binding.accountFieldList.layoutManager = LinearLayoutManager(this)
        binding.accountFieldList.adapter = accountFieldAdapter

        val accountListClickListener = { v: View ->
            val type = when (v.id) {
                R.id.accountFollowers -> AccountListActivity.Type.FOLLOWERS
                R.id.accountFollowing -> AccountListActivity.Type.FOLLOWS
                else -> throw AssertionError()
            }
            val accountListIntent = AccountListActivity.newIntent(this, type, viewModel.accountId)
            startActivityWithSlideInAnimation(accountListIntent)
        }
        binding.accountFollowers.setOnClickListener(accountListClickListener)
        binding.accountFollowing.setOnClickListener(accountListClickListener)

        binding.accountStatuses.setOnClickListener {
            // Make nice ripple effect on tab
            binding.accountTabLayout.getTabAt(0)!!.select()
            val poorTabView = (binding.accountTabLayout.getChildAt(0) as ViewGroup).getChildAt(0)
            poorTabView.isPressed = true
            binding.accountTabLayout.postDelayed({ poorTabView.isPressed = false }, 300)
        }

        // If wellbeing mode is enabled, follow stats and posts count should be hidden
        val wellbeingEnabled = preferences.getBoolean(PrefKeys.WELLBEING_HIDE_STATS_PROFILE, false)

        if (wellbeingEnabled) {
            binding.accountStatuses.hide()
            binding.accountFollowers.hide()
            binding.accountFollowing.hide()
        }
    }

    /**
     * Init timeline tabs
     */
    private fun setupTabs() {
        // Setup the tabs and timeline pager.
        adapter = AccountPagerAdapter(this, viewModel.accountId)

        binding.accountFragmentViewPager.reduceSwipeSensitivity()
        binding.accountFragmentViewPager.adapter = adapter
        // Default offscreen prefetch (-1) instead of 2: opening Profile no longer
        // composes 3 TimelineFragment LazyLists at once. Trade-off is a small lag
        // on the first swipe to a not-yet-loaded tab; opening the screen is the
        // hotter path on a low-end device.

        val pageTitles =
            arrayOf(
                getString(R.string.title_posts),
                getString(R.string.title_posts_with_replies),
                getString(R.string.title_posts_pinned),
                getString(R.string.title_media),
                getString(R.string.title_voices)
            )

        TabLayoutMediator(
            binding.accountTabLayout,
            binding.accountFragmentViewPager
        ) { tab, position ->
            tab.text = pageTitles[position]
        }.attach()

        val pageMargin = resources.getDimensionPixelSize(R.dimen.tab_page_margin)
        binding.accountFragmentViewPager.setPageTransformer(MarginPageTransformer(pageMargin))

        val enableSwipeForTabs = preferences.getBoolean(PrefKeys.ENABLE_SWIPE_FOR_TABS, true)
        binding.accountFragmentViewPager.isUserInputEnabled = enableSwipeForTabs

        binding.accountTabLayout.addOnTabSelectedListener(object : TabLayout.OnTabSelectedListener {
            override fun onTabReselected(tab: TabLayout.Tab?) {
                tab?.position?.let { position ->
                    (adapter.getFragment(position) as? ReselectableFragment)?.onReselect()
                }
            }

            override fun onTabUnselected(tab: TabLayout.Tab?) {}

            override fun onTabSelected(tab: TabLayout.Tab?) {}
        })
    }

    private fun handleWindowInsets() {
        binding.accountFloatingActionButton.ensureBottomMargin()
        ViewCompat.setOnApplyWindowInsetsListener(binding.accountCoordinatorLayout) { _, insets ->
            val systemBarInsets = insets.getInsets(systemBars())
            val top = systemBarInsets.top

            binding.accountToolbar.updateLayoutParams<ViewGroup.MarginLayoutParams> {
                topMargin = top
            }

            binding.swipeToRefreshLayout.setProgressViewEndTarget(
                false,
                top + resources.getDimensionPixelSize(R.dimen.account_swiperefresh_distance)
            )

            insets.inset(0, top, 0, 0)
        }
    }

    private fun setupToolbar() {
        // Setup the toolbar.
        setSupportActionBar(binding.accountToolbar)
        supportActionBar?.run {
            setDisplayHomeAsUpEnabled(true)
            setDisplayShowHomeEnabled(true)
            setDisplayShowTitleEnabled(false)
        }

        binding.accountToolbar.setBackgroundColor(Color.TRANSPARENT)

        binding.accountToolbar.setNavigationIcon(R.drawable.toolbar_icon_arrow_back_with_background)
        binding.accountToolbar.overflowIcon = AppCompatResources.getDrawable(this, R.drawable.toolbar_icon_more_with_background)

        val avatarBackground = MaterialShapeDrawable().apply {
            fillColor = ColorStateList.valueOf(toolbarColor)
            shapeAppearanceModel = ShapeAppearanceModel.builder()
                .setAllCornerSizes(resources.getDimension(R.dimen.account_avatar_background_radius))
                .build()
        }
        binding.accountAvatarImageView.background = avatarBackground

        // Add a listener to change the toolbar icon color when it enters/exits its collapsed state.
        binding.accountAppBarLayout.addOnOffsetChangedListener(object : AppBarLayout.OnOffsetChangedListener {

            override fun onOffsetChanged(appBarLayout: AppBarLayout, verticalOffset: Int) {
                if (verticalOffset == oldOffset) {
                    return
                }
                oldOffset = verticalOffset

                if (titleVisibleHeight + verticalOffset < 0) {
                    supportActionBar?.setDisplayShowTitleEnabled(true)
                } else {
                    supportActionBar?.setDisplayShowTitleEnabled(false)
                }

                val scaledAvatarSize = (avatarSize + verticalOffset) / avatarSize

                binding.accountAvatarImageView.scaleX = scaledAvatarSize
                binding.accountAvatarImageView.scaleY = scaledAvatarSize

                binding.accountAvatarImageView.visible(scaledAvatarSize > 0)

                val transparencyPercent = (abs(verticalOffset) / titleVisibleHeight.toFloat()).coerceAtMost(
                    1f
                )

                if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) {
                    @Suppress("DEPRECATION")
                    window.statusBarColor = argbEvaluator.evaluate(transparencyPercent, statusBarColorTransparent, statusBarColorOpaque) as Int
                }

                val evaluatedToolbarColor = argbEvaluator.evaluate(
                    transparencyPercent,
                    Color.TRANSPARENT,
                    toolbarColor
                ) as Int

                binding.accountToolbar.setBackgroundColor(evaluatedToolbarColor)
                binding.accountStatusBarScrim.setBackgroundColor(evaluatedToolbarColor)

                binding.swipeToRefreshLayout.isEnabled = verticalOffset == 0
            }
        })
    }

    private fun makeNotificationBarTransparent() {
        WindowCompat.setDecorFitsSystemWindows(window, false)
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) {
            @Suppress("DEPRECATION")
            window.statusBarColor = statusBarColorTransparent
        }
    }

    /**
     * Subscribe to data loaded at the view model
     */
    private fun subscribeObservables() {
        lifecycleScope.launch {
            viewModel.accountData.collect {
                if (it == null) return@collect
                when (it) {
                    is Success -> {
                        onAccountChanged(it.data)
                        binding.swipeToRefreshLayout.isEnabled = true
                    }
                    is Error -> {
                        Snackbar.make(
                            binding.accountCoordinatorLayout,
                            R.string.error_generic,
                            Snackbar.LENGTH_LONG
                        )
                            .setAction(R.string.action_retry) { viewModel.refresh() }
                            .show()
                        binding.swipeToRefreshLayout.isEnabled = true
                    }
                    is Loading -> { }
                }
            }
        }
        lifecycleScope.launch {
            viewModel.relationshipData.collect {
                val relation = it?.data
                if (relation != null) {
                    onRelationshipChanged(relation)
                }

                if (it is Error) {
                    Snackbar.make(
                        binding.accountCoordinatorLayout,
                        R.string.error_generic,
                        Snackbar.LENGTH_LONG
                    )
                        .setAction(R.string.action_retry) { viewModel.refresh() }
                        .show()
                }
            }
        }
        // "Post failed" dialog should display in this activity
        draftsAlert.observeInContext(this, true)
    }

    private fun onRefresh() {
        viewModel.refresh()
        adapter.refreshContent()
    }

    /**
     * Setup swipe to refresh layout
     */
    private fun setupRefreshLayout() {
        binding.swipeToRefreshLayout.isEnabled = false // will only be enabled after the first load completed
        binding.swipeToRefreshLayout.setOnRefreshListener { onRefresh() }
        lifecycleScope.launch {
            viewModel.isRefreshing.collect {
                binding.swipeToRefreshLayout.isRefreshing = it
            }
        }
    }

    private fun onAccountChanged(account: User?) {
        loadedAccount = account ?: return

        val usernameFormatted = getString(R.string.post_username_format, account.username)
        binding.accountUsernameTextView.text = usernameFormatted
        binding.accountDisplayNameTextView.text = account.name

        // Long press on username to copy it to clipboard
        for (view in listOf(binding.accountUsernameTextView, binding.accountDisplayNameTextView)) {
            view.setOnLongClickListener {
                loadedAccount?.let { loadedAccount ->
                    copyToClipboard(
                        getFullUsername(loadedAccount),
                        getString(R.string.account_username_copied),
                    )
                }
                true
            }
        }

        val hiddenReason = account.hiddenReason
        if (hiddenReason != null) {
            binding.accountNoteTextView.text = if (hiddenReason.isEmpty()) {
                getString(R.string.tweet_hidden_by_moderators)
            } else {
                getString(R.string.tweet_hidden_by_moderators_reason, hiddenReason)
            }
        } else {
            val parsedNote = account.note.parseAsWarpnetHtml()
            setClickableText(binding.accountNoteTextView, parsedNote, emptyList(), this)
        }

        accountFieldAdapter.fields = account.fields
        accountFieldAdapter.emojis = account.emojis
        accountFieldAdapter.notifyDataSetChanged()

        binding.accountLockedImageView.visible(account.locked)

        updateAccountAvatar()
        updateToolbar()
        updateBadges()
        updateAccountJoinedDate()
        updateAccountStats()
        updateNetworkWarning()
        invalidateOptionsMenu()

        binding.accountMuteButton.setOnClickListener {
            viewModel.unmuteAccount()
            updateMuteButton()
        }
        updateMessageButton()
        binding.accountMessageButton.setOnClickListener { openChat(account) }
    }

    // Bridged networks have no direct messages.
    private fun updateMessageButton() {
        val isReachable = loadedAccount?.isBridged == false && !viewModel.isSelf && !blocking
        binding.accountMessageButton.visible(isReachable)
    }

    private fun openChat(account: User) {
        lifecycleScope.launch {
            val chatId = viewModel.openChat()
            if (chatId == null) {
                Snackbar.make(binding.accountCoordinatorLayout, R.string.failed_open_chat, Snackbar.LENGTH_SHORT).show()
                return@launch
            }
            startActivityWithSlideInAnimation(
                ChatMessagesActivity.newIntent(this@AccountActivity, chatId, account.id, account.name)
            )
        }
    }

    private fun updateBadges() {
        binding.accountBadgeContainer.removeAllViews()

        val isLight = resources.getBoolean(R.bool.lightNavigationBar)

        if (loadedAccount?.bot == true) {
            val badgeView =
                getBadge(
                    getColor(R.color.warpdroid_grey_50),
                    R.drawable.ic_bot_24dp,
                    getString(R.string.profile_badge_bot_text),
                    isLight
                )
            binding.accountBadgeContainer.addView(badgeView)
        }

        loadedAccount?.roles?.forEach { role ->
            val badgeColor = if (role.color.isNotBlank()) {
                role.color.toColorInt()
            } else {
                // sometimes the color is not set for a role, in this case fall back to our default blue
                getColor(R.color.warpdroid_blue)
            }

            val sb = SpannableStringBuilder("${role.name} ${viewModel.domain}")
            sb.setSpan(StyleSpan(Typeface.BOLD), 0, role.name.length, 0)

            val badgeView = getBadge(badgeColor, R.drawable.ic_person_24dp, sb, isLight)

            binding.accountBadgeContainer.addView(badgeView)
        }
    }

    private fun updateAccountJoinedDate() {
        loadedAccount?.let { account ->
            try {
                binding.accountDateJoined.text = resources.getString(
                    R.string.account_date_joined,
                    SimpleDateFormat("MMMM, yyyy", Locale.getDefault()).format(account.createdAt)
                )
                binding.accountDateJoined.visibility = View.VISIBLE
            } catch (e: ParseException) {
                binding.accountDateJoined.visibility = View.GONE
            }
        }
    }

    // Warn when the viewed account is bridged from a foreign network
    // (e.g. Mastodon): leaving the trusted Warpnet zone means actions are
    // stored on that network's servers and moderated by humans, not by
    // Warpnet's automated moderation. Mirrors the desktop profile banner.
    private fun updateNetworkWarning() {
        val network = loadedAccount?.network.orEmpty()
        val foreign = network.isNotBlank() &&
            network !in setOf("warpnet", "testnet", "mainnet")
        binding.accountNetworkWarning.visible(foreign)
        if (foreign) {
            binding.accountNetworkWarningText.text =
                getString(R.string.account_network_warning, network)
        }
    }

    /**
     * Load account's avatar and header image
     */
    private fun updateAccountAvatar() {
        loadedAccount?.let { account ->

            loadAvatar(
                account.avatar,
                binding.accountAvatarImageView,
                resources.getDimensionPixelSize(R.dimen.avatar_radius_94dp),
                animateAvatar
            )

            loadHeader(account.header, binding.accountHeaderImageView)

            binding.accountAvatarImageView.setOnClickListener { view ->
                viewImage(view, account.avatar)
            }
            binding.accountHeaderImageView.setOnClickListener { view ->
                viewImage(view, account.header)
            }
        }
    }

    private fun viewImage(view: View, uri: String) {
        view.transitionName = uri
        startActivity(
            ViewMediaActivity.newSingleImageIntent(view.context, uri),
            ActivityOptionsCompat.makeSceneTransitionAnimation(this, view, uri).toBundle()
        )
    }

    /**
     * Update toolbar views for loaded account
     */
    private fun updateToolbar() {
        loadedAccount?.let { account ->
            supportActionBar?.title = account.name
            supportActionBar?.subtitle = String.format(getString(R.string.post_username_format), account.username)
        }
    }

    /**
     * Update account stat info
     */
    private fun updateAccountStats() {
        loadedAccount?.let { account ->
            val numberFormat = NumberFormat.getNumberInstance()
            binding.accountFollowersTextView.text = numberFormat.format(account.followersCount)
            binding.accountFollowingTextView.text = numberFormat.format(account.followingCount)
            binding.accountStatusesTextView.text = numberFormat.format(account.statusesCount)

            binding.accountFloatingActionButton.setOnClickListener { mention() }

            binding.accountFollowButton.setOnClickListener {
                val confirmFollows = preferences.getBoolean(PrefKeys.CONFIRM_FOLLOWS, false)
                if (viewModel.isSelf) {
                    val intent = Intent(this@AccountActivity, EditProfileActivity::class.java)
                    startActivity(intent)
                    return@setOnClickListener
                }

                if (blocking) {
                    viewModel.changeBlockState()
                    return@setOnClickListener
                }

                when (followState) {
                    FollowState.NOT_FOLLOWING -> {
                        if (confirmFollows) {
                            showFollowWarningDialog()
                        } else {
                            viewModel.changeFollowState()
                        }
                    }
                    FollowState.REQUESTED -> {
                        showFollowRequestPendingDialog()
                    }
                    FollowState.FOLLOWING -> {
                        showUnfollowWarningDialog()
                    }
                }
                updateFollowButton()
                updateSubscribeButton()
            }
        }
    }

    private fun onRelationshipChanged(relation: Relationship) {
        followState = when {
            relation.following -> FollowState.FOLLOWING
            relation.requested -> FollowState.REQUESTED
            else -> FollowState.NOT_FOLLOWING
        }
        blocking = relation.blocking
        muting = relation.muting
        showingRetweets = relation.showingRetweets

        binding.accountFollowsYouTextView.visible(relation.followedBy)

        // because subscribing is Pleroma extension, enable it __only__ when we have non-null subscribing field
        // it's also now supported in Warpnet 3.3.0rc but called notifying and use different API call
        if (!viewModel.isSelf &&
            followState == FollowState.FOLLOWING &&
            (relation.subscribing != null || relation.notifying != null)
        ) {
            binding.accountSubscribeButton.show()
            binding.accountSubscribeButton.setOnClickListener {
                viewModel.changeSubscribingState()
            }
            if (relation.notifying != null) {
                subscribing = relation.notifying
            } else if (relation.subscribing != null) {
                subscribing = relation.subscribing
            }
        }

        updateButtons()
    }

    private fun updateFollowButton() {
        if (viewModel.isSelf) {
            binding.accountFollowButton.setText(R.string.action_edit_own_profile)
            return
        }
        if (blocking) {
            binding.accountFollowButton.setText(R.string.action_unblock)
            return
        }
        when (followState) {
            FollowState.NOT_FOLLOWING -> {
                binding.accountFollowButton.setText(R.string.action_follow)
            }
            FollowState.REQUESTED -> {
                binding.accountFollowButton.setText(R.string.state_follow_requested)
            }
            FollowState.FOLLOWING -> {
                binding.accountFollowButton.setText(R.string.action_unfollow)
            }
        }
    }

    private fun updateMuteButton() {
        if (muting) {
            binding.accountMuteButton.setIconResource(R.drawable.ic_volume_up_24dp)
        } else {
            binding.accountMuteButton.hide()
        }
    }

    private fun updateSubscribeButton() {
        if (followState != FollowState.FOLLOWING) {
            binding.accountSubscribeButton.hide()
        }

        if (subscribing) {
            binding.accountSubscribeButton.setIconResource(R.drawable.ic_notifications_active_24dp)
            binding.accountSubscribeButton.contentDescription = getString(R.string.action_unsubscribe_account)
        } else {
            binding.accountSubscribeButton.setIconResource(R.drawable.ic_notifications_24dp)
            binding.accountSubscribeButton.contentDescription = getString(R.string.action_subscribe_account)
        }
    }

    private fun updateButtons() {
        invalidateOptionsMenu()

        binding.accountFollowButton.show()
        updateFollowButton()
        updateSubscribeButton()
        updateMessageButton()

        if (blocking) {
            binding.accountFloatingActionButton.hide()
            binding.accountMuteButton.hide()
        } else {
            binding.accountFloatingActionButton.show()
            binding.accountMuteButton.visible(muting)
            updateMuteButton()
        }
    }

    override fun onCreateMenu(menu: Menu, menuInflater: MenuInflater) {
        menuInflater.inflate(R.menu.account_toolbar, menu)

        val openAsItem = menu.findItem(R.id.action_open_as)
        val title = openAsText
        if (title == null) {
            openAsItem.isVisible = false
        } else {
            openAsItem.title = title
        }

        if (!viewModel.isSelf) {
            val block = menu.findItem(R.id.action_block)
            block.title = if (blocking) {
                getString(R.string.action_unblock)
            } else {
                getString(R.string.action_block)
            }

            val mute = menu.findItem(R.id.action_mute)
            mute.title = if (muting) {
                getString(R.string.action_unmute)
            } else {
                getString(R.string.action_mute)
            }

            if (followState == FollowState.FOLLOWING) {
                val showRetweets = menu.findItem(R.id.action_show_retweets)
                showRetweets.title = if (showingRetweets) {
                    getString(R.string.action_hide_retweets)
                } else {
                    getString(R.string.action_show_retweets)
                }
            } else {
                menu.removeItem(R.id.action_show_retweets)
            }
        } else {
            // It shouldn't be possible to block, mute or report yourself.
            menu.removeItem(R.id.action_block)
            menu.removeItem(R.id.action_mute)
            menu.removeItem(R.id.action_report)
            menu.removeItem(R.id.action_show_retweets)
        }

        if (!viewModel.isSelf && followState != FollowState.FOLLOWING) {
            menu.removeItem(R.id.action_add_or_remove_from_list)
        }
    }

    private fun showFollowRequestPendingDialog() {
        MaterialAlertDialogBuilder(this)
            .setMessage(R.string.dialog_message_cancel_follow_request)
            .setPositiveButton(android.R.string.ok) { _, _ -> viewModel.changeFollowState() }
            .setNegativeButton(android.R.string.cancel, null)
            .show()
    }

    private fun showUnfollowWarningDialog() {
        MaterialAlertDialogBuilder(this)
            .setMessage(R.string.dialog_unfollow_warning)
            .setPositiveButton(android.R.string.ok) { _, _ -> viewModel.changeFollowState() }
            .setNegativeButton(android.R.string.cancel, null)
            .show()
    }

    private fun showFollowWarningDialog() {
        MaterialAlertDialogBuilder(this)
            .setMessage(R.string.dialog_follow_warning)
            .setPositiveButton(android.R.string.ok) { _, _ -> viewModel.changeFollowState() }
            .setNegativeButton(android.R.string.cancel, null)
            .show()
    }

    private fun toggleBlock() {
        if (viewModel.relationshipData.value?.data?.blocking != true) {
            MaterialAlertDialogBuilder(this)
                .setMessage(getString(R.string.dialog_block_warning, loadedAccount?.username))
                .setPositiveButton(android.R.string.ok) { _, _ -> viewModel.changeBlockState() }
                .setNegativeButton(android.R.string.cancel, null)
                .show()
        } else {
            viewModel.changeBlockState()
        }
    }

    private fun toggleMute() {
        if (viewModel.relationshipData.value?.data?.muting != true) {
            loadedAccount?.let {
                showMuteAccountDialog(
                    this,
                    it.username
                ) { notifications, duration ->
                    viewModel.muteAccount(notifications, duration)
                }
            }
        } else {
            viewModel.unmuteAccount()
        }
    }

    private fun showReportDialog() {
        val account = loadedAccount ?: return
        // Violation labels mirror the active Llama Guard hazard classes the
        // moderation engine reports (see the `moderation` repo, prompt.go).
        // Kept as literals rather than a localized string-array on purpose:
        // the joined reason is a cross-client wire value the moderators and
        // engine match against, so it must stay identical across locales.
        val categories = arrayOf(
            "Violent Crimes",
            "Non-Violent Crimes",
            "Sex Crimes",
            "Child Exploitation",
            "Privacy",
            "Indiscriminate Weapons",
            "Hate",
            "Self-Harm",
            "Code Interpreter Abuse",
        )
        val checked = BooleanArray(categories.size)
        MaterialAlertDialogBuilder(this)
            .setTitle(getString(R.string.report_username_format, account.username))
            .setMultiChoiceItems(categories, checked) { _, which, isChecked ->
                checked[which] = isChecked
            }
            .setPositiveButton(R.string.action_report) { _, _ ->
                val reason = categories
                    .filterIndexed { index, _ -> checked[index] }
                    .joinToString(", ")
                if (reason.isNotBlank()) {
                    lifecycleScope.launch {
                        val sent = viewModel.reportAccount(reason)
                        Snackbar.make(
                            binding.accountCoordinatorLayout,
                            if (sent) R.string.confirmation_reported else R.string.failed_report,
                            Snackbar.LENGTH_SHORT
                        ).show()
                    }
                }
            }
            .setNegativeButton(android.R.string.cancel, null)
            .show()
    }

    private fun mention() {
        loadedAccount?.let {
            val options = if (viewModel.isSelf) {
                ComposeActivity.ComposeOptions(kind = ComposeActivity.ComposeKind.NEW)
            } else {
                ComposeActivity.ComposeOptions(
                    mentionedUsernames = setOf(it.username),
                    kind = ComposeActivity.ComposeKind.NEW
                )
            }
            val intent = ComposeActivity.newIntent(this, options)
            startActivity(intent)
        }
    }

    override fun onViewAccount(accountId: String) {
        val intent = Intent(this, AccountActivity::class.java)
        intent.putExtra("id", accountId)
        startActivityWithSlideInAnimation(intent)
    }

    override fun onViewUrl(url: String) {
        viewUrl(url)
    }

    override fun onMenuItemSelected(item: MenuItem): Boolean {
        when (item.itemId) {
            R.id.action_open_in_web -> {
                // If the account isn't loaded yet, eat the input.
                loadedAccount?.let { loadedAccount ->
                    openLink(loadedAccount.url)
                }
                return true
            }
            R.id.action_open_as -> {
                loadedAccount?.let { loadedAccount ->
                    showAccountChooserDialog(
                        item.title,
                        false,
                        object : AccountSelectionListener {
                            override fun onAccountSelected(account: AccountEntity) {
                                openAsAccount(loadedAccount.url, account)
                            }
                        }
                    )
                }
            }
            R.id.action_share_account_link -> {
                // If the account isn't loaded yet, eat the input.
                loadedAccount?.let { loadedAccount ->
                    val url = loadedAccount.url
                    val sendIntent = Intent()
                    sendIntent.action = Intent.ACTION_SEND
                    sendIntent.putExtra(Intent.EXTRA_TEXT, url)
                    sendIntent.type = "text/plain"
                    startActivity(
                        Intent.createChooser(
                            sendIntent,
                            resources.getText(R.string.send_account_link_to)
                        )
                    )
                }
                return true
            }
            R.id.action_share_account_username -> {
                // If the account isn't loaded yet, eat the input.
                loadedAccount?.let { loadedAccount ->
                    val fullUsername = getFullUsername(loadedAccount)
                    val sendIntent = Intent()
                    sendIntent.action = Intent.ACTION_SEND
                    sendIntent.putExtra(Intent.EXTRA_TEXT, fullUsername)
                    sendIntent.type = "text/plain"
                    startActivity(
                        Intent.createChooser(
                            sendIntent,
                            resources.getText(R.string.send_account_username_to)
                        )
                    )
                }
                return true
            }
            R.id.action_block -> {
                toggleBlock()
                return true
            }
            R.id.action_report -> {
                showReportDialog()
                return true
            }
            R.id.action_mute -> {
                toggleMute()
                return true
            }
            R.id.action_show_retweets -> {
                viewModel.changeShowRetweetsState()
                return true
            }
            R.id.action_refresh -> {
                onRefresh()
                return true
            }
        }
        return false
    }

    override fun getActionButton(): FloatingActionButton? {
        return if (!blocking) {
            binding.accountFloatingActionButton
        } else {
            null
        }
    }

    private fun getFullUsername(account: User): String {
        return if (account.isRemote) {
            "@" + account.username
        } else {
            val localUsername = account.localUsername
            // Note: !! here will crash if this pane is ever shown to a logged-out user. With AccountActivity this is believed to be impossible.
            val domain = accountManager.activeAccount!!.domain
            "@$localUsername@$domain"
        }
    }

    private fun getBadge(
        @ColorInt baseColor: Int,
        @DrawableRes icon: Int,
        text: CharSequence,
        isLight: Boolean
    ): Chip {
        val badge = Chip(this)

        // text color with maximum contrast
        val textColor = if (isLight) Color.BLACK else Color.WHITE
        // badge color with 50% transparency so it blends in with the theme background
        val backgroundColor = Color.argb(
            128,
            Color.red(baseColor),
            Color.green(baseColor),
            Color.blue(baseColor)
        )
        // a color between the text color and the badge color
        val outlineColor = ColorUtils.blendARGB(textColor, baseColor, 0.7f)

        // configure the badge
        badge.text = text
        badge.setTextColor(textColor)
        badge.chipStrokeWidth = resources.getDimension(R.dimen.profile_badge_stroke_width)
        badge.chipStrokeColor = ColorStateList.valueOf(outlineColor)
        badge.setChipIconResource(icon)
        badge.isChipIconVisible = true
        badge.chipIconSize = resources.getDimension(R.dimen.profile_badge_icon_size)
        badge.chipIconTint = ColorStateList.valueOf(outlineColor)
        badge.chipBackgroundColor = ColorStateList.valueOf(backgroundColor)

        // badge isn't clickable, so disable all related behavior
        badge.isClickable = false
        badge.isFocusable = false
        badge.setEnsureMinTouchTargetSize(false)
        badge.isCloseIconVisible = false

        // reset some chip defaults so it looks better for our badge usecase
        badge.iconStartPadding = resources.getDimension(R.dimen.profile_badge_icon_start_padding)
        badge.iconEndPadding = resources.getDimension(R.dimen.profile_badge_icon_end_padding)
        badge.minHeight = resources.getDimensionPixelSize(R.dimen.profile_badge_min_height)
        badge.chipMinHeight = resources.getDimension(R.dimen.profile_badge_min_height)
        badge.updatePadding(top = 0, bottom = 0)
        return badge
    }

    companion object {

        private const val KEY_ACCOUNT_ID = "id"
        private val argbEvaluator = ArgbEvaluator()

        @JvmStatic
        fun newIntent(context: Context, accountId: String): Intent {
            val intent = Intent(context, AccountActivity::class.java)
            intent.putExtra(KEY_ACCOUNT_ID, accountId)
            return intent
        }
    }
}
