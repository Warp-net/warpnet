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
        <h1 class="text-xl font-bold ml-4">{{ $t('Email notifications') }}</h1>
      </div>

      <Loader :loading="loading" />

      <form v-if="!loading" @submit.prevent="save" class="p-5 space-y-4 max-w-xl">
        <label class="flex items-center">
          <input type="checkbox" v-model="settings.email_enabled" class="mr-2" />
          <span class="font-bold">{{ $t('Enable email notifications') }}</span>
        </label>

        <label class="block">
          <span class="font-bold">{{ $t('Recipient email') }}</span>
          <input
            type="email"
            v-model="settings.recipient"
            :required="settings.email_enabled"
            placeholder="you@example.com"
            class="mt-1 w-full rounded border border-lighter bg-white p-2"
          />
        </label>

        <fieldset class="border border-lighter rounded p-4 space-y-3">
          <legend class="font-bold px-1">{{ $t('SMTP server') }}</legend>
          <p class="text-sm text-dark">
            {{ $t('Warpnet sends email through your own SMTP account. Credentials are stored only on this device, inside the encrypted local database.') }}
          </p>
          <label class="block">
            <span class="font-bold">{{ $t('Host') }}</span>
            <input type="text" v-model="settings.smtp_host" placeholder="smtp.example.com"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <label class="block">
            <span class="font-bold">{{ $t('Port') }}</span>
            <input type="number" v-model.number="settings.smtp_port" placeholder="587"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <label class="block">
            <span class="font-bold">{{ $t('Username') }}</span>
            <input type="text" v-model="settings.smtp_username" autocomplete="off"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <label class="block">
            <span class="font-bold">{{ $t('Password') }}</span>
            <input type="password" v-model="settings.smtp_password" autocomplete="new-password"
                   class="mt-1 w-full rounded border border-lighter bg-white p-2" />
          </label>
          <label class="flex items-center">
            <input type="checkbox" v-model="settings.smtp_use_tls" class="mr-2" />
            <span class="font-bold">{{ $t('Use implicit TLS (port 465)') }}</span>
          </label>
          <p class="text-sm text-dark">{{ $t('Emails are sent from noreply@warpnet.site.') }}</p>
        </fieldset>

        <fieldset class="border border-lighter rounded p-4 space-y-2">
          <legend class="font-bold px-1">{{ $t('Email me about') }}</legend>
          <label v-for="t in types" :key="t.key" class="flex items-center">
            <input type="checkbox" v-model="settings.types[t.key]" class="mr-2" />
            <span>{{ $t(t.label) }}</span>
          </label>
        </fieldset>

        <button
          type="submit"
          :disabled="saving"
          class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
        >
          {{ saving ? $t('Saving…') : $t('Save') }}
        </button>
        <p v-if="savedMessage" class="text-sm font-medium" :class="saveError ? 'text-red-600' : 'text-green-700'">
          <i :class="saveError ? 'fas fa-exclamation-circle' : 'fas fa-check-circle'" aria-hidden="true"></i>
          {{ savedMessage }}
        </p>
      </form>
    </div>
    <DefaultRightBar :profile="ownerProfile" />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";

export default {
  name: "SettingsNotifications",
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
      types: [
        { key: 'follow', label: 'New followers' },
        { key: 'reaction', label: 'Reactions to your tweets' },
        { key: 'retweet', label: 'Retweets and quotes' },
        { key: 'reply', label: 'Replies to your tweets' },
        { key: 'mention', label: 'Mentions of you' },
        { key: 'message', label: 'Direct messages' },
        { key: 'moderation', label: 'Moderation results' },
        { key: 'new_user', label: 'New user discovered' },
        { key: 'account_restored', label: 'Your account restored on another device' },
        { key: 'order_limit', label: 'A buyer reaching the hourly order limit' },
      ],
      settings: {
        email_enabled: false,
        recipient: '',
        smtp_host: '',
        smtp_port: 587,
        smtp_username: '',
        smtp_password: '',
        smtp_use_tls: false,
        types: {},
      },
    };
  },
  methods: {
    async save() {
      this.saving = true;
      this.savedMessage = '';
      this.saveError = false;
      try {
        await warpnetService.updateNotificationSettings(this.settings);
        this.savedMessage = t('Settings saved');
      } catch (err) {
        console.error('Failed to save notification settings:', err);
        this.savedMessage = t('Failed to save');
        this.saveError = true;
        toast.error(err?.message || t('Failed to save notification settings.'));
      } finally {
        this.saving = false;
        if (this._savedTimer) clearTimeout(this._savedTimer);
        this._savedTimer = setTimeout(() => { this.savedMessage = ''; }, 3000);
      }
    },
  },
  beforeUnmount() {
    if (this._savedTimer) clearTimeout(this._savedTimer);
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    try {
      const saved = await warpnetService.getNotificationSettings();
      if (saved && typeof saved === 'object') {
        this.settings = {
          email_enabled: !!saved.email_enabled,
          recipient: saved.recipient || '',
          smtp_host: saved.smtp_host || '',
          smtp_port: saved.smtp_port || 587,
          smtp_username: saved.smtp_username || '',
          smtp_password: saved.smtp_password || '',
          smtp_use_tls: !!saved.smtp_use_tls,
          types: saved.types || {},
        };
      }
    } catch (err) {
      console.error('Failed to load notification settings:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
