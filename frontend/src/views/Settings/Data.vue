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
        <h1 class="text-xl font-bold ml-4">{{ $t('Where is my data?') }}</h1>
      </div>

      <div class="p-5 space-y-5 max-w-xl">
        <section class="space-y-2">
          <p>{{ $t('Everything your node keeps, from your profile and tweets to messages and settings, is stored on this computer in this folder:') }}</p>
          <p class="bg-lightest rounded px-3 py-2 font-mono text-sm break-all select-all">{{ location || '…' }}</p>
        </section>

        <section class="space-y-2">
          <h2 class="font-bold">{{ $t('Export') }}</h2>
          <p class="text-sm text-dark">{{ $t('Save a copy of your data to a .zip archive, for a backup or to move to another computer.') }}</p>
          <button
            type="button"
            :disabled="isBusy"
            @click="exportData"
            class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
          >
            <i class="fas fa-file-export mr-1" aria-hidden="true"></i>
            {{ isExporting ? $t('Exporting…') : $t('Export archive') }}
          </button>
          <p v-if="exportedPath" class="text-sm font-medium text-green-700 break-all">
            <i class="fas fa-check-circle" aria-hidden="true"></i>
            {{ $t('Saved to {path}', { path: exportedPath }) }}
          </p>
        </section>

        <section class="space-y-2">
          <h2 class="font-bold">{{ $t('Import') }}</h2>
          <p class="text-sm text-dark">{{ $t('Replace the data on this computer with an exported archive. Warpnet restarts; then sign in with the username and password of the imported account. Your current data stays next to it, in a folder with the date in its name.') }}</p>
          <div v-if="isImportConfirming" class="flex flex-wrap items-center gap-3">
            <span class="font-semibold">{{ $t('Warpnet will restart. Continue?') }}</span>
            <button
              type="button"
              @click="chooseArchive"
              class="text-white bg-red-600 rounded-full font-semibold px-5 py-2 hover:bg-red-700"
            >{{ $t('Choose archive') }}</button>
            <input ref="archiveInput" type="file" accept=".zip,application/zip" class="hidden" @change="onArchivePicked" />
            <button
              type="button"
              @click="isImportConfirming = false"
              class="text-blue font-semibold hover:underline"
            >{{ $t('Cancel') }}</button>
          </div>
          <button
            v-else
            type="button"
            :disabled="isBusy"
            @click="isImportConfirming = true"
            class="text-blue border border-blue rounded-full font-semibold px-5 py-2 hover:bg-lightblue disabled:opacity-50"
          >
            <i class="fas fa-file-import mr-1" aria-hidden="true"></i>
            {{ $t('Import archive') }}
          </button>
        </section>

        <section class="space-y-2 border border-red-600 rounded-lg p-4">
          <h2 class="font-bold text-red-600">{{ $t('Delete data') }}</h2>
          <p class="text-sm text-dark">{{ $t('Erase everything your node keeps on this computer, including the folders left by earlier imports. This cannot be undone: export an archive first if you may need the data. Warpnet restarts as on the first launch.') }}</p>
          <form v-if="isDeleteConfirming" class="space-y-2" @submit.prevent="deleteData">
            <label for="delete-confirmation" class="block text-sm">{{ $t('To confirm, type your username in full:') }}</label>
            <p class="font-mono font-bold select-all break-all">{{ ownerUsername }}</p>
            <input
              id="delete-confirmation"
              v-model="deleteConfirmation"
              type="text"
              autocomplete="off"
              spellcheck="false"
              class="w-full bg-lightest rounded px-3 py-2 font-mono text-sm border border-lighter focus:outline-none focus:border-red-600"
            />
            <div class="flex flex-wrap items-center gap-3">
              <button
                type="submit"
                :disabled="!isDeleteConfirmed || isBusy"
                class="text-white bg-red-600 rounded-full font-semibold px-5 py-2 hover:bg-red-700 disabled:opacity-50"
              >{{ isDeleting ? $t('Deleting…') : $t('Delete my data') }}</button>
              <button
                type="button"
                @click="cancelDelete"
                class="text-blue font-semibold hover:underline"
              >{{ $t('Cancel') }}</button>
            </div>
          </form>
          <button
            v-else
            type="button"
            :disabled="isBusy || !ownerUsername"
            @click="isDeleteConfirming = true"
            class="text-red-600 border border-red-600 rounded-full font-semibold px-5 py-2 hover:bg-red-600 hover:text-white disabled:opacity-50"
          >
            <i class="fas fa-trash-alt mr-1" aria-hidden="true"></i>
            {{ $t('Delete data') }}
          </button>
        </section>

        <p v-if="isRestarting" class="text-sm font-medium">
          <i class="fas fa-sync-alt fa-spin" aria-hidden="true"></i>
          {{ $t('Warpnet is restarting…') }}
        </p>

        <p v-if="errorMessage" class="text-sm font-medium text-red-600">
          <i class="fas fa-exclamation-circle" aria-hidden="true"></i>
          {{ errorMessage }}
        </p>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile">
      <div role="note" class="bg-yellow-100 border border-yellow-400 text-yellow-800 rounded-lg px-4 py-3">
        <p class="font-bold mb-1"><i class="fas fa-exclamation-triangle mr-1" aria-hidden="true"></i>{{ $t('Your data is encrypted') }}</p>
        <p>{{ $t('The folder and the archives you export are encrypted with your username and password. They open only in a Warpnet node.') }}</p>
      </div>
    </DefaultRightBar>
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {t} from "@/i18n";
import {connection} from "@/lib/connection";

const RESTART_POLL_MS = 1000;
const RESTART_TIMEOUT_MS = 2 * 60 * 1000;

async function pollUntil(check) {
  const deadline = Date.now() + RESTART_TIMEOUT_MS;
  while (Date.now() < deadline) {
    if (await check()) {
      return;
    }
    await new Promise((resolve) => setTimeout(resolve, RESTART_POLL_MS));
  }
}

export default {
  name: "SettingsData",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
  },
  data() {
    return {
      ownerProfile: {},
      location: '',
      exportedPath: '',
      errorMessage: '',
      isExporting: false,
      isImporting: false,
      isImportConfirming: false,
      isDeleteConfirming: false,
      isDeleting: false,
      isRestarting: false,
      deleteConfirmation: '',
    };
  },
  computed: {
    isBusy() {
      return this.isExporting || this.isImporting || this.isDeleting || this.isRestarting;
    },
    ownerUsername() {
      return this.ownerProfile?.username || '';
    },
    isDeleteConfirmed() {
      return this.ownerUsername !== '' && this.deleteConfirmation.trim() === this.ownerUsername;
    },
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    this.location = await warpnetService.dataLocation();
  },
  methods: {
    async exportData() {
      this.isExporting = true;
      this.exportedPath = '';
      this.errorMessage = '';
      try {
        this.exportedPath = await warpnetService.exportData();
      } catch (e) {
        this.errorMessage = t('Export failed: {error}', { error: e?.message || e });
      } finally {
        this.isExporting = false;
      }
    },
    chooseArchive() {
      if (warpnetService.isDesktopNode()) {
        this.importData();
        return;
      }
      this.$refs.archiveInput.click();
    },
    onArchivePicked(e) {
      const file = e.target.files?.[0];
      e.target.value = '';
      if (file) {
        this.importData(file);
      }
    },
    async awaitRestart() {
      if (warpnetService.isDesktopNode()) {
        return;
      }
      this.isRestarting = true;
      await pollUntil(() => connection.status !== 'online');
      await pollUntil(() => warpnetService.isFirstRun().then(() => true, () => false));
      await warpnetService.logoutUser();
      window.location.replace('/');
    },
    async importData(file) {
      this.isImportConfirming = false;
      this.isImporting = true;
      this.errorMessage = '';
      try {
        await warpnetService.importData(file);
        await this.awaitRestart();
      } catch (e) {
        this.errorMessage = t('Import failed: {error}', { error: e?.message || e });
      } finally {
        this.isImporting = false;
      }
    },
    cancelDelete() {
      this.isDeleteConfirming = false;
      this.deleteConfirmation = '';
    },
    async deleteData() {
      if (!this.isDeleteConfirmed) {
        return;
      }
      this.isDeleting = true;
      this.errorMessage = '';
      try {
        await warpnetService.deleteData();
        await this.awaitRestart();
      } catch (e) {
        this.errorMessage = t('Deleting data failed: {error}', { error: e?.message || e });
      } finally {
        this.isDeleting = false;
      }
    },
  },
};
</script>
