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
        <h1 class="text-xl font-bold ml-4">{{ $t('Meshtastic') }}</h1>
      </div>

      <Loader :loading="loading" />

      <form v-if="!loading" @submit.prevent="save" class="p-5 space-y-4 max-w-xl">
        <label class="block">
          <span class="font-bold">{{ $t('Board') }}</span>
          <input
            type="text" v-model.trim="settings.device" spellcheck="false"
            placeholder="/dev/ttyACM0"
            class="mt-1 w-full rounded border border-lighter bg-white p-2 font-mono text-sm"
            data-testid="meshtastic-device"
          />
          <span class="text-sm text-dark">{{ $t('Serial port of a board plugged in by USB, or tcp://address of a board on Wi-Fi. Leave empty to turn it off') }}</span>
        </label>

        <label class="block">
          <span class="font-bold">{{ $t('Warpnet channel') }}</span>
          <input
            type="number" min="1" max="7" v-model.number="settings.channel"
            class="mt-1 block w-24 rounded border border-lighter bg-white p-2"
            data-testid="meshtastic-channel"
          />
          <span class="block text-sm text-dark">{{ $t('Number of the channel named warpnet on the board, from 1 to 7') }}</span>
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
        <p class="font-bold mb-1">{{ $t('Meshtastic') }}</p>
        <p>
          {{ $t('When two nodes behind NAT can\'t reach each other directly, they agree over a LoRa radio mesh to open a direct connection at the same moment. Both need a Meshtastic board.') }}
        </p>
      </div>
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('Preparing the board') }}</p>
        <p>
          {{ $t('Flash Meshtastic, pick the radio settings your local mesh uses and add a channel named warpnet with the same key as the other boards. Disconnect the phone app before starting Warpnet: the board serves one client at a time.') }}
        </p>
      </div>
      <div role="note" class="bg-lightest rounded-lg px-4 py-3">
        <p class="font-bold mb-1">{{ $t('For advanced users') }}</p>
        <p>
          {{ $t('Changes apply after Warpnet restarts.') }}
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

export default {
  name: "SettingsMeshtastic",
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
    };
  },
  methods: {
    async send(settings, message) {
      this.savedMessage = '';
      this.saveError = false;
      this.saving = true;
      try {
        await warpnetService.updateMeshtasticSettings(settings);
        this.settings = { ...await warpnetService.getMeshtasticSettings() };
        this.savedMessage = message;
      } catch (err) {
        console.error('Failed to save Meshtastic settings:', err);
        this.savedMessage = t('Failed to save');
        this.saveError = true;
        toast.error(err?.message || t('Failed to save Meshtastic settings.'));
      } finally {
        this.saving = false;
        if (this._savedTimer) clearTimeout(this._savedTimer);
        this._savedTimer = setTimeout(() => { this.savedMessage = ''; }, 3000);
      }
    },
    save() {
      return this.send(this.settings, t('Settings saved'));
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
    try {
      const saved = await warpnetService.getMeshtasticSettings();
      if (saved && typeof saved === 'object') {
        this.settings = { ...saved };
      }
    } catch (err) {
      console.error('Failed to load Meshtastic settings:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
