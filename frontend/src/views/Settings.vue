<!-- Warpnet - Decentralized Social Network -->
<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div class="w-full h-full overflow-y-scroll no-scrollbar">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <button
          @click="$router.push({ name: 'Home' })"
          class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue"
          :aria-label="$t('Back')"
        >
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Settings') }}</h1>
      </div>
      <nav class="flex flex-col">
        <button
          v-for="item in items"
          :key="item.name"
          @click="$router.push({ name: item.name })"
          class="text-left px-5 py-4 border-b border-lighter hover:bg-lightest flex items-center"
        >
          <i :class="['fa-fw mr-4 text-dark', item.icon]" aria-hidden="true"></i>
          <div>
            <p class="font-bold">{{ item.label }}</p>
            <p class="text-sm text-dark">{{ item.hint }}</p>
          </div>
          <i class="fas fa-chevron-right ml-auto text-dark text-sm"></i>
        </button>
        <button
          @click="showImportModal = true"
          class="text-left px-5 py-4 border-b border-lighter hover:bg-lightest flex items-center"
        >
          <i class="fa-fw mr-4 text-dark fas fa-file-import" aria-hidden="true"></i>
          <div>
            <p class="font-bold">{{ $t('Import tweets from X') }}</p>
            <p class="text-sm text-dark">{{ $t('Import your original tweets and photos from an X archive') }}</p>
          </div>
          <i class="fas fa-chevron-right ml-auto text-dark text-sm"></i>
        </button>
      </nav>
    </div>
    <DefaultRightBar :profile="ownerProfile" />

    <ImportTweetsModal
        :show="showImportModal"
        @close="showImportModal = false"
    />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {currencyIcon, t} from "@/i18n";

export default {
  name: "Settings",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    ImportTweetsModal: defineAsyncComponent(() => import('@/components/ImportTweetsModal.vue')),
  },
  data() {
    return {
      ownerProfile: {},
      showImportModal: false,
      isDemo: true,
    };
  },
  computed: {
    items() {
      return [
        { name: 'SettingsPreferences', label: t('Preferences'), hint: t('Language, data saver, unfamiliar media'), icon: 'fas fa-sliders-h' },
        { name: 'SettingsRating', label: t('Node rating'), hint: t('How the network rates your node'), icon: 'fas fa-heartbeat' },
        { name: 'SettingsDevices', label: t('Devices'), hint: t('Phones paired with this node'), icon: 'fas fa-mobile-alt' },
        ...(warpnetService.isDesktopNode()
          ? [{ name: 'SettingsScreenLock', label: t('Screen lock'), hint: t('PIN and auto-lock when you are away'), icon: 'fas fa-lock' }]
          : []),
        ...(this.isDemo
          ? []
          : [{ name: 'SettingsRecovery', label: t('Recovery phrase'), hint: t('Words that let you set a new login and password'), icon: 'fas fa-key' }]),
        ...(this.isDemo
          ? []
          : [{ name: 'SettingsData', label: t('Where is my data?'), hint: warpnetService.isDesktopNode() ? t('Data folder, export and import') : t('Data folder'), icon: 'fas fa-folder-open' }]),
        { name: 'SettingsBlocks', label: t('Blocked users'), hint: t('Users you have blocked'), icon: 'fas fa-ban' },
        { name: 'SettingsMutes', label: t('Muted users'), hint: t('Users you have muted'), icon: 'fas fa-volume-mute' },
        { name: 'SettingsFilters', label: t('Filters'), hint: t('Hide tweets matching keywords'), icon: 'fas fa-filter' },
        { name: 'SettingsNotifications', label: t('Email notifications'), hint: t('Send notifications to your email'), icon: 'fas fa-envelope' },
        { name: 'SettingsGateway', label: t('Bridge gateway'), hint: t('Link to other social networks (advanced)'), icon: 'fas fa-network-wired' },
        { name: 'SettingsSponsored', label: t('Sponsored tweets'), hint: t('Deposit your buyers must keep'), icon: currencyIcon() },
        { name: 'SettingsRateLimiting', label: t('Rate limiting'), hint: t('Connection limits (advanced)'), icon: 'fas fa-tachometer-alt' },
        { name: 'SettingsNetwork', label: t('Network'), hint: t('Connection address and entry points (advanced)'), icon: 'fas fa-server' },
        { name: 'SettingsMeshtastic', label: t('Meshtastic'), hint: t('Radio board that helps reach nodes behind NAT (advanced)'), icon: 'fas fa-broadcast-tower' },
        { name: 'SettingsWallet', label: t('Wallet'), hint: t('Turn the wallet on, payment settings'), icon: 'fas fa-wallet' },
      ];
    },
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    this.isDemo = await warpnetService.isDemo();
  },
};
</script>
