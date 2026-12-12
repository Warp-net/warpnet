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

package site.warpnet.warpdroid.ui.tweetcomponents.text

import androidx.compose.material3.MaterialTheme.colorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.LinkInteractionListener
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withLink
import site.warpnet.warpdroid.entity.Emoji
import site.warpnet.warpdroid.entity.Tweet
import site.warpnet.warpdroid.ui.tweetcomponents.text.background.QuotePainter
import site.warpnet.warpdroid.ui.tweetcomponents.text.html.AnnotatedStringHtmlHandler
import site.warpnet.warpdroid.ui.tweetcomponents.text.html.FilteringHtmlHandler
import site.warpnet.warpdroid.ui.tweetcomponents.text.html.KtXmlParser
import site.warpnet.warpdroid.ui.warpdroidColors
import site.warpnet.warpdroid.viewdata.TweetViewData

/**
 * Parses Tweet content into an [AnnotatedString]. Supports custom emojis; hashtags read as plain text.
 * The Text where the parsed content is displayed must have [QuotePainter] and inlineContent for emojis and link icon set.
 */
@OptIn(ExperimentalTextApi::class)
@Composable
fun warpnetHtmlText(
    status: TweetViewData.Concrete,
    onMentionClick: (userid: String) -> Unit,
    onUrlClick: (url: String) -> Unit,
    linkStyles: TextLinkStyles = linkStyles()
): AnnotatedString {
    val actionable = status.actionable
    val quoteColor = warpdroidColors.tertiaryTextColor

    return remember(actionable.content, actionable.quote, linkStyles, quoteColor) {
        val html = htmlToAnnotatedString(
            html = actionable.content,
            removeInlineQuotes = status.quote != null,
            linkStyles = linkStyles,
            quoteColor = quoteColor,
            linkInteractionListener = { link ->
                if (link is LinkAnnotation.Url) {
                    onUrlClick(link.url)
                }
            },
            emojis = actionable.emojis
        )

        html.flatMapAnnotations { annotationRange ->
            val annotation = annotationRange.item
            if (annotation is LinkAnnotation.Url) {
                val linkText = html.text.substring(annotationRange.start, annotationRange.end).trim()
                if (linkText.startsWith("@")) {
                    val mention = actionable.mentions.find { mention -> mention.url == annotation.url }
                    if (mention != null) {
                        return@flatMapAnnotations listOf(
                            AnnotatedString.Range(
                                item = LinkAnnotation.Clickable(
                                    tag = mention.username,
                                    styles = linkStyles,
                                    linkInteractionListener = {
                                        onMentionClick(mention.id)
                                    }
                                ),
                                start = annotationRange.start,
                                end = annotationRange.end
                            )
                        )
                    }
                } else if (linkText.startsWith("#")) {
                    return@flatMapAnnotations emptyList()
                }
            }

            listOf(annotationRange)
        }
    }
}

@Composable
fun List<Tweet.Mention>.toAnnotatedString(
    onMentionClick: (accountId: String) -> Unit,
    linkStyles: TextLinkStyles = linkStyles()
): AnnotatedString {
    return remember(this, linkStyles) {
        buildAnnotatedString {
            forEach { mention ->
                withLink(
                    LinkAnnotation.Clickable(
                        tag = mention.url,
                        styles = linkStyles,
                        linkInteractionListener = {
                            onMentionClick(mention.id)
                        }
                    )
                ) {
                    append("@")
                    append(mention.username)
                }
                append(" ")
            }
        }
    }
}

fun htmlToAnnotatedString(
    html: String,
    removeInlineQuotes: Boolean,
    linkStyles: TextLinkStyles,
    quoteColor: Color,
    linkInteractionListener: LinkInteractionListener? = null,
    emojis: List<Emoji>
): AnnotatedString {
    val builder = AnnotatedString.Builder()
    KtXmlParser(html.iterator()).parse(
        if (removeInlineQuotes) {
            FilteringHtmlHandler(
                AnnotatedStringHtmlHandler(builder, linkStyles, quoteColor, linkInteractionListener, emojis)
            )
        } else {
            AnnotatedStringHtmlHandler(builder, linkStyles, quoteColor, linkInteractionListener, emojis)
        }
    )

    return builder.toAnnotatedString()
}

@Composable
fun linkStyles(): TextLinkStyles {
    val primaryColor = colorScheme.primary

    val activeLinkStyle = SpanStyle(color = primaryColor, background = primaryColor.copy(alpha = 0.25f))
    return TextLinkStyles(
        style = SpanStyle(color = primaryColor),
        focusedStyle = activeLinkStyle,
        hoveredStyle = activeLinkStyle,
        pressedStyle = activeLinkStyle
    )
}
