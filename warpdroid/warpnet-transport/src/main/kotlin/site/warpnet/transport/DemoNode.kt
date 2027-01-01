/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.transport

import com.squareup.moshi.JsonReader
import com.squareup.moshi.Moshi
import com.squareup.moshi.adapter
import java.time.Instant
import okio.Buffer
import site.warpnet.transport.dto.AddFilterKeywordEvent
import site.warpnet.transport.dto.BlockEvent
import site.warpnet.transport.dto.BookmarkEvent
import site.warpnet.transport.dto.BookmarkItem
import site.warpnet.transport.dto.DeleteChatEvent
import site.warpnet.transport.dto.DeleteFilterEvent
import site.warpnet.transport.dto.DeleteFilterKeywordEvent
import site.warpnet.transport.dto.DeleteMessageEvent
import site.warpnet.transport.dto.DeleteTweetEvent
import site.warpnet.transport.dto.EditTweetEvent
import site.warpnet.transport.dto.FollowersResponse
import site.warpnet.transport.dto.FollowingsResponse
import site.warpnet.transport.dto.GetAllTweetsEvent
import site.warpnet.transport.dto.GetBlocksResponse
import site.warpnet.transport.dto.GetBookmarksResponse
import site.warpnet.transport.dto.GetChatEvent
import site.warpnet.transport.dto.GetChatsResponse
import site.warpnet.transport.dto.GetFilterEvent
import site.warpnet.transport.dto.GetFollowersEvent
import site.warpnet.transport.dto.GetFollowingsEvent
import site.warpnet.transport.dto.GetFiltersResponse
import site.warpnet.transport.dto.GetFollowRequestsResponse
import site.warpnet.transport.dto.GetImageEvent
import site.warpnet.transport.dto.GetImageResponse
import site.warpnet.transport.dto.GetIsFollowingEvent
import site.warpnet.transport.dto.GetMessagesEvent
import site.warpnet.transport.dto.GetMessagesResponse
import site.warpnet.transport.dto.GetNotificationEvent
import site.warpnet.transport.dto.GetNotificationsResponse
import site.warpnet.transport.dto.GetPollEvent
import site.warpnet.transport.dto.GetTrustEvent
import site.warpnet.transport.dto.GetTrustResponse
import site.warpnet.transport.dto.GetTweetEvent
import site.warpnet.transport.dto.GetTweetReactorsEvent
import site.warpnet.transport.dto.GetTweetStatsEvent
import site.warpnet.transport.dto.GetUserEvent
import site.warpnet.transport.dto.GetVideoEvent
import site.warpnet.transport.dto.GetVideoResponse
import site.warpnet.transport.dto.IsFollowerResponse
import site.warpnet.transport.dto.IsFollowingResponse
import site.warpnet.transport.dto.MarkNotificationReadEvent
import site.warpnet.transport.dto.MuteEvent
import site.warpnet.transport.dto.NewChatEvent
import site.warpnet.transport.dto.NewFollowEvent
import site.warpnet.transport.dto.NewMessageEvent
import site.warpnet.transport.dto.NewUnfollowEvent
import site.warpnet.transport.dto.PinTweetEvent
import site.warpnet.transport.dto.PollResultsResponse
import site.warpnet.transport.dto.PollVoteEvent
import site.warpnet.transport.dto.ReactionEvent
import site.warpnet.transport.dto.ReactionsCountResponse
import site.warpnet.transport.dto.SearchUsersEvent
import site.warpnet.transport.dto.SearchVoicesResponse
import site.warpnet.transport.dto.Trust
import site.warpnet.transport.dto.TweetStatsResponse
import site.warpnet.transport.dto.TweetsResponse
import site.warpnet.transport.dto.UnbookmarkEvent
import site.warpnet.transport.dto.UnretweetEvent
import site.warpnet.transport.dto.UpdateFilterKeywordEvent
import site.warpnet.transport.dto.UpdateProfileEvent
import site.warpnet.transport.dto.UploadImageEvent
import site.warpnet.transport.dto.UploadImageResponse
import site.warpnet.transport.dto.UploadVideoEvent
import site.warpnet.transport.dto.UploadVideoResponse
import site.warpnet.transport.dto.UserStatusResponse
import site.warpnet.transport.dto.UsersResponse
import site.warpnet.transport.dto.VoiceStatusResponse
import site.warpnet.transport.dto.VoicesResponse
import site.warpnet.transport.dto.ViewEvent
import site.warpnet.transport.dto.ViewsCountResponse
import site.warpnet.transport.dto.WarpnetChat
import site.warpnet.transport.dto.WarpnetFilter
import site.warpnet.transport.dto.WarpnetFilterKeyword
import site.warpnet.transport.dto.WarpnetMessage
import site.warpnet.transport.dto.WarpnetNotification
import site.warpnet.transport.dto.WarpnetPoll
import site.warpnet.transport.dto.WarpnetTweet
import site.warpnet.transport.dto.WarpnetUser

/**
 * The paired node of the demo mode. It answers the requests the app sends
 * with the same wire shapes a member node uses, from a handful of sample
 * users and tweets held in memory. Nothing is sent anywhere and nothing is
 * stored: the demo starts over with every new [DemoNode].
 */
@OptIn(ExperimentalStdlibApi::class)
internal class DemoNode(private val moshi: Moshi = Moshi.Builder().build()) {

    private var sequence = 0L
    private val users = LinkedHashMap<String, WarpnetUser>()
    private val tweets = LinkedHashMap<String, WarpnetTweet>()
    private val retweets = HashMap<String, LinkedHashMap<String, Long>>()
    private val reactions = HashMap<String, LinkedHashMap<String, String>>()
    private val reacted = ArrayList<BookmarkItem>()
    private val views = HashMap<String, Long>()
    private val follows = LinkedHashSet<Pair<String, String>>()
    private val bookmarks = ArrayList<BookmarkItem>()
    private val chats = LinkedHashMap<String, WarpnetChat>()
    private val messages = HashMap<String, ArrayList<WarpnetMessage>>()
    private val notifications = ArrayList<WarpnetNotification>()
    private val files = HashMap<String, String>()
    private val blocks = LinkedHashSet<String>()
    private val mutes = LinkedHashSet<String>()
    private val filters = LinkedHashMap<String, WarpnetFilter>()
    private val votes = HashMap<String, LinkedHashMap<String, Int>>()

    init {
        seed()
    }

    @Synchronized
    fun handle(protocolId: String, envelope: String): String {
        val body = runCatching {
            (JsonReader.of(Buffer().writeUtf8(envelope)).readJsonValue() as? Map<*, *>)?.get("body")
        }.getOrNull()
        return runCatching { route(protocolId, body) }
            .getOrElse { failure(it.message ?: "bad request") }
    }

    private fun route(protocolId: String, body: Any?): String = when (protocolId) {
        ProtocolIds.PRIVATE_POST_PAIR -> "[]"
        ProtocolIds.PRIVATE_DELETE_DEVICE,
        ProtocolIds.PRIVATE_POST_LOGOUT,
        ProtocolIds.PUBLIC_POST_REPORT,
        ProtocolIds.PRIVATE_POST_SUBSCRIBE_USER,
        ProtocolIds.PRIVATE_POST_UNSUBSCRIBE_USER,
        ProtocolIds.PRIVATE_POST_FOLLOW_REQUEST_AUTHORIZE,
        ProtocolIds.PRIVATE_POST_FOLLOW_REQUEST_REJECT,
        -> ACCEPTED

        ProtocolIds.PUBLIC_GET_USER -> json(user(read<GetUserEvent>(body).userId))
        ProtocolIds.PRIVATE_POST_USER -> json(updateProfile(read(body)))
        ProtocolIds.PRIVATE_GET_USER_STATUS -> {
            val id = read<GetUserEvent>(body).userId
            json(UserStatusResponse(userId = id, isOnline = id in users))
        }
        ProtocolIds.PUBLIC_GET_USERS ->
            json(UsersResponse(users.keys.filter { it != OWNER_ID }.map(::user), END_CURSOR))
        ProtocolIds.PUBLIC_GET_WHOTOFOLLOW -> json(
            UsersResponse(
                users.keys.filter { it != OWNER_ID && (OWNER_ID to it) !in follows }.map(::user),
                END_CURSOR,
            ),
        )
        ProtocolIds.PUBLIC_GET_USERS_SEARCH -> {
            val query = read<SearchUsersEvent>(body).query.trim().removePrefix("@")
            json(
                UsersResponse(
                    users.values.filter { it.username.contains(query, ignoreCase = true) }.map { user(it.id) },
                    END_CURSOR,
                ),
            )
        }
        ProtocolIds.PRIVATE_GET_TRUST -> json(
            GetTrustResponse(read<GetTrustEvent>(body).userIds.associateWith { Trust(isTrusted = true) }),
        )

        ProtocolIds.PUBLIC_POST_FOLLOW -> {
            val ev = read<NewFollowEvent>(body)
            follows += ev.followerId to ev.followeeId
            ACCEPTED
        }
        ProtocolIds.PUBLIC_POST_UNFOLLOW -> {
            val ev = read<NewUnfollowEvent>(body)
            follows -= ev.followerId to ev.followeeId
            ACCEPTED
        }
        ProtocolIds.PUBLIC_POST_IS_FOLLOWING ->
            json(IsFollowingResponse((OWNER_ID to read<GetIsFollowingEvent>(body).userId) in follows))
        ProtocolIds.PUBLIC_POST_IS_FOLLOWER ->
            json(IsFollowerResponse((read<GetIsFollowingEvent>(body).userId to OWNER_ID) in follows))
        ProtocolIds.PUBLIC_GET_FOLLOWERS -> {
            val id = read<GetFollowersEvent>(body).userId
            json(FollowersResponse(follows.filter { it.second == id }.map { it.first }, END_CURSOR, id))
        }
        ProtocolIds.PUBLIC_GET_FOLLOWINGS -> {
            val id = read<GetFollowingsEvent>(body).userId
            json(FollowingsResponse(follows.filter { it.first == id }.map { it.second }, END_CURSOR, id))
        }
        ProtocolIds.PUBLIC_GET_VOICES,
        ProtocolIds.PRIVATE_GET_VOICE_UPDATES,
        -> json(VoicesResponse(voices = emptyList(), cursor = END_CURSOR))
        ProtocolIds.PRIVATE_GET_VOICE_SEARCH -> json(SearchVoicesResponse())
        ProtocolIds.PUBLIC_GET_VOICE_STATUS -> json(VoiceStatusResponse())

        ProtocolIds.PRIVATE_GET_FOLLOW_REQUESTS -> json(GetFollowRequestsResponse(cursor = END_CURSOR))

        ProtocolIds.PRIVATE_GET_TIMELINE -> json(TweetsResponse(homeTimeline(), END_CURSOR))
        ProtocolIds.PUBLIC_GET_TWEETS -> json(TweetsResponse(listTweets(read(body)), END_CURSOR))
        ProtocolIds.PUBLIC_GET_TWEET -> json(tweet(read<GetTweetEvent>(body).tweetId))
        ProtocolIds.PUBLIC_GET_TWEET_STATS -> json(stats(read<GetTweetStatsEvent>(body).tweetId))
        ProtocolIds.PRIVATE_POST_TWEET -> json(postTweet(read(body)))
        ProtocolIds.PRIVATE_POST_TWEET_EDIT -> {
            val ev = read<EditTweetEvent>(body)
            val edited = tweet(ev.tweetId).copy(text = ev.text, updatedAt = now())
            tweets[edited.id] = edited
            json(edited)
        }
        ProtocolIds.PRIVATE_DELETE_TWEET -> {
            val id = read<DeleteTweetEvent>(body).tweetId
            tweets.remove(id)
            retweets.remove(id)
            bookmarks.removeAll { it.tweetId == id }
            ACCEPTED
        }
        ProtocolIds.PUBLIC_POST_PIN -> pin(read(body), true)
        ProtocolIds.PUBLIC_POST_UNPIN -> pin(read(body), false)
        ProtocolIds.PUBLIC_POST_RETWEET -> json(ReactionsCountResponse(retweet(read(body))))
        ProtocolIds.PUBLIC_POST_UNRETWEET -> {
            val ev = read<UnretweetEvent>(body)
            retweets[ev.tweetId]?.remove(ev.retweeterId)
            json(ReactionsCountResponse(retweets[ev.tweetId]?.size?.toLong() ?: 0))
        }
        ProtocolIds.PUBLIC_POST_REACT -> {
            val ev = read<ReactionEvent>(body)
            react(ev.tweetId, ev.ownerId, ev.emoji.ifEmpty { DEFAULT_REACTION })
            json(reactionsCount(ev.tweetId))
        }
        ProtocolIds.PUBLIC_POST_UNREACT -> {
            val ev = read<ReactionEvent>(body)
            reactions[ev.tweetId]?.remove(ev.ownerId)
            reacted.removeAll { it.tweetId == ev.tweetId && it.userId == ev.ownerId }
            json(reactionsCount(ev.tweetId))
        }
        ProtocolIds.PUBLIC_POST_VIEW -> {
            val id = read<ViewEvent>(body).tweetId
            views[id] = (views[id] ?: 0) + 1
            json(ViewsCountResponse(views.getValue(id)))
        }
        ProtocolIds.PUBLIC_GET_TWEET_REACTORS -> json(
            UsersResponse(reactions[read<GetTweetReactorsEvent>(body).tweetId]?.keys.orEmpty().map(::user), END_CURSOR),
        )
        ProtocolIds.PUBLIC_GET_TWEET_RETWEETERS -> json(
            UsersResponse(retweets[read<GetTweetReactorsEvent>(body).tweetId]?.keys.orEmpty().map(::user), END_CURSOR),
        )
        ProtocolIds.PUBLIC_GET_POLL -> {
            val ev = read<GetPollEvent>(body)
            json(poll(ev.tweetId, ev.optionsNum))
        }
        ProtocolIds.PUBLIC_POST_POLL_VOTE -> {
            val ev = read<PollVoteEvent>(body)
            votes.getOrPut(ev.tweetId) { LinkedHashMap() }[ev.ownerId] = ev.option
            json(poll(ev.tweetId, ev.optionsNum))
        }

        ProtocolIds.PRIVATE_POST_BOOKMARK -> {
            val ev = read<BookmarkEvent>(body)
            bookmarks.removeAll { it.tweetId == ev.tweetId }
            bookmarks.add(0, BookmarkItem(ev.userId, ev.tweetId, ev.ownerUserId, now()))
            ACCEPTED
        }
        ProtocolIds.PRIVATE_POST_UNBOOKMARK -> {
            bookmarks.removeAll { it.tweetId == read<UnbookmarkEvent>(body).tweetId }
            ACCEPTED
        }
        ProtocolIds.PRIVATE_GET_BOOKMARKS -> json(GetBookmarksResponse(bookmarks.toList(), END_CURSOR))
        ProtocolIds.PRIVATE_GET_REACTIONS ->
            json(GetBookmarksResponse(reacted.filter { it.userId == OWNER_ID }.asReversed(), END_CURSOR))

        ProtocolIds.PRIVATE_GET_NOTIFICATIONS -> json(
            GetNotificationsResponse(
                notifications.asReversed().toList(),
                END_CURSOR,
                notifications.count { !it.isRead }.toLong(),
            ),
        )
        ProtocolIds.PRIVATE_GET_PUSHES -> json(GetNotificationsResponse(cursor = END_CURSOR))
        ProtocolIds.PRIVATE_GET_NOTIFICATION -> {
            val id = read<GetNotificationEvent>(body).notificationId
            json(notifications.firstOrNull { it.id == id } ?: error("notification not found"))
        }
        ProtocolIds.PRIVATE_POST_NOTIFICATION_READ -> {
            val id = read<MarkNotificationReadEvent>(body).notificationId
            notifications.replaceAll { if (it.id == id) it.copy(isRead = true) else it }
            ACCEPTED
        }
        ProtocolIds.PRIVATE_POST_NOTIFICATIONS_READ -> {
            notifications.replaceAll { it.copy(isRead = true) }
            ACCEPTED
        }

        ProtocolIds.PRIVATE_POST_SETTINGS_BLOCK -> toggle(blocks, read<BlockEvent>(body).blockeeId, true)
        ProtocolIds.PRIVATE_POST_SETTINGS_UNBLOCK -> toggle(blocks, read<BlockEvent>(body).blockeeId, false)
        ProtocolIds.PRIVATE_GET_SETTINGS_BLOCKS -> json(GetBlocksResponse(blocks.toList(), END_CURSOR))
        ProtocolIds.PRIVATE_POST_SETTINGS_MUTE -> toggle(mutes, read<MuteEvent>(body).muteeId, true)
        ProtocolIds.PRIVATE_POST_SETTINGS_UNMUTE -> toggle(mutes, read<MuteEvent>(body).muteeId, false)
        ProtocolIds.PRIVATE_GET_SETTINGS_MUTES -> json(GetBlocksResponse(mutes.toList(), END_CURSOR))
        ProtocolIds.PRIVATE_GET_SETTINGS_GATEWAY -> "{}"

        ProtocolIds.PRIVATE_GET_SETTINGS_FILTERS -> json(GetFiltersResponse(filters.values.toList(), END_CURSOR))
        ProtocolIds.PRIVATE_GET_SETTINGS_FILTER ->
            json(filters[read<GetFilterEvent>(body).filterId] ?: error("filter not found"))
        ProtocolIds.PRIVATE_POST_SETTINGS_FILTER,
        ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_UPDATE,
        -> json(saveFilter(read(body)))
        ProtocolIds.PRIVATE_DELETE_SETTINGS_FILTER -> {
            filters.remove(read<DeleteFilterEvent>(body).filterId)
            ACCEPTED
        }
        ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD -> {
            val ev = read<AddFilterKeywordEvent>(body)
            val filter = filters[ev.filterId] ?: error("filter not found")
            val keyword = WarpnetFilterKeyword(newId(), ev.keyword, ev.wholeWord)
            filters[filter.id] = filter.copy(keywords = filter.keywords + keyword)
            json(keyword)
        }
        ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE -> {
            val ev = read<UpdateFilterKeywordEvent>(body)
            val keyword = WarpnetFilterKeyword(ev.keywordId, ev.keyword, ev.wholeWord)
            filters.replaceAll { _, f ->
                f.copy(keywords = f.keywords.map { if (it.id == ev.keywordId) keyword else it })
            }
            json(keyword)
        }
        ProtocolIds.PRIVATE_DELETE_SETTINGS_FILTER_KEYWORD -> {
            val id = read<DeleteFilterKeywordEvent>(body).keywordId
            filters.replaceAll { _, f -> f.copy(keywords = f.keywords.filterNot { it.id == id }) }
            ACCEPTED
        }

        ProtocolIds.PUBLIC_POST_CHAT -> json(openChat(read<NewChatEvent>(body).otherUserId))
        ProtocolIds.PRIVATE_GET_CHATS ->
            json(GetChatsResponse(chats.values.sortedByDescending { it.updatedAt }, END_CURSOR))
        ProtocolIds.PRIVATE_GET_CHAT -> json(chats[read<GetChatEvent>(body).chatId] ?: error("chat not found"))
        ProtocolIds.PRIVATE_DELETE_CHAT -> {
            val id = read<DeleteChatEvent>(body).chatId
            chats.remove(id)
            messages.remove(id)
            ACCEPTED
        }
        ProtocolIds.PRIVATE_GET_MESSAGES -> {
            val id = read<GetMessagesEvent>(body).chatId
            json(GetMessagesResponse(id, END_CURSOR, messages[id].orEmpty().asReversed()))
        }
        ProtocolIds.PUBLIC_POST_MESSAGE -> json(sendMessage(read(body)))
        ProtocolIds.PRIVATE_DELETE_MESSAGE -> {
            val ev = read<DeleteMessageEvent>(body)
            messages[ev.chatId]?.removeAll { it.id == ev.id }
            ACCEPTED
        }

        ProtocolIds.PRIVATE_POST_UPLOAD_IMAGE,
        ProtocolIds.PRIVATE_POST_UPLOAD_CHAT_IMAGE,
        -> {
            val ev = read<UploadImageEvent>(body)
            val keys = listOf(ev.image1, ev.image2, ev.image3, ev.image4).map { if (it.isEmpty()) "" else store(it, "image/jpeg") }
            json(UploadImageResponse(keys[0], keys[1], keys[2], keys[3]))
        }
        ProtocolIds.PRIVATE_POST_UPLOAD_VIDEO,
        ProtocolIds.PRIVATE_POST_UPLOAD_CHAT_VIDEO,
        -> json(UploadVideoResponse(store(read<UploadVideoEvent>(body).video, "video/mp4")))
        ProtocolIds.PUBLIC_GET_IMAGE,
        ProtocolIds.PUBLIC_GET_CHAT_IMAGE,
        -> json(GetImageResponse(files[read<GetImageEvent>(body).key].orEmpty()))
        ProtocolIds.PUBLIC_GET_VIDEO,
        ProtocolIds.PUBLIC_GET_CHAT_VIDEO,
        -> {
            val file = files[read<GetVideoEvent>(body).key].orEmpty()
            json(GetVideoResponse(file, file.length.toLong()))
        }

        else -> failure("not available in the demo")
    }

    private fun user(id: String): WarpnetUser {
        val user = users[id] ?: error("user not found")
        return user.copy(
            followersCount = follows.count { it.second == id }.toLong(),
            followingsCount = follows.count { it.first == id }.toLong(),
            tweetsCount = tweets.values.count { it.userId == id && it.parentId.isNullOrEmpty() }.toLong(),
        )
    }

    private fun updateProfile(ev: UpdateProfileEvent): WarpnetUser {
        val owner = users.getValue(OWNER_ID)
        users[OWNER_ID] = owner.copy(
            username = ev.username?.takeIf { it.isNotBlank() } ?: owner.username,
            bio = ev.bio ?: owner.bio,
            avatarKey = ev.avatarKey ?: owner.avatarKey,
            backgroundImageKey = ev.backgroundImageKey ?: owner.backgroundImageKey,
            website = ev.website ?: owner.website,
            birthdate = ev.birthdate ?: owner.birthdate,
            metadata = ev.metadata ?: owner.metadata,
            updatedAt = now(),
        )
        return users.getValue(OWNER_ID)
    }

    private fun tweet(id: String): WarpnetTweet = tweets[id.removePrefix(RETWEET_PREFIX)] ?: error("tweet not found")

    private fun homeTimeline(): List<WarpnetTweet> {
        val authors = follows.filter { it.first == OWNER_ID }.map { it.second }.toSet() + OWNER_ID
        val own = tweets.values
            .filter { it.userId in authors && it.parentId.isNullOrEmpty() }
            .map { it to millis(it.createdAt) }
        val shared = retweets.flatMap { (id, by) ->
            by.filterKeys { it in authors }.mapNotNull { (user, at) -> tweets[id]?.copy(retweetedBy = user)?.to(at) }
        }
        return (own + shared).sortedByDescending { it.second }.map { it.first }
    }

    private fun listTweets(ev: GetAllTweetsEvent): List<WarpnetTweet> {
        val parent = ev.parentId.ifEmpty { ev.rootId }.removePrefix(RETWEET_PREFIX)
        if (parent.isNotEmpty()) {
            return tweets.values.filter { it.parentId == parent }.sortedBy { millis(it.createdAt) }
        }
        val own = tweets.values
            .filter { it.userId == ev.userId && it.parentId.isNullOrEmpty() }
            .map { it to millis(it.createdAt) }
        val shared = retweets.mapNotNull { (id, by) -> by[ev.userId]?.let { at -> tweets[id]?.copy(retweetedBy = ev.userId)?.to(at) } }
        return (own + shared).sortedByDescending { it.second }.map { it.first }
    }

    private fun stats(id: String): TweetStatsResponse {
        val tweetId = id.removePrefix(RETWEET_PREFIX)
        val count = reactionsCount(tweetId)
        return TweetStatsResponse(
            tweetId = tweetId,
            retweetsCount = retweets[tweetId]?.size?.toLong() ?: 0,
            reactionsCount = count.reactionsCount,
            repliesCount = tweets.values.count { it.parentId == tweetId }.toLong(),
            viewsCount = views[tweetId] ?: 0,
            reactions = count.reactions,
            myReaction = reactions[tweetId]?.get(OWNER_ID).orEmpty(),
        )
    }

    private fun reactionsCount(tweetId: String): ReactionsCountResponse {
        val byUser = reactions[tweetId].orEmpty()
        return ReactionsCountResponse(byUser.size.toLong(), byUser.values.groupingBy { it }.eachCount().mapValues { it.value.toLong() })
    }

    private fun postTweet(draft: WarpnetTweet): WarpnetTweet {
        val parent = draft.parentId?.takeIf { it.isNotEmpty() }?.let(::tweet)
        val created = draft.copy(
            id = newId(),
            createdAt = now(),
            userId = OWNER_ID,
            username = users.getValue(OWNER_ID).username,
            rootId = parent?.let { it.rootId.ifEmpty { it.id } }.orEmpty(),
            parentUserId = parent?.userId,
        )
        tweets[created.id] = created
        return created
    }

    private fun retweet(payload: WarpnetTweet): Long {
        val source = tweet(payload.quotedTweetId?.takeIf { it.isNotEmpty() } ?: payload.id)
        val retweeter = payload.retweetedBy.orEmpty().ifEmpty { OWNER_ID }
        if (payload.quotedTweetId.isNullOrEmpty()) {
            retweets.getOrPut(source.id) { LinkedHashMap() }[retweeter] = System.currentTimeMillis()
        } else {
            val quote = WarpnetTweet(
                id = newId(),
                createdAt = now(),
                text = payload.text,
                userId = retweeter,
                username = users[retweeter]?.username.orEmpty(),
                quotedTweetId = source.id,
                quotedUserId = source.userId,
            )
            tweets[quote.id] = quote
        }
        return retweets[source.id]?.size?.toLong() ?: 0
    }

    private fun react(tweetId: String, userId: String, emoji: String) {
        val tweet = tweet(tweetId)
        reactions.getOrPut(tweet.id) { LinkedHashMap() }[userId] = emoji
        reacted.removeAll { it.tweetId == tweet.id && it.userId == userId }
        reacted += BookmarkItem(userId, tweet.id, tweet.userId, now())
    }

    private fun pin(ev: PinTweetEvent, pinned: Boolean): String {
        val tweet = tweet(ev.tweetId)
        tweets[tweet.id] = tweet.copy(pinned = pinned)
        return ACCEPTED
    }

    private fun poll(tweetId: String, optionsNum: Int): PollResultsResponse {
        val cast = votes[tweetId].orEmpty()
        val counts = List(optionsNum) { option -> cast.values.count { it == option }.toLong() }
        return PollResultsResponse(tweetId, counts, cast.size.toLong(), cast[OWNER_ID])
    }

    private fun toggle(ids: MutableSet<String>, id: String, add: Boolean): String {
        if (add) ids += id else ids -= id
        return ACCEPTED
    }

    private fun saveFilter(filter: WarpnetFilter): WarpnetFilter {
        val saved = filter.copy(
            id = filter.id.ifEmpty { newId() },
            userId = OWNER_ID,
            keywords = filter.keywords.map { it.copy(id = it.id.ifEmpty { newId() }) },
        )
        filters[saved.id] = saved
        return saved
    }

    private fun openChat(otherUserId: String): WarpnetChat {
        chats.values.firstOrNull { it.otherUserId == otherUserId }?.let { return it }
        val at = now()
        val chat = WarpnetChat(newId(), OWNER_ID, otherUserId, "", at, at)
        chats[chat.id] = chat
        return chat
    }

    private fun sendMessage(ev: NewMessageEvent): WarpnetMessage {
        val chat = chats[ev.chatId] ?: error("chat not found")
        val sent = WarpnetMessage(
            id = newId(),
            chatId = chat.id,
            senderId = OWNER_ID,
            receiverId = chat.otherUserId,
            text = ev.text,
            createdAt = now(),
            status = "delivered",
            imageKeys = ev.imageKeys,
            videoKey = ev.videoKey,
        )
        val reply = sent.copy(
            id = newId(),
            senderId = chat.otherUserId,
            receiverId = OWNER_ID,
            text = "Got it! In the demo every message stays on your phone.",
            createdAt = now(),
            imageKeys = null,
            videoKey = null,
        )
        messages.getOrPut(chat.id) { ArrayList() }.apply {
            add(sent)
            add(reply)
        }
        chats[chat.id] = chat.copy(lastMessage = reply.text, updatedAt = reply.createdAt)
        return sent
    }

    private fun store(file: String, mime: String): String {
        val key = newId()
        files[key] = if (file.contains(',')) file else "$mime,$file"
        return key
    }

    private fun seed() {
        val start = System.currentTimeMillis()
        fun ago(minutes: Long) = start - minutes * 60_000

        addUser(OWNER_ID, "demo", "Trying Warpnet in the demo mode. Nothing here leaves this phone.", NODE_ID, ago(600))
        val alice = addUser(newId(ago(590)), "alice", "Peer-to-peer enthusiast. Ask me anything about Warpnet.", "${NODE_ID}A", ago(590))
        val bob = addUser(newId(ago(580)), "bob", "Runs his node on a Raspberry Pi.", "${NODE_ID}B", ago(580))
        val carol = addUser(newId(ago(570)), "carol", "Photos, trains and long walks.", "${NODE_ID}C", ago(570))

        follows += OWNER_ID to alice
        follows += OWNER_ID to bob
        follows += alice to OWNER_ID
        follows += bob to alice
        follows += carol to alice
        follows += carol to bob

        val welcome = addTweet(alice, "Welcome to Warpnet! Every account here is a node its owner runs. No servers, no ads, no algorithm deciding what you see.", ago(300))
        val pi = addTweet(bob, "My node has been running on a Raspberry Pi for a month now. It barely gets warm.", ago(240))
        addTweet(carol, "Tip: follow people to fill your home feed. Try following me!", ago(180))
        val hello = addTweet(OWNER_ID, "Hello from the demo! This is my first tweet.", ago(120))
        val reply = addTweet(alice, "Welcome aboard! 👋", ago(60), parent = tweets.getValue(hello))
        addTweet(bob, "Where does your node live?", ago(30), poll = WarpnetPoll(listOf("Laptop", "Desktop", "Raspberry Pi"), Instant.ofEpochMilli(start + 86_400_000).toString()))

        retweets[welcome] = linkedMapOf(bob to ago(200))
        reactions[welcome] = linkedMapOf(OWNER_ID to DEFAULT_REACTION, bob to "🔥")
        reacted += BookmarkItem(OWNER_ID, welcome, alice, Instant.ofEpochMilli(ago(290)).toString())
        reactions[pi] = linkedMapOf(alice to DEFAULT_REACTION)
        reactions[hello] = linkedMapOf(bob to DEFAULT_REACTION, alice to "🎉")
        views[welcome] = 42
        views[pi] = 17
        views[hello] = 3

        addNotification("follow", alice, null, ago(590))
        addNotification("reaction", bob, hello, ago(90))
        addNotification("reply", alice, reply, ago(60))

        val chat = WarpnetChat(newId(ago(50)), OWNER_ID, alice, "", Instant.ofEpochMilli(ago(50)).toString(), "")
        val greeting = WarpnetMessage(
            id = newId(ago(50)),
            chatId = chat.id,
            senderId = alice,
            receiverId = OWNER_ID,
            text = "Hi! Send me a message, in the demo I answer right away.",
            createdAt = chat.createdAt,
            status = "delivered",
        )
        chats[chat.id] = chat.copy(lastMessage = greeting.text, updatedAt = greeting.createdAt)
        messages[chat.id] = arrayListOf(greeting)
    }

    private fun addUser(id: String, username: String, bio: String, nodeId: String, at: Long): String {
        users[id] = WarpnetUser(
            id = id,
            username = username,
            bio = bio,
            createdAt = Instant.ofEpochMilli(at).toString(),
            nodeId = nodeId,
        )
        return id
    }

    private fun addTweet(userId: String, text: String, at: Long, parent: WarpnetTweet? = null, poll: WarpnetPoll? = null): String {
        val tweet = WarpnetTweet(
            id = newId(at),
            createdAt = Instant.ofEpochMilli(at).toString(),
            text = text,
            userId = userId,
            username = users.getValue(userId).username,
            parentId = parent?.id,
            parentUserId = parent?.userId,
            rootId = parent?.let { it.rootId.ifEmpty { it.id } }.orEmpty(),
            poll = poll,
        )
        tweets[tweet.id] = tweet
        return tweet.id
    }

    private fun addNotification(type: String, actorId: String, tweetId: String?, at: Long) {
        notifications += WarpnetNotification(
            id = newId(at),
            createdAt = Instant.ofEpochMilli(at).toString(),
            type = type,
            userId = OWNER_ID,
            actorId = actorId,
            tweetId = tweetId,
        )
    }

    // Sortable like the node's ULIDs: 10 characters of time, then a counter.
    private fun newId(at: Long = System.currentTimeMillis()): String {
        sequence++
        return encode(at, 10) + encode(sequence, 16)
    }

    private fun encode(value: Long, length: Int): String {
        val out = CharArray(length)
        var rest = value
        for (i in length - 1 downTo 0) {
            out[i] = CROCKFORD[(rest and 31).toInt()]
            rest = rest ushr 5
        }
        return String(out)
    }

    private fun now(): String = Instant.now().toString()

    private fun millis(at: String?): Long = at?.let { runCatching { Instant.parse(it).toEpochMilli() }.getOrNull() } ?: 0

    private inline fun <reified T> read(body: Any?): T =
        moshi.adapter<T>().fromJsonValue(body) ?: error("empty request")

    private inline fun <reified T> json(value: T): String = moshi.adapter<T>().toJson(value)

    private fun failure(message: String): String =
        """{"code":$FAILURE_CODE,"message":${moshi.adapter<String>().toJson(message)}}"""

    companion object {
        const val OWNER_ID = "01KDEM0000000000000000000A"
        const val NODE_ID = "12D3KooWDemoNode"

        private const val ACCEPTED = """{"code":0,"message":"Accepted"}"""
        private const val FAILURE_CODE = 500
        private const val END_CURSOR = "end"
        private const val RETWEET_PREFIX = "RT:"
        private const val DEFAULT_REACTION = "❤️"
        private const val CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    }
}
