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
        <p class="text-sm text-dark">
          {{ $t('If you forget your password, the recovery phrase lets you set a new one on this device. A new phrase replaces the previous one right away.') }}
        </p>
      </div>

      <div class="p-5 max-w-xl">
        <RecoveryPhrase v-if="phrase" :phrase="phrase" @confirmed="confirm" />
        <button
          v-else
          type="button"
          :disabled="isBusy"
          @click="generate"
          class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
        >
          {{ $t('Create a new recovery phrase') }}
        </button>
        <p v-if="message" class="mt-4 text-sm font-medium" :class="isError ? 'text-red-600' : 'text-green-700'" role="status">
          {{ message }}
        </p>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile" />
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
  },
  data() {
    return {
      ownerProfile: warpnetService.getOwnerProfile(),
      phrase: '',
      isBusy: false,
      message: '',
      isError: false,
    };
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
      this.message = t('The recovery phrase is set');
      this.isError = false;
    },
  },
};
</script>
