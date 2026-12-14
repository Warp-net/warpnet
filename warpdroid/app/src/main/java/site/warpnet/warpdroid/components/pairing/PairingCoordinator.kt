/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.components.pairing

import javax.inject.Inject
import javax.inject.Singleton
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import site.warpnet.transport.ConnectionState
import site.warpnet.transport.DemoBinding
import site.warpnet.transport.Ed25519IdentityStore
import site.warpnet.transport.WarpnetClient
import site.warpnet.transport.WarpnetConfig
import site.warpnet.transport.WarpnetException
import site.warpnet.transport.dto.AuthNodeInfo

/**
 * Runs the full pairing handshake: init → dial → pair → persist.
 *
 * Failure surfaces: [PairingOutcome.TransportError] for dial-time failures
 * (firewall, PSK mismatch, network unreachable) and
 * [PairingOutcome.Rejected] for server-side rejections ("token mismatch",
 * etc.). Identity is only persisted after the server returns exactly
 * `{"code":0,"message":"Accepted"}`.
 */
sealed class PairingOutcome {
    data class Success(val paired: PairedNode) : PairingOutcome()
    data class TransportError(val message: String) : PairingOutcome()
    data class Rejected(val code: Int, val message: String) : PairingOutcome()
    data class PeerIdMismatch(val expected: String, val errorMessage: String) : PairingOutcome()
}

internal fun WarpnetException.ProtocolError.isDurablePairRejection(): Boolean =
    serverMessage.contains("token mismatch", ignoreCase = true) ||
        serverMessage.contains("empty token", ignoreCase = true) ||
        // The node owner unpaired this device, or it already has as many
        // devices as it accepts. Retrying cannot help in either case — the
        // owner has to act in the node's Settings first.
        serverMessage.contains("pairing revoked", ignoreCase = true) ||
        serverMessage.contains("too many aliases", ignoreCase = true)

@Singleton
class PairingCoordinator @Inject constructor(
    private val client: WarpnetClient,
    private val identityStore: Ed25519IdentityStore,
    private val pairedNodeStore: PairedNodeStore,
) {
    suspend fun pair(info: AuthNodeInfo, rawJson: String): PairingOutcome {
        val paired = PairedNode.from(info)
        // Build /p2p/<id>-terminated multiaddrs from NodeInfo.Addresses so the
        // Noise handshake verifies the remote peer ID matches what the QR
        // advertised. If they don't match, the dial fails before we open any
        // stream.
        val candidates = paired.dialCandidates
        val bootstrap = paired.bootstrapAddrs.ifEmpty { candidates }

        // Reading the identity seed touches the Keystore-backed store and
        // expanding it costs real CPU, neither of which belongs on the main
        // thread this runs on. Pairing with a different node draws its own
        // identity; the same node keeps the one it already authorized.
        val privKeyHex = withContext(Dispatchers.IO) {
            identityStore.deriveHex(paired.pinnedPeerId)
        }

        val config = WarpnetConfig(
            privKeyHex = privKeyHex,
            pskHex = paired.psk,
            bootstrapAddrs = bootstrap,
            desktopPeerAddr = candidates.firstOrNull().orEmpty(),
            network = paired.network,
        )

        return try {
            // Drop any prior host so a re-pair with a new PSK doesn't get
            // wedged on the gomobile singleton still holding the old private
            // network key.
            if (client.state.value != ConnectionState.Uninitialised) {
                client.shutdown()
            }
            client.initialise(config)
            client.connect(candidates)
            client.pair(rawJson)
            // EncryptedSharedPreferences open / write touches disk and the
            // KeyStore; hop to IO so a first-ever scan doesn't initialise
            // the lazy prefs on the main thread.
            withContext(Dispatchers.IO) {
                if (paired.network == DemoBinding.NETWORK) pairedNodeStore.keep(paired) else pairedNodeStore.save(paired, rawJson)
            }
            PairingOutcome.Success(paired)
        } catch (e: WarpnetException.ProtocolError) {
            if (e.isDurablePairRejection()) {
                PairingOutcome.Rejected(e.code, e.serverMessage)
            } else {
                PairingOutcome.TransportError(e.serverMessage)
            }
        } catch (e: WarpnetException.TransportFailure) {
            // libp2p verifies peer ID during the Noise handshake; a mismatch
            // surfaces as a transport failure with a "peer id mismatch" hint
            // from go-libp2p. Map it to a dedicated outcome so the UI can show
            // the right error.
            val msg = e.message.orEmpty()
            if (msg.contains("peer id mismatch", ignoreCase = true)) {
                PairingOutcome.PeerIdMismatch(paired.pinnedPeerId, msg)
            } else {
                PairingOutcome.TransportError(msg)
            }
        } catch (e: WarpnetException) {
            PairingOutcome.TransportError(e.message.orEmpty())
        }
    }
}
