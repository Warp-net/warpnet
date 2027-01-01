/* Copyright 2025 Warpdroid Contributors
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

package site.warpnet.warpdroid.ui.tweetcomponents

import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import site.warpnet.warpdroid.R
import site.warpnet.warpdroid.components.voices.AttachedVoices
import site.warpnet.warpdroid.interfaces.TweetActionListener
import site.warpnet.warpdroid.ui.WarpdroidButtonSize
import site.warpnet.warpdroid.ui.WarpdroidOutlinedButton
import site.warpnet.warpdroid.ui.WarpdroidTextButton
import site.warpnet.warpdroid.ui.preferences.LocalAccount
import site.warpnet.warpdroid.ui.preferences.LocalPreferences
import site.warpnet.warpdroid.ui.tweetcomponents.text.emojify
import site.warpnet.warpdroid.ui.tweetcomponents.text.warpnetHtmlText
import site.warpnet.warpdroid.ui.tweetcomponents.text.toAnnotatedString
import site.warpnet.warpdroid.ui.tweetcomponents.text.toInlineContent
import site.warpnet.warpdroid.ui.warpdroidColors
import site.warpnet.warpdroid.viewdata.TweetViewData

/** Opens what the node already sent: nothing is requested, links stay plain text. */
@Composable
private fun HiddenText(text: String) {
    var isShown by remember(text) { mutableStateOf(false) }

    WarpdroidOutlinedButton(
        text = stringResource(
            if (isShown) R.string.post_content_warning_show_less else R.string.post_content_warning_show_more
        ),
        onClick = { isShown = !isShown },
        size = WarpdroidButtonSize.Small,
        modifier = Modifier
            .widthIn(min = 150.dp)
            .padding(top = 6.dp)
    )
    if (isShown) {
        Text(
            text = text,
            color = warpdroidColors.primaryTextColor,
            style = LocalPreferences.current.statusTextStyles.medium,
            modifier = Modifier.padding(top = 6.dp)
        )
    }
}

@Composable
fun ColumnScope.TweetContent(
    statusViewData: TweetViewData.Concrete,
    listener: TweetActionListener
) {
    val status = statusViewData.actionable

    val notice = when {
        status.hiddenReason == null -> null
        status.hiddenReason.isEmpty() -> stringResource(R.string.tweet_hidden_by_moderators)
        else -> stringResource(R.string.tweet_hidden_by_moderators_reason, status.hiddenReason)
    } ?: if (status.sponsoredTeaser) stringResource(R.string.tweet_sponsored_teaser) else null
    if (notice != null) {
        Text(
            text = notice,
            color = warpdroidColors.tertiaryTextColor,
            style = LocalPreferences.current.statusTextStyles.medium,
            modifier = Modifier.padding(top = 6.dp)
        )
        if (status.hiddenText.isNotEmpty()) {
            HiddenText(status.hiddenText)
        }
        return
    }

    var isExpanded by remember(statusViewData.isExpanded) { mutableStateOf(statusViewData.isExpanded) }

    val content = if (isExpanded || status.spoilerText.isEmpty()) {
        warpnetHtmlText(
            status = statusViewData,
            onMentionClick = { accountId -> listener.onViewAccount(accountId) },
            onUrlClick = { url -> listener.onViewUrl(url) }
        )
    } else {
        status.mentions.toAnnotatedString(
            onMentionClick = { accountId -> listener.onViewAccount(accountId) }
        )
    }

    if (status.spoilerText.isNotEmpty()) {
        val spoilerText = status.spoilerText
        val spoilerDescription = stringResource(R.string.description_post_cw, spoilerText)
        val contentHiddenDescription = stringResource(R.string.content_hidden_description)
        Text(
            text = spoilerText.emojify(status.emojis),
            color = warpdroidColors.primaryTextColor,
            style = LocalPreferences.current.statusTextStyles.medium,
            inlineContent = status.emojis.toInlineContent(),
            modifier = Modifier
                .padding(top = 6.dp)
                .semantics {
                    contentDescription = spoilerDescription
                }
        )
        WarpdroidOutlinedButton(
            text = if (isExpanded) {
                stringResource(R.string.post_content_warning_show_less)
            } else {
                stringResource(R.string.post_content_warning_show_more)
            },
            onClick = {
                isExpanded = !isExpanded
                listener.onExpandedChange(statusViewData, isExpanded)
            },
            size = WarpdroidButtonSize.Small,
            modifier = Modifier
                .widthIn(min = 150.dp)
                .padding(top = 6.dp)
                .clearAndSetSemantics {
                    if (!isExpanded) {
                        contentDescription = contentHiddenDescription
                    }
                }
        )
    }

    var isCollapsed by remember(statusViewData.isCollapsed) { mutableStateOf(statusViewData.isCollapsed) }

    TweetText(
        content = content,
        status = statusViewData,
        isCollapsed = isCollapsed,
        isExpanded = isExpanded,
        textColor = warpdroidColors.primaryTextColor,
        onContentCollapsedChange = {
            isCollapsed = !isCollapsed
            listener.onContentCollapsedChange(statusViewData, isCollapsed)
        },
        modifier = Modifier
            .padding(top = 6.dp)
            .fillMaxWidth()
    )

    MediaAttachments(
        attachments = statusViewData.attachments,
        onOpenAttachment = { index -> listener.onViewMedia(statusViewData, index) },
        onMediaHiddenChanged = { listener.onContentHiddenChange(statusViewData, !statusViewData.isShowingContent) },
        sensitive = status.sensitive,
        isStatusExpanded = status.spoilerText.isEmpty() || isExpanded,
        showMedia = statusViewData.isShowingContent,
        downloadPreviews = LocalAccount.current?.mediaPreviewEnabled ?: true,
        showBlurhash = LocalPreferences.current.useBlurhash,
        filter = statusViewData.filter,
        modifier = Modifier.padding(top = 6.dp)
    )

    AttachedVoices(
        voices = status.voices,
        listId = "tweet-${status.id}",
        modifier = Modifier.padding(top = 6.dp)
    )

    PollCard(
        statusViewData = statusViewData,
        onVote = { option -> listener.onVoteInPoll(statusViewData, option) },
        modifier = Modifier.padding(top = 6.dp)
    )

    Quote(
        statusViewData = statusViewData,
        isExpanded = isExpanded,
        listener = listener,
        modifier = Modifier.padding(top = 6.dp)
    )

    LinkPreviewCard(
        statusViewData = statusViewData,
        isExpanded = isExpanded,
        listener = listener
    )
}
