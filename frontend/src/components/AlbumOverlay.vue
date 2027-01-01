<!-- Warpnet - Decentralized Social Network -->
<template>
  <div
    class="fixed inset-0 bg-black bg-opacity-50 z-50 flex items-center justify-center p-4"
    role="dialog"
    aria-modal="true"
    :aria-label="$t('Edit album')"
  >
    <form class="bg-white rounded-lg w-full max-w-lg" @submit.prevent="rename">
      <h2 class="px-5 py-3 border-b border-lighter font-bold text-lg">{{ $t('Edit album') }}</h2>
      <div class="p-5">
        <label class="block text-sm text-dark">
          {{ $t('Album name') }}
          <input v-model="title" type="text" maxlength="200" class="block w-full mt-1 p-2 border border-lighter rounded text-base" />
        </label>
        <p class="text-sm text-dark mt-3">{{ $t('If you delete the album, its voice messages stay with the author without an album.') }}</p>
        <div class="flex justify-end gap-2 mt-4">
          <button type="button" class="mr-auto text-red-600 hover:underline" :disabled="isSaving" @click="remove">{{ $t('Delete album') }}</button>
          <button type="button" class="px-3 py-1 rounded-full border border-lighter hover:bg-lighter" @click="$emit('close')">{{ $t('Cancel') }}</button>
          <button
            type="submit"
            :disabled="isSaving || !title.trim()"
            class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue disabled:opacity-50"
          >{{ $t('Save') }}</button>
        </div>
      </div>
    </form>
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {dismissable} from "@/lib/modal.mixin";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";

export default {
  name: "AlbumOverlay",
  mixins: [dismissable()],
  props: {
    speaker: { type: String, required: true },
    album: { type: String, required: true },
  },
  emits: ["close", "changed"],
  data() {
    return { title: this.album, isSaving: false };
  },
  methods: {
    rename() {
      return this.change(() => warpnetService.renameAlbum({ speaker: this.speaker, album: this.album, title: this.title }));
    },
    remove() {
      return this.change(() => warpnetService.deleteAlbum({ speaker: this.speaker, album: this.album }));
    },
    async change(send) {
      if (this.isSaving) return;
      this.isSaving = true;
      try {
        await send();
        this.$emit("changed");
        this.$emit("close");
      } catch (err) {
        console.error("failed to change an album:", err);
        toast.error(err?.message || t("Failed to save"));
      } finally {
        this.isSaving = false;
      }
    },
  },
};
</script>
