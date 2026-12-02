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
        <h1 class="text-xl font-bold ml-4">{{ $t('Preferences') }}</h1>
      </div>

      <Loader :loading="loading" />

      <form v-if="!loading" @submit.prevent="save" class="p-5 space-y-4 max-w-xl">
        <label class="block">
          <span class="font-bold">{{ $t('Language') }}</span>
          <select
            v-model="prefs.language"
            @change="changeLanguage"
            class="mt-1 w-full rounded border border-lighter bg-white p-2"
          >
            <option v-for="l in locales" :key="l.code" :value="l.code">{{ l.label }}</option>
          </select>
          <span class="text-sm text-dark">{{ $t('Interface language and the default language of your posts') }}</span>
        </label>
        <label class="block">
          <span class="font-bold">{{ $t('Default visibility') }}</span>
          <select v-model="prefs.privacy" class="mt-1 w-full rounded border border-lighter bg-white p-2">
            <option value="public">{{ $t('Public') }}</option>
            <option value="unlisted">{{ $t('Unlisted') }}</option>
            <option value="private">{{ $t('Followers only') }}</option>
            <option value="direct">{{ $t('Direct') }}</option>
          </select>
        </label>
        <label class="flex items-center">
          <input type="checkbox" v-model="prefs.sensitive" class="mr-2" />
          <span class="font-bold">{{ $t('Mark media as sensitive by default') }}</span>
        </label>
        <label class="flex items-start">
          <input type="checkbox" v-model="prefs.dataSaver" class="mr-2 mt-1" />
          <span>
            <span class="font-bold">{{ $t('Data saver') }}</span>
            <span class="block text-sm text-dark">
              {{ $t('Never download a video until you press play. Videos in the timeline already wait for a tap; this extends that to opened posts too.') }}
            </span>
          </span>
        </label>
        <label class="flex items-start">
          <input type="checkbox" v-model="prefs.strangerMedia" class="mr-2 mt-1" />
          <span>
            <span class="font-bold">{{ $t('Show media from unfamiliar authors') }}</span>
            <span class="block text-sm text-dark">
              {{ $t('Images and videos from people outside your circle wait for a tap and are not downloaded until then. Your circle is who you follow and the mutuals of your mutual follows. Stored on this device only.') }}
            </span>
          </span>
        </label>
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
import {LOCALES, locale, setLocale, t} from "@/i18n";

export default {
  name: "SettingsPreferences",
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
      locales: LOCALES,
      prefs: { privacy: 'public', sensitive: false, language: locale.value, dataSaver: false, strangerMedia: false },
    };
  },
  methods: {
    changeLanguage() {
      setLocale(this.prefs.language);
    },
    async save() {
      this.saving = true;
      this.savedMessage = '';
      this.saveError = false;
      try {
        warpnetService.cacheStrangerMediaShown(this.prefs.strangerMedia);
        await warpnetService.updateAccountSource(this.prefs);
        this.savedMessage = t('Saved');
      } catch (err) {
        console.error('Failed to save preferences:', err);
        this.savedMessage = t('Failed to save');
        this.saveError = true;
        toast.error(err?.message || t('Failed to save preferences. Please try again.'));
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
    this.prefs.strangerMedia = warpnetService.isStrangerMediaShown();
    try {
      const profile = await warpnetService.getProfile(this.ownerProfile?.user_id);
      const meta = profile?.metadata;
      if (meta) {
        this.prefs.privacy = meta.privacy || 'public';
        this.prefs.sensitive = meta.sensitive === 'true';
        this.prefs.dataSaver = meta.data_saver === 'true';
        warpnetService.cacheDataSaver(this.prefs.dataSaver);
      }
    } catch (err) {
      console.error('Failed to load preferences:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
