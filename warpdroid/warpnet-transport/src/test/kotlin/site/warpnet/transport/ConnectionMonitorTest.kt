/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.transport

import com.squareup.moshi.Moshi
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.atomic.AtomicInteger

class ConnectionMonitorTest {

    private val binding = LinkBinding()
    private val client = WarpnetClient(Moshi.Builder().build(), BindingSigner(binding), binding)
    private val monitor = ConnectionMonitor(
        client = client,
        binding = binding,
        dialAddresses = { listOf("/a") },
        parentScope = CoroutineScope(Dispatchers.IO),
        pollIntervalMs = 10L,
    )

    @After
    fun tearDown() = monitor.shutdown()

    private suspend fun startMonitor() {
        client.initialise(
            WarpnetConfig(
                privKeyHex = "ab",
                pskHex = "cd",
                bootstrapAddrs = listOf("/ip4/1.2.3.4/tcp/1/p2p/B"),
                desktopPeerAddr = "",
                network = "testnet",
            ),
        )
        monitor.start()
    }

    private suspend fun awaitDials(count: Int, timeoutMs: Long) = withTimeout(timeoutMs) {
        while (binding.dials.get() < count) delay(5)
    }

    @Test
    fun `a link that comes up on its own ends the failure and the backoff`() = runBlocking {
        binding.connectResult = "connection failed"
        startMonitor()
        client.state.first { it is ConnectionState.Failed }

        binding.link = "Connected"
        withTimeout(500) { client.state.first { it == ConnectionState.Connected } }
        client.request("/p", "{}")
        delay(1_200) // past the first backoff
        assertEquals(1, binding.dials.get())
    }

    @Test
    fun `a failure stays while the link is down`() = runBlocking {
        binding.connectResult = "connection failed"
        startMonitor()
        client.state.first { it is ConnectionState.Failed }
        client.recoverFromFailure()
        assertTrue(client.state.value is ConnectionState.Failed)
    }

    @Test
    fun `a second start redials without waiting for the backoff`() = runBlocking {
        binding.connectResult = "connection failed"
        startMonitor()
        awaitDials(2, timeoutMs = 3_000)
        monitor.start() // the next backoff is 2 s
        awaitDials(3, timeoutMs = 1_000)
    }

    @Test
    fun `a link lost right after a reconnect is dialled again`() = runBlocking {
        startMonitor()
        awaitDials(2, timeoutMs = 1_000)
    }
}

private class LinkBinding : WarpnetBinding {
    @Volatile var connectResult = ""
    @Volatile var link = "NotConnected"
    val dials = AtomicInteger()

    override fun initialize(
        privKeyHex: String,
        warpNetwork: String,
        pskHex: String,
        bootstrapNodes: String,
    ): String = ""

    override fun connect(addrInfo: String): String {
        dials.incrementAndGet()
        return connectResult
    }

    override fun stream(protocolId: String, data: String): String = "{}"
    override fun peerId(): String = "12D3KooWTestPeer"
    override fun isConnected(): Boolean = link != "NotConnected"
    override fun connectedness(): String = link
    override fun disconnect(): String = ""
    override fun pause() {}
    override fun resume() {}
    override fun shutdown(): String = ""
    override fun sign(body: String): String = "c2ln"
    override fun refreshPeerAddrs(addrs: String): String = ""
}
