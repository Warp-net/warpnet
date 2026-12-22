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
        <h1 class="text-xl font-bold ml-4">{{ $t('Recovery phrase') }}</h1>
      </div>

      <div class="px-5 py-4 border-b border-lighter">
        <p v-if="isEnabled" class="text-sm text-dark">
          {{ $t('Recovery is on. If you forget your password, the recovery phrase lets you set a new one on this device. A new phrase replaces the previous one right away.') }}
        </p>
        <p v-else-if="isEnabled === false" class="text-sm text-dark">
          {{ $t('Recovery is off: only your password opens the account. If you forget it, the account is lost.') }}
        </p>
      </div>

      <div class="p-5 max-w-xl">
        <RecoveryPhrase v-if="phrase" :phrase="phrase" @confirmed="confirm" />
        <div v-else-if="isEnabled !== null" class="flex flex-wrap gap-3">
          <button
            type="button"
            :disabled="isBusy"
            @click="generate"
            class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
          >
            {{ isEnabled ? $t('Create a new recovery phrase') : $t('Turn on recovery') }}
          </button>
          <button
            v-if="isEnabled"
            type="button"
            :disabled="isBusy"
            @click="isConfirmingOff = true"
            class="text-red-600 hover:bg-red-50 rounded-full font-semibold px-5 py-2 disabled:opacity-50"
          >
            {{ $t('Turn off recovery') }}
          </button>
        </div>
        <p v-if="message" class="mt-4 text-sm font-medium" :class="isError ? 'text-red-600' : 'text-green-700'" role="status">
          {{ message }}
        </p>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile" />

    <ConfirmDialog
      :show="isConfirmingOff"
      :title="$t('Turn off recovery')"
      :message="$t('Your recovery phrase stops working. If you forget your password, the account is lost.')"
      :confirm-label="$t('Turn off')"
      destructive
      @confirm="turnOff"
      @cancel="isConfirmingOff = false"
    />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {t} from "@/i18n";

export default {
  name: "SettingsRecovery",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    RecoveryPhrase: defineAsyncComponent(() => import('@/components/RecoveryPhrase.vue')),
    ConfirmDialog: defineAsyncComponent(() => import('@/components/ConfirmDialog.vue')),
  },
  data() {
    return {
      ownerProfile: warpnetService.getOwnerProfile(),
      phrase: '',
      isEnabled: null,
      isBusy: false,
      isConfirmingOff: false,
      message: '',
      isError: false,
    };
  },
  async mounted() {
    try {
      this.isEnabled = await warpnetService.isRecoveryEnabled();
    } catch (error) {
      this.message = error?.message || t('Failed to load the recovery settings');
      this.isError = true;
    }
  },
  methods: {
    async generate() {
      this.isBusy = true;
      this.message = '';
      try {
        this.phrase = await warpnetService.newRecoveryPhrase();
      } catch (error) {
        this.message = error?.message || t('Failed to create a recovery phrase');
        this.isError = true;
      } finally {
        this.isBusy = false;
      }
    },
    confirm() {
      this.phrase = '';
      this.isEnabled = true;
      this.message = t('The recovery phrase is set');
      this.isError = false;
    },
    async turnOff() {
      this.isConfirmingOff = false;
      this.isBusy = true;
      this.message = '';
      try {
        await warpnetService.deleteRecoveryPhrase();
        this.isEnabled = false;
        this.message = t('Recovery is turned off');
        this.isError = false;
      } catch (error) {
        this.message = error?.message || t('Failed to turn off recovery');
        this.isError = true;
      } finally {
        this.isBusy = false;
      }
    },
  },
};
</script>
