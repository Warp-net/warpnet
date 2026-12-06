// SPDX-License-Identifier: AGPL-3.0-or-later

// The wallet pays on TRON Nile from testnet and on TRON mainnet from the
// production network. A local or unknown network would also reach mainnet,
// with real money, so it gets no wallet.
const WALLET_NETWORKS = ["testnet", "warpnet", "mainnet"];

export function hasWalletNetwork(owner) {
  return !!owner && WALLET_NETWORKS.includes(owner.network);
}

// Even on a wallet network it stays out of sight until the owner turns it on
// in Settings: not everyone wants one.
export function walletOn(owner) {
  return hasWalletNetwork(owner) && owner.wallet === true;
}

// Once on, the wallet stays on, since others may already be paying into it:
// the owner can only take the Wallet tab out of the menu on this device.
export function walletShown(owner) {
  return walletOn(owner) && owner.wallet_hidden !== true;
}

const hiddenKey = (userId) => `warpnet:wallet-hidden:${userId}`;

export function isWalletHidden(userId) {
  try {
    return localStorage.getItem(hiddenKey(userId)) === "1";
  } catch {
    return false;
  }
}

export function storeWalletHidden(userId, hidden) {
  try {
    if (hidden) {
      localStorage.setItem(hiddenKey(userId), "1");
    } else {
      localStorage.removeItem(hiddenKey(userId));
    }
  } catch {
    // the tab just stays as it is when the browser keeps no storage
  }
}
