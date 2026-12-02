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
        <h1 class="text-xl font-bold ml-4">{{ $t('Wallet') }}</h1>
      </div>

      <Loader :loading="loading" />

      <form v-if="!loading" @submit.prevent="save" class="p-5 space-y-4 max-w-xl">
        <label class="flex items-center space-x-3">
          <input
            type="checkbox" v-model="settings.enabled" :disabled="saving || settings.enabled"
            @change="enable"
            data-testid="wallet-enabled"
          />
          <span class="font-bold">{{ $t('Use the wallet') }}</span>
        </label>

        <label v-if="settings.enabled" class="flex items-center space-x-3">
          <input
            type="checkbox" v-model="hidden" @change="hide"
            data-testid="wallet-hidden"
          />
          <span class="font-bold">{{ $t('Hide the Wallet tab') }}</span>
        </label>

        <label v-for="f in fields" :key="f.key" class="block">
          <span class="font-bold">{{ f.label }}</span>
          <input
            type="text" v-model.trim="settings[f.key]"
            class="mt-1 w-full rounded border border-lighter bg-white p-2"
          />
          <span class="text-sm text-dark">{{ f.hint }}</span>
        </label>

        <label class="block">
          <span class="font-bold">{{ $t('Request headers') }}</span>
          <textarea
            v-model="headers" rows="3" spellcheck="false" :placeholder="$t('TRON-PRO-API-KEY: your-key')"
            class="mt-1 w-full rounded border border-lighter bg-white p-2 font-mono text-sm"
          ></textarea>
          <span class="text-sm text-dark">{{ $t('One "Name: value" per line, such as your provider\'s API key') }}</span>
        </label>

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
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Use the wallet') }}</p>
        <p>
          {{ $t('With the wallet on you can buy sponsored tweets, sell your own and send TRX and USDT. While it\'s off, Warpnet tells others you take no payments. Once on, it stays on, because others may already be paying into it.') }}
        </p>
      </div>
      <div v-if="settings.enabled" role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Hide the Wallet tab') }}</p>
        <p>
          {{ $t('Removes the Wallet tab from the menu on this device only. The wallet keeps working: others can still pay you and you can still buy sponsored tweets.') }}
        </p>
      </div>
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('For advanced users') }}</p>
        <p>
          {{ $t('Which TRON service and payment program the wallet talks to. The defaults work for everyone, so change them only if you know you need to. Changes apply after Warpnet restarts.') }}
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
import {isWalletHidden} from "@/lib/wallet";

export default {
  name: "SettingsWallet",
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
      headers: '',
      hidden: false,
    };
  },
  computed: {
    fields() {
      return [
        { key: 'endpoint', label: t('Blockchain API endpoint'), hint: t('TronGrid-compatible http(s) URL') },
        { key: 'binary_path', label: t('Payment engine binary'), hint: t('Leave empty to use the bundled one') },
      ];
    },
  },
  methods: {
    async send(settings, message) {
      let saved = false;
      this.savedMessage = '';
      this.saveError = false;
      this.saving = true;
      try {
        await warpnetService.updateWalletSettings(settings);
        this.load(await warpnetService.getWalletSettings());
        this.savedMessage = message;
        saved = true;
      } catch (err) {
        console.error('Failed to save wallet settings:', err);
        this.savedMessage = t('Failed to save');
        this.saveError = true;
        toast.error(err?.message || t('Failed to save wallet settings.'));
      } finally {
        this.saving = false;
        if (this._savedTimer) clearTimeout(this._savedTimer);
        this._savedTimer = setTimeout(() => { this.savedMessage = ''; }, 3000);
      }
      return saved;
    },
    load(saved) {
      this.settings = { ...saved };
      this.headers = Object.entries(saved.headers || {}).map(([k, v]) => `${k}: ${v}`).join('\n');
    },
    formSettings() {
      const headers = Object.fromEntries(this.headers.split('\n')
        .map((line) => line.split(':'))
        .filter(([name, ...value]) => name.trim() && value.length)
        .map(([name, ...value]) => [name.trim(), value.join(':').trim()]));
      return { ...this.settings, headers };
    },
    save() {
      return this.send(this.formSettings(), t('Settings saved'));
    },
    async enable() {
      if (!await this.send(this.formSettings(), t('Wallet turned on'))) {
        this.settings.enabled = false;
      }
    },
    hide() {
      warpnetService.hideWallet(this.hidden);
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
    this.hidden = isWalletHidden(this.ownerProfile?.user_id);
    try {
      const saved = await warpnetService.getWalletSettings();
      if (saved && typeof saved === 'object') {
        this.load(saved);
      }
    } catch (err) {
      console.error('Failed to load wallet settings:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
