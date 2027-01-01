/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.transport

import com.squareup.moshi.Moshi
import com.squareup.moshi.adapter
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import site.warpnet.transport.dto.GetAllTweetsEvent
import site.warpnet.transport.dto.GetChatsResponse
import site.warpnet.transport.dto.GetMessagesEvent
import site.warpnet.transport.dto.GetMessagesResponse
import site.warpnet.transport.dto.GetTweetStatsEvent
import site.warpnet.transport.dto.GetUserEvent
import site.warpnet.transport.dto.GetVoicesEvent
import site.warpnet.transport.dto.NewMessageEvent
import site.warpnet.transport.dto.ReactionEvent
import site.warpnet.transport.dto.TweetStatsResponse
import site.warpnet.transport.dto.TweetsResponse
import site.warpnet.transport.dto.VoicesResponse
import site.warpnet.transport.dto.WarpnetTweet
import site.warpnet.transport.dto.WarpnetUser

@OptIn(ExperimentalStdlibApi::class)
class DemoBindingTest {

    private val moshi = Moshi.Builder().build()
    private val owner = DemoNode.OWNER_ID

    private class NodeBinding : WarpnetBinding {
        val calls = mutableListOf<String>()
        override fun initialize(privKeyHex: String, warpNetwork: String, pskHex: String, bootstrapNodes: String) = "".also { calls += "initialize" }
        override fun connect(addrInfo: String) = "".also { calls += "connect" }
        override fun stream(protocolId: String, data: String) = "{}".also { calls += "stream" }
        override fun peerId() = "node-peer"
        override fun isConnected() = true
        override fun disconnect() = ""
        override fun pause() {}
        override fun resume() {}
        override fun shutdown() = "".also { calls += "shutdown" }
        override fun sign(body: String) = "c2ln"
        override fun refreshPeerAddrs(addrs: String) = ""
    }

    private suspend fun demoClient(binding: DemoBinding): WarpnetClient {
        val client = WarpnetClient(moshi, BindingSigner(binding), binding)
        val info = DemoBinding.authNodeInfo
        val candidates = dialAddrs(info.addresses, info.nodeId)
        client.initialise(WarpnetConfig("", "", candidates, candidates.first(), info.network))
        client.connect(candidates)
        client.pair("{}")
        return client
    }

    @Test
    fun `the demo answers from memory and never reaches the node`() = runBlocking {
        val node = NodeBinding()
        val client = demoClient(DemoBinding(node))

        val me = moshi.adapter<WarpnetUser>().fromJson(
            client.request(ProtocolIds.PUBLIC_GET_USER, moshi.adapter<GetUserEvent>().toJson(GetUserEvent(owner))),
        )!!
        val home = moshi.adapter<TweetsResponse>().fromJson(
            client.request(ProtocolIds.PRIVATE_GET_TIMELINE, moshi.adapter<GetAllTweetsEvent>().toJson(GetAllTweetsEvent(userId = owner))),
        )!!

        assertEquals("demo", me.username)
        assertEquals(2L, me.followingsCount)
        assertTrue(home.tweets.isNotEmpty())
        assertEquals("end", home.cursor)
        assertTrue(node.calls.isEmpty())
    }

    @Test
    fun `a posted tweet tops the home feed and keeps the reaction`() = runBlocking {
        val client = demoClient(DemoBinding(NodeBinding()))
        val draft = WarpnetTweet(id = "", text = "offline hello", userId = owner, username = "demo")

        val posted = moshi.adapter<WarpnetTweet>().fromJson(
            client.request(ProtocolIds.PRIVATE_POST_TWEET, moshi.adapter<WarpnetTweet>().toJson(draft)),
        )!!
        client.request(
            ProtocolIds.PUBLIC_POST_REACT,
            moshi.adapter<ReactionEvent>().toJson(ReactionEvent(posted.id, owner, owner)),
        )
        val home = moshi.adapter<TweetsResponse>().fromJson(
            client.request(ProtocolIds.PRIVATE_GET_TIMELINE, moshi.adapter<GetAllTweetsEvent>().toJson(GetAllTweetsEvent(userId = owner))),
        )!!
        val stats = moshi.adapter<TweetStatsResponse>().fromJson(
            client.request(ProtocolIds.PUBLIC_GET_TWEET_STATS, moshi.adapter<GetTweetStatsEvent>().toJson(GetTweetStatsEvent(posted.id, owner))),
        )!!

        assertTrue(posted.id.isNotEmpty())
        assertEquals(posted.id, home.tweets.first().id)
        assertEquals("❤️", stats.myReaction)
        assertEquals(1L, stats.reactionsCount)
    }

    @Test
    fun `a message gets an answer`() = runBlocking {
        val client = demoClient(DemoBinding(NodeBinding()))
        val chat = moshi.adapter<GetChatsResponse>().fromJson(client.request(ProtocolIds.PRIVATE_GET_CHATS, """{"user_id":"$owner"}"""))!!.chats.first()

        client.request(
            ProtocolIds.PUBLIC_POST_MESSAGE,
            moshi.adapter<NewMessageEvent>().toJson(NewMessageEvent(chat.id, owner, chat.otherUserId, "hi")),
        )
        val page = moshi.adapter<GetMessagesResponse>().fromJson(
            client.request(ProtocolIds.PRIVATE_GET_MESSAGES, moshi.adapter<GetMessagesEvent>().toJson(GetMessagesEvent(owner, chat.id))),
        )!!

        assertEquals(3, page.messages.size)
        assertTrue(page.messages.any { it.senderId == owner && it.text == "hi" })
    }

    @Test
    fun `a route the demo does not know is a node error`() = runBlocking {
        val client = demoClient(DemoBinding(NodeBinding()))

        val failure = runCatching { client.request("/private/get/admin/stats/0.0.0", "{}") }.exceptionOrNull()

        assertTrue(failure is WarpnetException.ProtocolError)
    }

    @Test
    fun `shutdown ends the demo and starts the next one over`() = runBlocking {
        val node = NodeBinding()
        val binding = DemoBinding(node)
        val draft = moshi.adapter<WarpnetTweet>().toJson(WarpnetTweet(id = "", text = "gone", userId = owner, username = "demo"))
        demoClient(binding).apply {
            request(ProtocolIds.PRIVATE_POST_TWEET, draft)
            shutdown()
        }

        val mine = moshi.adapter<TweetsResponse>().fromJson(
            demoClient(binding).request(ProtocolIds.PUBLIC_GET_TWEETS, moshi.adapter<GetAllTweetsEvent>().toJson(GetAllTweetsEvent(userId = owner))),
        )!!

        assertFalse(mine.tweets.any { it.text == "gone" })
        assertTrue(node.calls.isEmpty())
    }

    @Test
    fun `the demo shows an empty voices tab`() = runBlocking {
        val node = NodeBinding()
        val client = demoClient(DemoBinding(node))

        val voices = moshi.adapter<VoicesResponse>().fromJson(
            client.request(ProtocolIds.PUBLIC_GET_VOICES, moshi.adapter<GetVoicesEvent>().toJson(GetVoicesEvent(owner, 50, "0"))),
        )!!

        assertTrue(voices.voices.orEmpty().isEmpty())
        assertEquals(0, voices.total)
        assertTrue(node.calls.isEmpty())
    }

    @Test
    fun `any other network goes to the node`() {
        val node = NodeBinding()
        val binding = DemoBinding(node)

        binding.initialize("ab", "testnet", "cd", "/b")
        binding.stream(ProtocolIds.PUBLIC_GET_USER, "{}")

        assertEquals(listOf("initialize", "stream"), node.calls)
        assertEquals("node-peer", binding.peerId())
    }
}
