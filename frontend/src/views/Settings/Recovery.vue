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
          {{ $t('The recovery phrase is 24 words that open this account without the password. If you forget the password, they let you set a new one on this device, or bring the account back on a new one. Anyone who has them can do the same.') }}
        </p>
      </div>

      <div class="p-5 max-w-xl">
        <RecoveryPhrase v-if="phrase" :phrase="phrase" @confirmed="confirm" />
        <form v-else @submit.prevent="show" class="space-y-4">
          <label class="block">
            <span class="font-bold">{{ $t('Login') }}</span>
            <input v-model="login" type="text" autocomplete="username"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <label class="block">
            <span class="font-bold">{{ $t('Password') }}</span>
            <input v-model="password" type="password" autocomplete="current-password"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <button
            type="submit"
            :disabled="isBusy || !login || !password"
            class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
          >
            {{ $t('Show the recovery phrase') }}
          </button>
        </form>
        <p v-if="message" class="mt-4 text-sm font-medium" :class="isError ? 'text-red-600' : 'text-green-700'" role="status">
          {{ message }}
        </p>
      </div>

      <div class="px-5 py-4 border-t border-lighter max-w-xl">
        <p class="font-bold">{{ $t('Turn off recovery') }}</p>
        <p class="text-sm text-dark mt-1">
          {{ $t('A phrase you wrote down stops working once you change your login or password.') }}
        </p>
        <button
          type="button"
          @click="isConfirmingChange = true"
          class="mt-3 text-red-600 hover:bg-red-50 rounded-full font-semibold px-5 py-2"
        >
          {{ $t('Change login and password') }}
        </button>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile" />

    <ConfirmDialog
      :show="isConfirmingChange"
      :title="$t('Change login and password')"
      :message="$t('The login and password can only change while the account is closed. You are signed out and set new ones on the login screen. Your node gets a new ID with them: paired phones have to pair again, and nodes that have not updated yet will not recognize it until they do.')"
      :confirm-label="$t('Sign out')"
      destructive
      @confirm="changePassword"
      @cancel="isConfirmingChange = false"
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
      login: '',
      password: '',
      phrase: '',
      isBusy: false,
      isConfirmingChange: false,
      message: '',
      isError: false,
    };
  },
  methods: {
    async show() {
      if (this.isBusy) {
        return; // Enter still submits the form while the button is disabled
      }
      this.isBusy = true;
      this.message = '';
      try {
        this.phrase = await warpnetService.getRecoveryPhrase(this.login, this.password);
        this.login = '';
        this.password = '';
      } catch (error) {
        this.message = error?.message || t('Failed to get the recovery phrase');
        this.isError = true;
      } finally {
        this.isBusy = false;
      }
    },
    confirm() {
      this.phrase = '';
      this.message = t('Recovery is on: keep the words offline');
      this.isError = false;
    },
    async changePassword() {
      this.isConfirmingChange = false;
      await warpnetService.logoutUser();
      this.$router.push({ name: 'Root', query: { mode: 'change-password' } });
    },
  },
};
</script>
