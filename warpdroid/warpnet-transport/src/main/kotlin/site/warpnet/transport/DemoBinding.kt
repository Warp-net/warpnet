/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.transport

import site.warpnet.transport.dto.AuthNodeInfo

/**
 * Forwards to [node] unless initialised for the [NETWORK] network: then a
 * [DemoNode] answers every request in memory, no libp2p host is started and
 * the device never touches the network. [shutdown] ends the demo and drops
 * everything it held.
 */
class DemoBinding(private val node: WarpnetBinding) : WarpnetBinding {

    @Volatile
    private var demo: DemoNode? = null

    override fun initialize(privKeyHex: String, warpNetwork: String, pskHex: String, bootstrapNodes: String): String {
        if (warpNetwork != NETWORK) return node.initialize(privKeyHex, warpNetwork, pskHex, bootstrapNodes)
        if (demo != null) return "already initialized"
        demo = DemoNode()
        return ""
    }

    override fun connect(addrInfo: String): String = if (demo != null) "" else node.connect(addrInfo)

    override fun stream(protocolId: String, data: String): String =
        demo?.handle(protocolId, data) ?: node.stream(protocolId, data)

    override fun streamBytes(protocolId: String, data: String): ByteArray =
        demo?.handle(protocolId, data)?.toByteArray() ?: node.streamBytes(protocolId, data)

    override fun peerId(): String = if (demo != null) DEVICE_PEER_ID else node.peerId()

    override fun isConnected(): Boolean = demo != null || node.isConnected()

    override fun connectedness(): String = if (demo != null) "Connected" else node.connectedness()

    override fun disconnect(): String = if (demo != null) "" else node.disconnect()

    override fun pause() {
        if (demo == null) node.pause()
    }

    override fun resume() {
        if (demo == null) node.resume()
    }

    override fun shutdown(): String {
        if (demo == null) return node.shutdown()
        demo = null
        return ""
    }

    override fun sign(body: String): String = if (demo != null) DEMO_SIGNATURE else node.sign(body)

    override fun refreshPeerAddrs(addrs: String): String = if (demo != null) "" else node.refreshPeerAddrs(addrs)

    override fun setLogSink(sink: NodeLogSink?) = node.setLogSink(sink)

    override fun setLogSinkMinLevel(level: Int) = node.setLogSinkMinLevel(level)

    companion object {
        const val NETWORK = "demo"

        private const val DEVICE_PEER_ID = "12D3KooWDemoDevice"
        private const val DEMO_SIGNATURE = "ZGVtbw=="

        /** What the pairing QR would carry for the demo node. */
        val authNodeInfo = AuthNodeInfo(
            token = NETWORK,
            psk = "",
            network = NETWORK,
            addresses = listOf("/dns4/demo/tcp/4001"),
            nodeId = DemoNode.NODE_ID,
            userId = DemoNode.OWNER_ID,
        )
    }
}
