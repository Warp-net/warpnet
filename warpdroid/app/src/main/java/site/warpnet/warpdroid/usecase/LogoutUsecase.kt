package site.warpnet.warpdroid.usecase

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import site.warpnet.transport.DemoBinding
import site.warpnet.transport.WarpnetClient
import site.warpnet.warpdroid.components.pairing.PairedNodeStore
import site.warpnet.warpdroid.components.systemnotifications.NotificationHelper
import site.warpnet.warpdroid.db.entity.AccountEntity
import site.warpnet.warpdroid.di.ApplicationScope
import site.warpnet.warpdroid.util.ShareShortcutHelper
import site.warpnet.warpdroid.warpnet.WarpnetRepository
import javax.inject.Inject

class LogoutUsecase @Inject constructor(
    private val shareShortcutHelper: ShareShortcutHelper,
    private val notificationHelper: NotificationHelper,
    private val pairedNodeStore: PairedNodeStore,
    private val client: WarpnetClient,
    private val repository: WarpnetRepository,
    @ApplicationScope private val scope: CoroutineScope,
) {

    /**
     * Logs the current account out and drops the pairing with it: the stored
     * QR payload goes, and so does the libp2p host built from it. Warpnet has
     * no server-side token to revoke — leaving the material on disk would
     * have logout restart straight back into the same paired session. The
     * node is asked to forget this device's peer id first; that is best
     * effort, so a node that can't be reached never blocks the logout.
     *
     * Single-account model, so there's no other account to fall back to —
     * the caller is expected to restart [MainActivity], which finds no
     * pairing and lands on the QR scanner.
     */
    suspend fun logout(account: AccountEntity) {
        notificationHelper.clearNotificationsForAccount(account)
        notificationHelper.disableNotificationsForAccount(account)
        shareShortcutHelper.removeShortcut(account)

        val unpair = scope.async { runCatching { repository.unpairThisDevice() } }
        withTimeoutOrNull(UNPAIR_TIMEOUT_MS) { unpair.await() }

        withContext(Dispatchers.IO) {
            if (pairedNodeStore.load()?.network == DemoBinding.NETWORK) pairedNodeStore.keep(null) else pairedNodeStore.clear()
        }
        client.shutdown()
    }

    private companion object {
        const val UNPAIR_TIMEOUT_MS = 3_000L
    }
}
