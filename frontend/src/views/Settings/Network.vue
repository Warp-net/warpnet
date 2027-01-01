<!-- Warpnet - Decentralized Social Network -->
<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div class="w-full h-full overflow-y-scroll no-scrollbar">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <button
          @click="$router.push({ name: 'Settings' })"
          class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue"
          :aria-label="$t('Back')"
        >
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Network') }}</h1>
      </div>

      <Loader :loading="loading" />

      <form v-if="!loading" @submit.prevent="save" class="p-5 space-y-4 max-w-xl">
        <p class="text-sm text-dark">
          {{ $t('Where this node listens and which peers it joins the network through. Changes take effect after the node restarts.') }}
        </p>

        <fieldset class="border border-lighter rounded p-4 space-y-3">
          <legend class="font-bold px-1">{{ $t('Listen address') }}</legend>
          <label v-for="f in listenFields" :key="f.key" class="block">
            <span class="font-bold">{{ f.label }}</span>
            <input
              type="text" :inputmode="f.inputmode" v-model.trim="settings[f.key]"
              class="mt-1 w-full rounded border border-lighter bg-white p-2"
            />
            <span class="text-sm text-dark">{{ f.hint }}</span>
          </label>
        </fieldset>

        <fieldset class="border border-lighter rounded p-4 space-y-3">
          <legend class="font-bold px-1">{{ $t('Bootstrap peers') }}</legend>
          <p class="text-sm text-dark">
            {{ $t('The first peers this node connects to. The peer ID proves the node at that address is the one you meant. Paired phones get the same list.') }}
          </p>
          <div
            v-for="(peer, i) in bootstrap" :key="peer.key"
            class="flex flex-wrap items-end gap-2 border-b border-lighter pb-3"
          >
            <label class="block flex-1 min-w-[8rem]">
              <span class="text-sm font-bold">{{ $t('Host') }}</span>
              <input
                type="text" v-model.trim="peer.host" placeholder="1.2.3.4"
                class="mt-1 w-full rounded border border-lighter bg-white p-2"
              />
            </label>
            <label class="block w-24">
              <span class="text-sm font-bold">{{ $t('Port') }}</span>
              <input
                type="text" inputmode="numeric" v-model.trim="peer.port" placeholder="4001"
                class="mt-1 w-full rounded border border-lighter bg-white p-2"
              />
            </label>
            <label class="block w-full">
              <span class="text-sm font-bold">{{ $t('Peer ID') }}</span>
              <input
                type="text" v-model.trim="peer.peerId" placeholder="12D3KooW…" spellcheck="false"
                class="mt-1 w-full rounded border border-lighter bg-white p-2 font-mono text-sm"
              />
            </label>
            <button
              type="button" @click="bootstrap.splice(i, 1)"
              class="text-red-600 text-sm font-semibold hover:underline"
            >
              <i class="fas fa-trash-alt" aria-hidden="true"></i> {{ $t('Remove') }}
            </button>
          </div>
          <button
            type="button" @click="addPeer"
            class="text-blue font-semibold hover:underline"
          >
            <i class="fas fa-plus" aria-hidden="true"></i> {{ $t('Add bootstrap peer') }}
          </button>
        </fieldset>

        <div class="flex items-center space-x-4">
          <button
            type="submit"
            :disabled="saving"
            class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
          >
            {{ saving ? $t('Saving…') : $t('Save') }}
          </button>
          <button
            type="button"
            :disabled="saving"
            @click="reset"
            class="text-blue font-semibold hover:underline disabled:opacity-50"
          >{{ $t('Reset to defaults') }}</button>
        </div>
        <p v-if="savedMessage" class="text-sm font-medium" :class="saveError ? 'text-red-600' : 'text-green-700'">
          <i :class="saveError ? 'fas fa-exclamation-circle' : 'fas fa-check-circle'" aria-hidden="true"></i>
          {{ savedMessage }}
        </p>
      </form>
    </div>
    <DefaultRightBar :profile="ownerProfile">
      <div v-if="access" role="note" class="bg-lightest rounded-lg px-4 py-3" data-testid="network-access">
        <p class="font-bold mb-1">{{ access.title }}</p>
        <p>{{ access.text }}</p>
      </div>
      <div v-if="isPortClosed" role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('How to open the port at home') }}</p>
        <ol class="list-decimal pl-5 space-y-1">
          <li>{{ $t('Turn on UPnP in the router settings and restart Warpnet: it asks the router to open the port itself.') }}</li>
          <li>{{ $t('If the router has no UPnP, forward TCP port {port} to this computer in its settings.', { port: settings.port }) }}</li>
          <li>{{ $t('If the internet address the router shows starts with 10. or with 100.64 to 100.127, your provider shares it among customers. Ask the provider for a public address, or allow incoming IPv6 connections to this port.') }}</li>
        </ol>
      </div>
      <div v-if="isPortClosed" role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Your own relay') }}</p>
        <p>
          {{ $t('Any Warpnet node that is reachable directly, such as one on a server, can relay for this node. Add it to the bootstrap peers.') }}
        </p>
      </div>
    </DefaultRightBar>
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";

const PEER_ADDR = /^\/(ip4|ip6|dns|dns4|dns6)\/([^/]+)\/tcp\/(\d+)\/p2p\/([^/]+)$/;
const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;

let peerKey = 0;

function parsePeer(addr) {
  const m = PEER_ADDR.exec(addr);
  if (!m) return { key: ++peerKey, host: addr, port: '', peerId: '' };
  return { key: ++peerKey, host: m[2], port: m[3], peerId: m[4] };
}

function buildPeerAddr(peer) {
  let proto = 'dns';
  if (IPV4.test(peer.host)) proto = 'ip4';
  else if (peer.host.includes(':')) proto = 'ip6';
  return `/${proto}/${peer.host}/tcp/${peer.port}/p2p/${peer.peerId}`;
}

function isValidPort(value) {
  const port = Number(value);
  return Number.isInteger(port) && port >= 1 && port <= 65535;
}

export default {
  name: "SettingsNetwork",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
  },
  data() {
    return {
      loading: true,
      saving: false,
      savedMessage: '',
      saveError: false,
      ownerProfile: {},
      settings: {},
      bootstrap: [],
      reachability: '',
      relayState: '',
    };
  },
  computed: {
    isPortClosed() {
      return this.reachability === 'private';
    },
    access() {
      if (this.reachability === 'public') {
        return { title: t('Reachable directly'), text: t('Phones and other nodes connect to this node without a relay.') };
      }
      if (this.reachability === 'unknown') {
        return { title: t('Checking access from outside'), text: t('This takes a few minutes after the start.') };
      }
      if (!this.isPortClosed) return null;
      if (this.relayState === 'running') {
        return {
          title: t('Reachable only through a relay'),
          text: t('The router does not let connections in. Phones and other nodes start through a relay and switch to a direct connection when both networks allow it.'),
        };
      }
      return {
        title: t('Not reachable from outside'),
        text: t('The router does not let connections in, and no relay has accepted this node yet.'),
      };
    },
    listenFields() {
      return [
        { key: 'host_v4', label: t('IPv4 host'), hint: t('0.0.0.0 listens on every IPv4 interface'), inputmode: 'decimal' },
        { key: 'host_v6', label: t('IPv6 host'), hint: t(':: listens on every IPv6 interface'), inputmode: 'text' },
        { key: 'port', label: t('Port'), hint: t('TCP port for peer connections'), inputmode: 'numeric' },
      ];
    },
  },
  methods: {
    apply(saved) {
      this.settings = { ...saved };
      this.bootstrap = (saved.bootstrap || []).map(parsePeer);
    },
    addPeer() {
      this.bootstrap.push({ key: ++peerKey, host: '', port: '4001', peerId: '' });
    },
    fail(message) {
      this.savedMessage = message;
      this.saveError = true;
    },
    async send(settings, message) {
      this.savedMessage = '';
      this.saveError = false;
      this.saving = true;
      try {
        await warpnetService.updateNetworkSettings(settings);
        this.apply(await warpnetService.getNetworkSettings());
        this.savedMessage = message;
      } catch (err) {
        console.error('Failed to save network settings:', err);
        this.fail(t('Failed to save'));
        toast.error(err?.message || t('Failed to save network settings.'));
      } finally {
        this.saving = false;
        if (this._savedTimer) clearTimeout(this._savedTimer);
        this._savedTimer = setTimeout(() => { this.savedMessage = ''; }, 3000);
      }
    },
    async loadAccess() {
      try {
        const info = await warpnetService.getNodeInfo();
        this.reachability = info?.reachability || '';
        this.relayState = info?.relay_state || '';
      } catch (err) {
        console.error('Failed to load node reachability:', err);
      }
    },
    save() {
      if (!isValidPort(this.settings.port)) {
        return this.fail(t('Port must be between 1 and 65535'));
      }
      const peers = this.bootstrap.filter((p) => p.host || p.peerId);
      const incomplete = peers.find((p) => !p.host || !p.peerId || !isValidPort(p.port));
      if (incomplete) {
        return this.fail(t('Every bootstrap peer needs a host, a port and a peer ID'));
      }
      return this.send({ ...this.settings, bootstrap: peers.map(buildPeerAddr) }, t('Settings saved'));
    },
    reset() {
      return this.send({}, t('Defaults restored'));
    },
  },
  beforeUnmount() {
    if (this._savedTimer) clearTimeout(this._savedTimer);
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    this.loadAccess();
    try {
      const saved = await warpnetService.getNetworkSettings();
      if (saved && typeof saved === 'object') {
        this.apply(saved);
      }
    } catch (err) {
      console.error('Failed to load network settings:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
