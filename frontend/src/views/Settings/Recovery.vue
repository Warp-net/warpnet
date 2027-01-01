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
          {{ $t('The recovery phrase is 24 words that open this account without the password. If you forget the password, they let you set a new one on this device. They also bring the account back on a new device, unless the account is an older one: then a warning stands next to the phrase. Anyone who has the words can do the same.') }}
        </p>
      </div>

      <div class="p-5 max-w-xl">
        <p v-if="phrase && isOnlyForThisDevice" class="mb-4 text-sm font-medium text-red-600" role="alert">
          {{ $t('This phrase works only on this device: your account is older than recovery phrases, and no new device will find it by these words. To fix that, change your login and password below, then come back for the new phrase.') }}
        </p>
        <p v-else-if="phrase && isSimpleNodeId" class="mb-4 text-sm font-medium text-red-600" role="alert">
          {{ $t('Your node ID was made the old way: with it, anyone can try passwords for your account quickly. Change your login and password below to make that far slower.') }}
        </p>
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
          {{ $t('Once you change your login or password, the phrase you wrote down no longer opens this account on your devices. If someone else has it, that is not full protection: nodes that have not seen the change yet may still believe them. Change it at once and keep your node online.') }}
        </p>
        <button
          type="button"
          @click="isConfirmingChange = true"
          class="mt-3 text-red-600 hover:bg-red-50 rounded-full font-semibold px-5 py-2"
        >
          {{ $t('Change login and password') }}
        </button>
      </div>

      <div class="px-5 py-4 border-t border-lighter max-w-xl">
        <p class="font-bold">{{ $t('Bring back what is missing') }}</p>
        <p class="text-sm text-dark mt-1">
          {{ $t('If a restore did not bring everything, ask other nodes again for your tweets, images and follows. Tweets you deleted may come back. It can take up to half an hour: stay on this page.') }}
        </p>
        <ConfirmFollowings v-if="followings.length" class="mt-3" :followings="followings" @done="followings = []" />
        <label v-if="!followings.length" class="mt-3 flex items-start gap-2 text-sm">
          <input v-model="isUnsignedAllowed" type="checkbox" class="mt-1" :disabled="isRestoringMissing" />
          <span>{{ $t('Also take tweets without your signature. They are older than signatures, or forged: check your profile afterwards.') }}</span>
        </label>
        <button
          v-if="!followings.length"
          type="button"
          :disabled="isRestoringMissing"
          @click="restoreMissing"
          class="mt-3 text-blue rounded-full font-semibold px-5 py-2 hover:bg-lightblue disabled:opacity-50"
        >
          {{ isRestoringMissing ? $t('Asking other nodes…') : $t('Ask other nodes') }}
        </button>
        <p v-if="restoreMissingMessage" class="mt-3 text-sm font-medium" role="status">{{ restoreMissingMessage }}</p>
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
    ConfirmFollowings: defineAsyncComponent(() => import('@/components/ConfirmFollowings.vue')),
  },
  data() {
    return {
      ownerProfile: warpnetService.getOwnerProfile(),
      login: '',
      password: '',
      phrase: '',
      isOnlyForThisDevice: false,
      isSimpleNodeId: false,
      isRestoringMissing: false,
      restoreMissingMessage: '',
      isUnsignedAllowed: false,
      followings: [],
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
        ({ phrase: this.phrase, isOnlyForThisDevice: this.isOnlyForThisDevice, isSimpleNodeId: this.isSimpleNodeId } = await warpnetService.getRecoveryPhrase(this.login, this.password));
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
    async restoreMissing() {
      this.isRestoringMissing = true;
      this.restoreMissingMessage = '';
      try {
        const result = await warpnetService.restoreAccount(this.ownerProfile.user_id, { isUnsignedAllowed: this.isUnsignedAllowed });
        this.followings = result?.followings || [];
        this.restoreMissingMessage = t('Tweets back: {tweets}, followers back: {followers}.', {
          tweets: result?.tweets_count || 0,
          followers: result?.followers_count || 0,
        });
        if (result?.skipped_tweets_count) {
          this.restoreMissingMessage += ' ' + t('Left out without a signature: {n}.', { n: result.skipped_tweets_count });
        }
      } catch (error) {
        this.restoreMissingMessage = error?.message || t('Failed to ask other nodes');
      } finally {
        this.isRestoringMissing = false;
      }
    },
    async changePassword() {
      this.isConfirmingChange = false;
      await warpnetService.logoutUser();
      this.$router.push({ name: 'Root', query: { mode: 'change-password' } });
    },
  },
};
</script>
