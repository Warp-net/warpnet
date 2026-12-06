<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div class="w-full h-full overflow-y-scroll no-scrollbar">
      <div class="px-5 py-3 border-b border-lighter flex items-center sticky top-0 bg-lightest z-10">
        <button @click="goBack()" class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue" :aria-label="$t('Back')">
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Wallet') }}</h1>
        <span v-if="isTestnet" class="ml-3 text-sm text-dark">{{ $t('Test network') }}</span>
        <button @click="refresh(true)" class="ml-auto rounded-full px-2 py-1 hover:bg-lightblue" :aria-label="$t('Refresh')" :disabled="busy">
          <i class="fas fa-rotate-right text-blue" :class="busy ? 'fa-spin' : ''"></i>
        </button>
      </div>

      <div class="p-5 flex flex-col gap-5">
        <p v-if="loadError" class="text-red-700 bg-red-100 rounded-lg px-4 py-3">{{ loadError }}</p>

        <div class="bg-paper border border-lighter rounded-2xl p-5 card">
          <p class="text-dark text-sm uppercase tracking-wide">{{ $t('Balance') }}</p>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-4 mt-1">
            <div>
              <p class="text-4xl font-bold">{{ loadingWallet ? '—' : format(wallet.usdt_balance, wallet.decimals) }} <span class="text-2xl text-dark">USDT</span></p>
            </div>
            <div>
              <p class="text-4xl font-bold">{{ loadingWallet ? '—' : format(wallet.trx_balance, 6) }} <span class="text-2xl text-dark">TRX</span></p>
            </div>
          </div>
        </div>

        <div class="grid grid-cols-1 lg:grid-cols-2 gap-5">
          <div class="bg-paper border border-lighter rounded-2xl p-5 card">
            <p class="text-dark text-sm uppercase tracking-wide mb-2">{{ $t('Receive') }}</p>
            <Loader :loading="loadingAddress" />
            <div v-if="!loadingAddress" class="flex flex-col items-center gap-3">
              <img v-if="qr" :src="qr" :alt="$t('Address QR')" class="w-40 h-40 rounded-lg border border-lighter bg-white" />
              <div class="min-w-0 w-full text-center">
                <p class="mono break-all text-sm">{{ wallet.address }}</p>
                <button @click="copy(wallet.address, 'address')" class="mt-2 text-white bg-blue rounded-full px-4 py-1 hover:bg-darkblue">
                  {{ copied === 'address' ? $t('Copied') : $t('Copy address') }}
                </button>
                <p v-if="copyFailed === 'address'" class="text-red-700 text-xs mt-2">
                  {{ $t('This page cannot reach the clipboard — it is served over plain HTTP, which browsers do not trust with it.') }}
                  {{ $t('Select the address above and copy it by hand.') }}
                </p>
                <p class="text-dark text-xs mt-2">{{ $t('Send only TRX and USDT here, over the TRON (TRC-20) network.') }}</p>
              </div>
            </div>
          </div>

          <div class="bg-paper border border-lighter rounded-2xl p-5 card">
            <p class="text-dark text-sm uppercase tracking-wide mb-3">{{ $t('Send') }}</p>
            <div class="flex gap-4 mb-2 text-sm">
              <label class="flex items-center gap-2 cursor-pointer">
                <input type="radio" value="user" v-model="recipientMode" />
                {{ $t('Warpnet user') }}
              </label>
              <label class="flex items-center gap-2 cursor-pointer">
                <input type="radio" value="address" v-model="recipientMode" />
                {{ $t('Wallet address') }}
              </label>
            </div>
            <div v-if="recipientMode === 'user'" class="mb-3" ref="recipientMenu">
              <button
                type="button"
                role="combobox"
                aria-haspopup="listbox"
                :aria-expanded="recipientOpen"
                :disabled="!contacts.length"
                @click="recipientOpen = !recipientOpen"
                class="w-full text-sm px-3 py-2 rounded-lg border border-lighter bg-lightest flex items-center gap-2 text-left disabled:opacity-60"
              >
                <template v-if="selectedContact">
                  <img v-if="selectedContact.avatar" :src="selectedContact.avatar" alt="" class="w-8 h-8 rounded-full object-cover shrink-0" />
                  <span v-else class="w-8 h-8 rounded-full bg-lighter shrink-0 flex items-center justify-center text-xs">{{ initials(selectedContact) }}</span>
                  <span class="min-w-0 flex-1">
                    <span class="block truncate">{{ selectedContact.username || selectedContact.user_id }}</span>
                    <span class="block text-dark text-xs mono truncate">{{ selectedContact.user_id }}</span>
                  </span>
                </template>
                <span v-else class="flex-1">{{ $t('Choose a recipient…') }}</span>
                <i class="fas fa-chevron-down text-xs text-dark shrink-0" aria-hidden="true"></i>
              </button>
              <ul v-if="recipientOpen" role="listbox" class="mt-1 max-h-56 overflow-y-auto rounded-lg border border-lighter bg-lightest">
                <li v-for="c in contacts" :key="c.user_id">
                  <button
                    type="button"
                    role="option"
                    :aria-selected="c.address === recipientUser"
                    @click="pickRecipient(c)"
                    class="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-lightblue"
                  >
                    <img v-if="c.avatar" :src="c.avatar" alt="" class="w-8 h-8 rounded-full object-cover shrink-0" />
                    <span v-else class="w-8 h-8 rounded-full bg-lighter shrink-0 flex items-center justify-center text-xs">{{ initials(c) }}</span>
                    <span class="min-w-0">
                      <span class="block truncate text-sm">{{ c.username || c.user_id }}</span>
                      <span class="block text-dark text-xs mono truncate">{{ c.user_id }}</span>
                    </span>
                  </button>
                </li>
              </ul>
              <p v-if="loadingContacts" class="text-dark text-xs mt-1">{{ $t('Looking for the wallets of people you follow…') }}</p>
              <p v-else-if="!contacts.length" class="text-dark text-xs mt-1">
                {{ $t('Nobody you follow has opened their wallet yet. Send to a wallet address instead.') }}
              </p>
            </div>
            <div v-else class="mb-3">
              <input v-model="sendTo" placeholder="T..." class="w-full mono text-sm px-3 py-2 rounded-lg border border-lighter bg-lightest" />
            </div>
            <div class="flex items-center justify-between mb-1">
              <label class="block text-sm text-dark">{{ $t('Amount') }}</label>
              <div class="flex gap-1" role="group" :aria-label="$t('Asset to send')">
                <button
                  v-for="a in assets"
                  :key="a"
                  type="button"
                  :aria-pressed="asset === a"
                  @click="sendAsset = a"
                  class="rounded-full px-3 py-0.5 text-xs"
                  :class="asset === a ? 'bg-blue text-white' : 'text-dark border border-lighter hover:bg-lightblue'"
                >{{ a }}</button>
              </div>
            </div>
            <p class="text-dark text-xs mb-1">{{ $t('You hold {amount} {asset}.', { amount: format(sendable, assetDecimals(asset)), asset }) }}</p>
            <input v-model="sendAmount" inputmode="decimal" placeholder="0.0" class="w-full mono text-sm px-3 py-2 rounded-lg border border-lighter bg-lightest mb-3" />
            <button @click="send()" :disabled="sending || loadingWallet || !hasTrx" class="text-white bg-blue rounded-full px-5 py-2 hover:bg-darkblue disabled:opacity-50">
              {{ sending ? $t('Sending…') : $t('Send') }}
            </button>
            <p v-if="!loadingWallet && !hasTrx" class="text-red-700 text-sm mt-3">
              {{ $t('You have no TRX. Every payment, USDT ones too, takes a little TRX to go through. Add some TRX first.') }}
            </p>
            <p v-if="sendError" class="text-red-700 mt-3">{{ sendError }}</p>
            <p v-if="sendResult" class="text-green-700 mt-3">
              {{ $t('Sent.') }} <a :href="scan('tx', sendResult)" target="_blank" rel="noopener" class="underline">{{ $t('View the payment') }}</a>
            </p>
          </div>
        </div>

        <div class="bg-paper border border-lighter rounded-2xl p-5 card">
          <p class="text-dark text-sm uppercase tracking-wide mb-2">{{ $t('Deposit#noun') }}</p>
          <p class="text-2xl font-bold mb-3">{{ loadingWallet ? '—' : format(wallet.staked, 6) }} <span class="text-lg text-dark">{{ $t('TRX on deposit') }}</span></p>
          <input v-model="stakeAmount" inputmode="decimal" placeholder="TRX" :aria-label="$t('TRX to deposit or withdraw')" class="w-full mono text-sm px-3 py-2 rounded-lg border border-lighter bg-lightest mb-3" />
          <div class="flex flex-wrap gap-2">
            <button @click="stake()" :disabled="staking || loadingWallet || !hasTrx" class="text-white bg-blue rounded-full px-5 py-2 hover:bg-darkblue disabled:opacity-50">
              {{ staking ? $t('Sending…') : $t('Deposit') }}
            </button>
            <button @click="unstake()" :disabled="staking || loadingWallet || !hasStake" class="text-blue border border-blue rounded-full px-5 py-2 hover:bg-lightblue disabled:opacity-50">
              {{ $t('Withdraw') }}
            </button>
          </div>
          <div v-if="unstaking.length" class="mt-4">
            <p class="text-dark text-sm mb-1">{{ $t('On the way back') }}</p>
            <div v-for="u in unstaking" :key="u.available_at + '-' + u.amount" class="flex items-center justify-between border-b border-lighter py-2 last:border-0 text-sm">
              <span>{{ format(u.amount, 6) }} TRX</span>
              <span class="text-dark">{{ isReady(u) ? $t('ready to take back') : $t('available {date}', { date: when(u.available_at) }) }}</span>
            </div>
            <button v-if="hasReadyStake" @click="withdraw()" :disabled="staking" class="mt-3 text-white bg-blue rounded-full px-5 py-2 hover:bg-darkblue disabled:opacity-50">
              {{ $t('Take back {amount} TRX', { amount: format(readyAmount, 6) }) }}
            </button>
          </div>
          <ConfirmDialog
            :show="!!unstakeAmount"
            :title="$t('Withdraw from the deposit?')"
            :message="unstakeMessage"
            :confirm-label="$t('Withdraw')"
            @confirm="confirmUnstake()"
            @cancel="unstakeAmount = ''"
          />
          <p v-if="stakeError" class="text-red-700 mt-3">{{ stakeError }}</p>
          <p v-if="stakeResult" class="text-green-700 mt-3">
            {{ $t('Sent.') }} <a :href="scan('tx', stakeResult)" target="_blank" rel="noopener" class="underline">{{ $t('View the payment') }}</a>
          </p>
        </div>

        <div class="bg-paper border border-lighter rounded-2xl p-5 card">
          <p class="text-dark text-sm uppercase tracking-wide mb-3">{{ $t('History') }}</p>
          <Loader :loading="loadingHistory" />
          <p v-if="historyError" class="text-red-700">{{ historyError }}</p>
          <p v-else-if="!loadingHistory && !shownHistory.length" class="text-dark">{{ $t('No transfers yet.') }}</p>
          <div v-for="t in shownHistory" :key="t.tx" class="flex items-center justify-between border-b border-lighter py-2 last:border-0">
            <div class="min-w-0">
              <p :class="t.incoming ? 'text-green-700' : 'text-dark'" class="font-semibold">
                {{ t.incoming ? '+' : '−' }}{{ format(t.value, assetDecimals(t.asset)) }} {{ t.asset || wallet.token }}
              </p>
              <p class="text-dark text-xs mono truncate">{{ t.incoming ? $t('from {address}', { address: t.from }) : $t('to {address}', { address: t.to }) }}</p>
              <p v-if="t.timestamp" class="text-dark text-xs">{{ when(t.timestamp) }}</p>
            </div>
            <a :href="scan('tx', t.tx)" target="_blank" rel="noopener" class="text-blue text-sm ml-3 shrink-0">{{ $t('view') }}</a>
          </div>
          <div v-if="smallCount" class="mt-3 text-sm text-dark">
            <p>
              {{ showSmall ? $tn(smallCount, '{n} tiny transfer shown.', '{n} tiny transfers shown.') : $tn(smallCount, '{n} tiny transfer hidden.', '{n} tiny transfers hidden.') }}
              <button @click="showSmall = !showSmall" class="text-blue underline ml-1">{{ showSmall ? $t('Hide') : $t('Show') }}</button>
            </p>
            <p v-if="showSmall" class="text-xs mt-1">
              {{ $t('Strangers send tiny or zero amounts from an address made to look like one you use, hoping you copy it from here. Take an address from its owner, never from this list.') }}
            </p>
          </div>
        </div>

        <div class="bg-paper border border-lighter rounded-2xl p-5 card">
          <p class="text-dark text-sm uppercase tracking-wide mb-2">{{ $t('Move your wallet elsewhere') }}</p>
          <p class="text-dark text-sm mb-3">{{ $t('The private key is the master password to this wallet: whoever has it can spend everything. Never share it. To use this wallet in another app, such as TronLink, import the key there.') }}</p>
          <button v-if="!privateKey" @click="revealKey()" :disabled="revealing" class="text-blue border border-blue rounded-full px-4 py-1 hover:bg-lightblue">
            {{ revealing ? $t('Revealing…') : $t('Show private key') }}
          </button>
          <div v-else>
            <p class="mono break-all text-sm bg-lightest border border-lighter rounded-lg p-3">{{ privateKey }}</p>
            <div class="flex gap-2 mt-2">
              <button @click="copy(privateKey, 'key')" class="text-white bg-blue rounded-full px-4 py-1 hover:bg-darkblue">
                {{ copied === 'key' ? $t('Copied') : $t('Copy private key') }}
              </button>
              <button @click="privateKey = ''" class="text-dark border border-lighter rounded-full px-4 py-1 hover:bg-lightblue">{{ $t('Hide') }}</button>
            </div>
            <p v-if="copyFailed === 'key'" class="text-red-700 text-xs mt-2">
              {{ $t('This page cannot reach the clipboard — it is served over plain HTTP, which browsers do not trust with it.') }}
              {{ $t('Select the key above and copy it by hand.') }}
            </p>
          </div>
          <p v-if="keyError" class="text-red-700 mt-3">{{ keyError }}</p>
        </div>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile">
      <div v-if="isInactive" role="alert" class="bg-red-700 text-white rounded-lg px-4 py-3">
        <p class="font-bold mb-1"><i class="fas fa-circle-exclamation mr-1" aria-hidden="true"></i>{{ $t('Your wallet is not active') }}</p>
        <p>
          {{ $t('A wallet with no money in it is inactive: it can\'t pay anyone or buy sponsored tweets. To activate it, send at least 1 TRX to your address.') }}<template v-if="inUse"> {{ $t('USDT alone doesn\'t activate it.') }}</template>
        </p>
      </div>
      <div role="note" class="bg-yellow-100 border border-yellow-400 text-yellow-800 rounded-lg px-4 py-3">
        <p class="font-bold mb-1"><i class="fas fa-exclamation-triangle mr-1" aria-hidden="true"></i>{{ $t('Keep only small amounts here') }}</p>
        <p>
          {{ $t('This wallet is for small payments between Warpnet members and for sponsored tweets, not for savings. It lives inside your Warpnet app, so anyone who breaks into this device can spend everything in it. Warpnet and its developers are not liable for money lost from this wallet.') }}
        </p>
      </div>
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Why a deposit?') }}</p>
        <p>
          {{ $t('Some authors sell sponsored tweets only to buyers who keep TRX on deposit. Getting a deposit back takes 14 days, so a blocked account can\'t simply be replaced with a new one: its owner waits two weeks for the money. The deposit stays yours the whole time.') }}
        </p>
      </div>
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Where this wallet comes from') }}</p>
        <p>
          {{ $t('Warpnet made it from your login and password, so signing in again always brings back the same wallet.') }}
          <template v-if="activeSince">{{ $t('Active since {date}.', { date: activeSince }) }}</template>
        </p>
      </div>
      <div v-if="isTestnet" role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Test network') }}</p>
        <p>{{ $t('The coins here are for trying things out and have no real value.') }}</p>
      </div>
    </DefaultRightBar>
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {buildQRCode} from "@/lib/qr";
import {dateLocale, t, tn} from "@/i18n";

const historyPollEvery = 15000;
const historyRows = 25;
const nativeCoin = "TRX";
const historyPollTries = 6;
const minStake = 1000000n;
const stakeSettleAfter = 6000;
const feeReserve = { mainnet: 35000000n, testnet: 10000000n };
const tinyIncoming = { TRX: 1000000n, USDT: 100000n };

const SCAN = {
  testnet: "https://nile.tronscan.org/#",
  mainnet: "https://tronscan.org/#",
};

export default {
  name: "Wallet",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
    ConfirmDialog: defineAsyncComponent(() => import('@/components/ConfirmDialog.vue')),
  },
  data() {
    return {
      loadingAddress: true,
      loadingWallet: true,
      loadingHistory: true,
      loadingContacts: true,
      loadError: "",
      ownerProfile: {},
      wallet: {address: "", usdt_balance: "0", trx_balance: "0", staked: "0", unstaking: [], decimals: 6, network: "", token: ""},
      qr: "",
      history: [],
      showSmall: false,
      contacts: [],
      contactsTimer: null,
      historyTimer: null,
      historyError: "",
      sendAsset: "",
      recipientMode: "user",
      recipientUser: "",
      recipientOpen: false,
      sendTo: "",
      sendAmount: "",
      sending: false,
      sendError: "",
      sendResult: "",
      stakeAmount: "",
      unstakeAmount: "",
      staking: false,
      stakeError: "",
      stakeResult: "",
      stakeTimer: null,
      revealing: false,
      privateKey: "",
      keyError: "",
      copied: "",
      copyFailed: "",
    };
  },
  computed: {
    selectedContact() {
      return this.contacts.find((c) => c.address === this.recipientUser) || null;
    },
    busy() {
      return this.loadingAddress || this.loadingWallet || this.loadingHistory || this.loadingContacts;
    },
    hasTrx() {
      return this.units(this.wallet.trx_balance) > 0n;
    },
    smallCount() {
      return this.history.filter((t) => this.isTiny(t)).length;
    },
    shownHistory() {
      const rows = this.showSmall ? this.history : this.history.filter((t) => !this.isTiny(t));
      return rows.slice(0, historyRows);
    },
    assets() {
      return [this.wallet.token || "USDT", nativeCoin];
    },
    unstaking() {
      return this.wallet.unstaking || [];
    },
    hasStake() {
      return this.units(this.wallet.staked) > 0n;
    },
    readyAmount() {
      return this.unstaking
        .filter((u) => this.isReady(u))
        .reduce((sum, u) => sum + this.units(u.amount), 0n)
        .toString();
    },
    stakeReserve() {
      return feeReserve[this.wallet.network] || feeReserve.mainnet;
    },
    unstakeMessage() {
      return t('{amount} TRX leaves your deposit at once, so authors who ask for a deposit stop counting it, and you can take it back in 14 days.', { amount: this.format(this.unstakeAmount, 6) });
    },
    hasReadyStake() {
      return this.units(this.readyAmount) > 0n;
    },
    asset() {
      return this.sendAsset || this.assets[0];
    },
    sendable() {
      return this.asset === nativeCoin ? this.wallet.trx_balance : this.wallet.usdt_balance;
    },
    inUse() {
      return this.units(this.wallet.usdt_balance) > 0n || this.hasTrx || this.history.length > 0;
    },
    isInactive() {
      return !this.loadingWallet && !!this.wallet.address && !this.wallet.activated;
    },
    activeSince() {
      if (!this.wallet.activated || !this.wallet.created_at) return "";
      return new Date(this.wallet.created_at).toLocaleDateString(dateLocale());
    },
    isTestnet() {
      return this.wallet.network === "testnet";
    },
  },
  methods: {
    goBack() { this.$router.back(); },
    scan(kind, value) {
      const base = SCAN[this.wallet.network] || SCAN.testnet;
      return `${base}/${kind === 'tx' ? 'transaction' : 'address'}/${value}`;
    },
    when(ms) {
      return new Date(ms).toLocaleString(dateLocale(), { dateStyle: "medium", timeStyle: "short" });
    },
    isTiny(t) {
      const value = this.units(t.value);
      if (value === 0n) return true;
      if (!t.incoming) return false;
      const floor = tinyIncoming[t.asset || this.wallet.token] ?? 0n;
      return value < floor;
    },
    units(value) {
      try {
        return BigInt(value || "0");
      } catch {
        return 0n;
      }
    },
    format(units, decimals) {
      try {
        const v = BigInt(units || "0");
        const base = 10n ** BigInt(decimals);
        const whole = (v / base).toString();
        const frac = (v % base).toString().padStart(decimals, "0").replace(/0+$/, "");
        return frac ? `${whole}.${frac}` : whole;
      } catch { return "0"; }
    },
    parse(amount, decimals) {
      const s = String(amount).trim();
      if (!/^\d+(\.\d+)?$/.test(s)) throw new Error(t('Enter a number like 12.5'));
      const [w, f = ""] = s.split(".");
      if (f.length > decimals) throw new Error(tn(decimals, 'At most {n} decimal', 'At most {n} decimals'));
      const units = BigInt(w) * 10n ** BigInt(decimals) + BigInt((f.padEnd(decimals, "0")) || "0");
      if (units <= 0n) throw new Error(t('Amount must be positive'));
      return units.toString();
    },
    async loadAddress() {
      this.loadingAddress = true;
      try {
        const a = await warpnetService.getWalletAddress();
        if (a && a.address) {
          this.wallet = {...this.wallet, ...a};
        }
      } catch {
        this.wallet.address = this.wallet.address || "";
      } finally {
        this.loadingAddress = false;
      }
      await this.ensureQR();
    },
    async loadWallet() {
      this.loadingWallet = true;
      this.loadError = "";
      try {
        const w = await warpnetService.getWallet();
        if (w && w.address) {
          this.wallet = {...this.wallet, ...w};
        }
      } catch (err) {
        this.loadError = (err && err.message) || t('Failed to load wallet');
      } finally {
        this.loadingWallet = false;
      }
      await this.ensureQR();
    },
    async ensureQR() {
      if (this.qr || !this.wallet.address) return;
      this.qr = await buildQRCode(this.wallet.address).catch(() => "");
    },
    async loadHistory(quiet) {
      if (!quiet) this.loadingHistory = true;
      const asked = await Promise.allSettled(this.assets.map((a) => warpnetService.getWalletHistory(25, a, true)));
      this.loadingHistory = false;
      const answered = asked.filter((r) => r.status === "fulfilled");
      if (!answered.length) {
        if (!quiet) this.historyError = t('Could not read the transfer history.');
        return;
      }
      this.historyError = "";
      this.history = answered
        .flatMap((r) => r.value || [])
        .sort((a, b) => (b.timestamp || 0) - (a.timestamp || 0));
    },
    watchForTransfer(tx) {
      clearTimeout(this.historyTimer);
      if (!tx) return;
      let attempts = 0;
      const poll = async () => {
        attempts++;
        await this.loadHistory(true);
        if (this.history.some((t) => t.tx === tx) || attempts >= historyPollTries) return;
        this.historyTimer = setTimeout(poll, historyPollEvery);
      };
      this.historyTimer = setTimeout(poll, historyPollEvery);
    },
    async loadContacts(force) {
      this.loadingContacts = true;
      try {
        this.contacts = await warpnetService.getWalletContacts(force);
      } catch {
        this.contacts = [];
      } finally {
        this.loadingContacts = false;
      }
      await this.loadAvatars();
    },
    async loadAvatars() {
      await Promise.all(this.contacts.map(async (c) => {
        if (!c || !c.avatar_key || c.avatar) return;
        c.avatar = await warpnetService.getImage({userId: c.user_id, key: c.avatar_key}).catch(() => null);
      }));
    },
    pickRecipient(contact) {
      this.recipientUser = contact.address;
      this.recipientOpen = false;
    },
    assetDecimals(asset) {
      return asset === nativeCoin ? 6 : this.wallet.decimals;
    },
    initials(contact) {
      const name = (contact && (contact.username || contact.user_id)) || "?";
      return name.trim().charAt(0).toUpperCase();
    },
    scheduleContactsRefresh() {
      clearTimeout(this.contactsTimer);
      this.contactsTimer = setTimeout(() => this.loadContacts(), 6000);
    },
    refresh(force) {
      this.loadAddress();
      this.loadWallet();
      this.loadHistory();
      this.loadContacts(force).then(() => this.scheduleContactsRefresh());
    },
    async send() {
      this.sendError = "";
      this.sendResult = "";
      let amount;
      try {
        amount = this.parse(this.sendAmount, this.assetDecimals(this.asset));
      } catch (err) {
        this.sendError = err.message;
        return;
      }
      if (this.units(amount) > this.units(this.sendable)) {
        this.sendError = t('That is more than this address holds in {asset}.', { asset: this.asset });
        return;
      }
      const to = this.recipientMode === "user" ? this.recipientUser : this.sendTo.trim();
      if (!to) {
        this.sendError = this.recipientMode === "user" ? t('Choose a recipient') : t('Enter a recipient address');
        return;
      }
      this.sending = true;
      try {
        const resp = await warpnetService.sendFunds(to, amount, this.asset);
        this.sendResult = resp && resp.tx;
        this.sendTo = "";
        this.recipientUser = "";
        this.sendAmount = "";
        this.loadWallet();
        this.loadHistory();
        this.watchForTransfer(this.sendResult);
      } catch (err) {
        this.sendError = (err && (err.message || err.code)) || t('Transfer failed');
      } finally {
        this.sending = false;
      }
    },
    isReady(unstaking) {
      return unstaking.available_at <= Date.now();
    },
    async stake() {
      this.stakeError = "";
      this.stakeResult = "";
      let amount;
      try {
        amount = this.parse(this.stakeAmount, 6);
      } catch (err) {
        this.stakeError = err.message;
        return;
      }
      if (this.units(amount) < minStake) {
        this.stakeError = t('Deposit at least 1 TRX.');
        return;
      }
      if (this.units(amount) > this.units(this.wallet.trx_balance)) {
        this.stakeError = t('That is more TRX than this address holds.');
        return;
      }
      if (this.units(amount) > this.units(this.wallet.trx_balance) - this.stakeReserve) {
        this.stakeError = t('Keep at least {amount} TRX outside the deposit: buying a sponsored tweet can take about that much TRX to go through.', { amount: this.format(this.stakeReserve, 6) });
        return;
      }
      await this.sendStaking(() => warpnetService.stakeTrx(amount));
    },
    async unstake() {
      this.stakeError = "";
      this.stakeResult = "";
      let amount;
      try {
        amount = this.parse(this.stakeAmount, 6);
      } catch (err) {
        this.stakeError = err.message;
        return;
      }
      if (this.units(amount) > this.units(this.wallet.staked)) {
        this.stakeError = t('That is more TRX than your deposit holds.');
        return;
      }
      this.unstakeAmount = amount;
    },
    async confirmUnstake() {
      const amount = this.unstakeAmount;
      this.unstakeAmount = "";
      await this.sendStaking(() => warpnetService.unstakeTrx(amount));
    },
    async withdraw() {
      this.stakeError = "";
      this.stakeResult = "";
      await this.sendStaking(() => warpnetService.withdrawTrx());
    },
    async sendStaking(send) {
      this.staking = true;
      try {
        const resp = await send();
        this.stakeResult = resp.tx;
        this.stakeAmount = "";
        clearTimeout(this.stakeTimer);
        this.stakeTimer = setTimeout(() => this.loadWallet(), stakeSettleAfter);
      } catch (err) {
        this.stakeError = (err && err.message) || t('The network refused it.');
      } finally {
        this.staking = false;
      }
    },
    async revealKey() {
      this.keyError = "";
      this.revealing = true;
      try {
        const resp = await warpnetService.exportWalletKey();
        this.privateKey = resp && resp.private_key;
      } catch (err) {
        this.keyError = (err && err.message) || t('Could not reveal the key');
      } finally {
        this.revealing = false;
      }
    },
    async copy(text, what) {
      if (!text) return;
      this.copyFailed = "";
      if (await this.writeClipboard(text)) {
        this.copied = what;
        setTimeout(() => { this.copied = ""; }, 1500);
        return;
      }
      this.copyFailed = what;
    },
    // The Clipboard API only exists in a secure context, and a node served over
    // plain HTTP is not one, so fall back to the legacy selection copy.
    async writeClipboard(text) {
      try {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          await navigator.clipboard.writeText(text);
          return true;
        }
      } catch { /* the legacy path below still has a chance */ }
      try {
        const area = document.createElement("textarea");
        area.value = text;
        area.setAttribute("readonly", "");
        area.style.position = "fixed";
        area.style.top = "0";
        area.style.opacity = "0";
        document.body.appendChild(area);
        area.select();
        const copied = document.execCommand && document.execCommand("copy");
        document.body.removeChild(area);
        return Boolean(copied);
      } catch {
        return false;
      }
    },
  },
  created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    this.refresh();
  },
  mounted() {
    this.onDocClick = (e) => {
      const menu = this.$refs.recipientMenu;
      if (this.recipientOpen && menu && !menu.contains(e.target)) {
        this.recipientOpen = false;
      }
    };
    this.onDocKeyup = (e) => {
      if (e.key === "Escape") this.recipientOpen = false;
    };
    document.addEventListener("click", this.onDocClick);
    window.addEventListener("keyup", this.onDocKeyup);
  },
  beforeUnmount() {
    clearTimeout(this.contactsTimer);
    clearTimeout(this.historyTimer);
    clearTimeout(this.stakeTimer);
    document.removeEventListener("click", this.onDocClick);
    window.removeEventListener("keyup", this.onDocKeyup);
  },
};
</script>
