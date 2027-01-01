<!-- Warpnet - Decentralized Social Network -->
<template>
  <div
    class="fixed inset-0 bg-black bg-opacity-50 z-50 flex items-center justify-center p-4"
    role="dialog"
    aria-modal="true"
    :aria-label="heading"
  >
    <div class="bg-white rounded-lg w-full max-w-lg flex flex-col">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <h2 class="font-bold text-lg">{{ heading }}</h2>
        <button type="button" class="ml-auto text-dark hover:text-black" :aria-label="$t('Close')" @click="cancel">
          <i class="fas fa-times" aria-hidden="true"></i>
        </button>
      </div>

      <div v-if="!draft" class="p-5">
        <input ref="file" type="file" accept=".mp3,audio/mpeg" class="hidden" data-testid="voice-file" @change="onFile" />
        <button
          type="button"
          class="text-white bg-blue rounded-full font-semibold px-4 py-2 hover:bg-darkblue"
          @click="$refs.file.click()"
        >{{ $t('Choose a file') }}</button>
        <ul class="text-sm text-dark mt-4 list-disc pl-5">
          <li>{{ $t('Only mp3, up to 36 MB') }}</li>
          <li>{{ $t('The author and the title are filled in from the file name, you can correct them') }}</li>
        </ul>
      </div>

      <form v-else class="p-5" @submit.prevent="save">
        <p v-if="fileName" class="text-sm text-dark truncate mb-3">{{ fileName }}</p>
        <label class="block text-sm text-dark">
          {{ $t('Author') }}
          <input v-model="draft.speaker" type="text" maxlength="200" class="voice-field" @input="touched.speaker = true" />
        </label>
        <p v-if="!isUploading && !draft.speaker.trim()" class="text-sm mt-1 text-[#7a5f22] dark:text-darktheme-gold" role="status">
          {{ $t('Enter the author, otherwise the voice message goes to “No author”') }}
        </p>
        <label class="block text-sm text-dark mt-3">
          {{ $t('Title') }}
          <input v-model="draft.title" type="text" maxlength="200" class="voice-field" @input="touched.title = true" />
        </label>
        <label class="block text-sm text-dark mt-3">
          {{ $t('Album (optional)') }}
          <input v-model="draft.album" type="text" maxlength="200" class="voice-field" />
        </label>
        <div class="flex items-center justify-end gap-2 mt-4">
          <p v-if="isUploading" class="mr-auto text-sm text-dark" role="status">
            <i class="fas fa-circle-notch fa-spin mr-1" aria-hidden="true"></i>{{ $t('Uploading…') }}
          </p>
          <button type="button" class="px-3 py-1 rounded-full border border-lighter hover:bg-lighter" @click="cancel">{{ $t('Cancel') }}</button>
          <button
            type="submit"
            :disabled="isUploading || isSaving || !draft.title.trim()"
            class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue disabled:opacity-50"
          >{{ isSaving ? $t('Saving…') : $t('Save') }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {nameFromFile} from "@/lib/voice/groups";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import {dismissable} from "@/lib/modal.mixin";

const MAX_VOICE_BYTES = 36 * 1024 * 1024;

const toDraft = (voice) => ({speaker: voice.speaker || "", title: voice.title || "", album: voice.album || ""});

export default {
  name: "VoiceOverlay",
  mixins: [dismissable({handler: "cancel"})],
  props: {
    voice: { type: Object, default: null },
  },
  emits: ["close", "saved"],
  data() {
    return {
      stored: this.voice,
      draft: this.voice ? toDraft(this.voice) : null,
      touched: {},
      fileName: "",
      isUploading: false,
      isSaving: false,
      isDone: false,
    };
  },
  computed: {
    heading() {
      return this.voice ? t("Edit the voice message") : t("New voice message");
    },
  },
  methods: {
    async onFile(event) {
      const file = event.target.files?.[0];
      event.target.value = "";
      if (!file) return;
      if (file.size > MAX_VOICE_BYTES) {
        toast.error(t("The voice message is too large: 36 MB is the maximum"));
        return;
      }
      this.fileName = file.name;
      this.touched = {};
      this.draft = {...nameFromFile(file.name), album: ""};
      this.isUploading = true;
      try {
        const {voice, isDuplicate} = await warpnetService.uploadVoice(file);
        if (isDuplicate) {
          if (this.isDone) return;
          toast.info(t("This voice message is already in your voices"));
          this.$emit("saved", voice);
          this.close();
          return;
        }
        this.stored = voice;
        if (this.isDone) {
          await this.discard();
          return;
        }
        const named = toDraft(voice);
        for (const field of ["speaker", "title"]) {
          if (!this.touched[field]) this.draft[field] = named[field];
        }
      } catch (err) {
        console.error("voice upload failed:", err);
        this.draft = null;
        if (!this.isDone) toast.error(err?.message || t("Couldn't upload the voice message"));
      } finally {
        this.isUploading = false;
      }
    },
    async save() {
      if (this.isSaving || this.isUploading) return;
      this.isSaving = true;
      try {
        const voice = await warpnetService.editVoice({id: this.stored.id, ...this.draft});
        this.$emit("saved", voice);
        this.close();
      } catch (err) {
        console.error("voice edit failed:", err);
        toast.error(err?.message || t("Failed to save"));
      } finally {
        this.isSaving = false;
      }
    },
    async cancel() {
      if (this.isSaving || this.isDone) return;
      this.close();
      if (!this.voice && this.stored) await this.discard();
    },
    async discard() {
      try {
        await warpnetService.deleteVoice(this.stored.id);
      } catch (err) {
        console.warn("failed to drop a cancelled voice:", err);
      }
    },
    close() {
      this.isDone = true;
      this.$emit("close");
    },
  },
};
</script>

<style scoped>
.voice-field {
  display: block;
  width: 100%;
  margin-top: 0.25rem;
  padding: 0.5rem;
  border-width: 1px;
  border-radius: 0.25rem;
  font-size: 1rem;
}
</style>
