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
        <h1 class="text-xl font-bold ml-4">{{ $t('Devices') }}</h1>
      </div>

      <div class="px-5 py-4 border-b border-lighter">
        <p class="text-sm text-dark">
          {{ $t('Phones paired with this node by scanning its QR code. A device may read and post as you until you remove it here. Pairing survives restarts and updates of Warpnet and of the mobile app. Up to {max} devices can stay paired at once.', { max: MAX_DEVICES }) }}
        </p>
        <p class="text-sm text-dark mt-2">
          {{ $t('A removed device loses access at once and cannot pair itself back on its own, whatever it still holds. To pair it back, restart Warpnet on this computer and scan the new QR code on the device.') }}
        </p>
        <!-- The mobile apps tint their toolbar monitor with these exact colours. -->
        <p class="text-sm text-dark mt-2">
          {{ $t('A paired phone shows a monitor icon in its top bar:') }}
          <i class="fas fa-desktop mx-1" style="color: #19a341" aria-hidden="true"></i><strong>{{ $t('green') }}</strong>
          {{ $t('while it is connected to this node, directly or through a relay;') }}
          <i class="fas fa-desktop mx-1" style="color: #df1553" aria-hidden="true"></i><strong>{{ $t('red') }}</strong>
          {{ $t('while this node is unreachable — the app is closed, the computer is offline, or the network is down. The phone keeps trying to reconnect.') }}
        </p>
      </div>

      <Loader :loading="loading" />

      <div
        v-if="!loading && failed"
        class="px-5 py-6"
      >
        <p class="font-bold text-lg">{{ $t('Devices are not available') }}</p>
        <p class="text-sm text-dark">{{ $t('This node could not read its paired devices.') }}</p>
      </div>

      <div
        v-if="!loading && !failed && devices.length === 0"
        class="flex flex-col items-center justify-center pt-10 px-5"
      >
        <p class="font-bold text-lg">{{ $t('No paired devices') }}</p>
        <p class="text-sm text-dark text-center">
          {{ $t('Pair a phone from the mobile app by scanning this node\'s QR code.') }}
        </p>
      </div>

      <div
        v-for="device in devices"
        :key="device.node_id"
        class="px-5 py-4 border-b border-lighter flex items-center"
      >
        <i class="fas fa-mobile-alt fa-fw text-2xl text-dark mr-4" aria-hidden="true"></i>
        <div class="min-w-0">
          <p class="font-bold">{{ platformLabel(device.platform) }}</p>
          <p class="text-sm text-dark font-mono truncate">{{ device.node_id }}</p>
          <p class="text-sm text-dark">
            {{ $t('Paired {paired} · last seen {seen}', { paired: formatTime(device.created_at), seen: formatTime(device.last_active) }) }}
          </p>
        </div>
        <button
          @click="askRemove(device)"
          :disabled="removing === device.node_id"
          class="ml-auto shrink-0 text-red-600 hover:bg-red-50 rounded-full px-4 py-1 disabled:opacity-50"
        >
          {{ removing === device.node_id ? $t('Removing…') : $t('Remove') }}
        </button>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile" />

    <ConfirmDialog
      :show="!!pendingDevice"
      :title="$t('Remove device')"
      :message="confirmMessage"
      :confirm-label="$t('Remove')"
      destructive
      @confirm="removeDevice"
      @cancel="pendingDevice = null"
    />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {toast} from "@/lib/toast";
import {dateLocale, t} from "@/i18n";

// Mirror of database.MaxAliases — shown so the user knows why pairing a
// further device is refused.
const MAX_DEVICES = 10;

export default {
  name: "SettingsDevices",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
    ConfirmDialog: defineAsyncComponent(() => import('@/components/ConfirmDialog.vue')),
  },
  data() {
    return {
      loading: true,
      failed: false,
      ownerProfile: {},
      devices: [],
      pendingDevice: null,
      removing: '',
      MAX_DEVICES,
    };
  },
  computed: {
    confirmMessage() {
      if (!this.pendingDevice) return '';
      return t('This device loses access to your node immediately. To pair it again, restart Warpnet and scan the new QR code on it.') +
        `\n\n${this.pendingDevice.node_id}`;
    },
  },
  methods: {
    platformLabel(platform) {
      return platform || t('Mobile device');
    },
    // A device paired by an older node carries no timestamps, and Go
    // sends those as year one rather than omitting them.
    formatTime(value) {
      if (!value) return t('never');
      const date = new Date(value);
      if (isNaN(date.getTime()) || date.getFullYear() < 2000) return t('never');
      return date.toLocaleString(dateLocale());
    },
    askRemove(device) {
      this.pendingDevice = device;
    },
    async removeDevice() {
      const device = this.pendingDevice;
      this.pendingDevice = null;
      if (!device) return;

      this.removing = device.node_id;
      try {
        this.devices = await warpnetService.deleteDevice(device.node_id);
      } catch (err) {
        console.error('Failed to remove device:', err);
        toast.error(err?.message || t("Couldn't remove the device. Please try again."));
      } finally {
        this.removing = '';
      }
    },
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    try {
      this.devices = await warpnetService.getDevices();
    } catch (err) {
      console.error('Failed to load paired devices:', err);
      this.failed = true;
    } finally {
      this.loading = false;
    }
  },
};
</script>
