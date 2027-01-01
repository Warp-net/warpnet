<!-- Warpnet - Decentralized Social Network -->
<template>
  <div
    class="fixed inset-0 bg-black bg-opacity-50 z-50 flex items-center justify-center p-4"
    role="dialog"
    aria-modal="true"
    :aria-label="$t('Attach voice messages')"
    @click.self="close"
  >
    <div class="bg-white text-black rounded-lg w-full max-w-lg flex flex-col">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <h2 class="font-bold text-lg">{{ $t('Attach voice messages') }}</h2>
        <button type="button" class="ml-auto text-dark hover:text-black" :aria-label="$t('Close')" @click="close">
          <i class="fas fa-times" aria-hidden="true"></i>
        </button>
      </div>
      <div class="p-5">
        <div class="flex items-center justify-between">
          <p class="text-sm text-dark">{{ $t('Chosen: {n} of {max}', { n: chosen.length, max: maxAttachedVoices }) }}</p>
          <button type="button" class="text-sm text-blue hover:underline disabled:opacity-50" :disabled="isFull" @click="isUploading = true">
            <i class="fas fa-plus text-xs mr-1" aria-hidden="true"></i>{{ $t('Upload mp3') }}
          </button>
        </div>
        <ul class="picker-list mt-2 overflow-y-auto border border-lighter rounded" @scroll="onScroll">
          <li v-for="voice in voicesToChoose" :key="voice.id">
            <label class="flex items-center gap-3 px-3 py-2 cursor-pointer hover:bg-lightblue" :class="{ 'opacity-50': isFull && !isChosen(voice) }">
              <input type="checkbox" :checked="isChosen(voice)" :disabled="isFull && !isChosen(voice)" @change="toggle(voice)" />
              <span class="flex-1 min-w-0 truncate"><template v-if="voice.speaker"><b>{{ voice.speaker }}</b> — </template>{{ voice.title }}</span>
              <span class="text-sm text-dark tabular-nums">{{ formatDuration(voice.duration_ms / 1000) }}</span>
            </label>
          </li>
          <li v-if="isLoading" class="py-3 text-center text-dark" role="status" :aria-label="$t('Loading')">
            <i class="fas fa-circle-notch fa-spin" aria-hidden="true"></i>
          </li>
          <li v-else-if="voicesToChoose.length === 0" class="px-3 py-3 text-sm text-dark">{{ $t('No voices yet') }}</li>
        </ul>
        <div class="flex justify-end gap-2 mt-4">
          <button type="button" class="px-3 py-1 rounded-full border border-lighter hover:bg-lighter" @click="close">{{ $t('Cancel') }}</button>
          <button
            type="button"
            class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue"
            @click="$emit('chosen', chosen)"
          >{{ $t('Attach') }}</button>
        </div>
      </div>
    </div>
    <VoiceOverlay v-if="isUploading" @close="isUploading = false" @saved="onUploaded" />
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {maxAttachedVoices} from "@/lib/voice/attached";
import {dismissable} from "@/lib/modal.mixin";
import {formatDuration, withoutRepeats} from "@/lib/voice/player";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import VoiceOverlay from "@/components/VoiceOverlay.vue";

const SCROLL_RESERVE_PX = 100;

export default {
  name: "AttachVoicesOverlay",
  mixins: [dismissable({ handler: "close" })],
  components: { VoiceOverlay },
  props: {
    voices: { type: Array, required: true },
  },
  emits: ["close", "chosen"],
  data() {
    return { chosen: [...this.voices], own: [], offset: 0, hasMore: true, isLoading: false, isUploading: false, maxAttachedVoices };
  },
  computed: {
    isFull() {
      return this.chosen.length >= maxAttachedVoices;
    },
    voicesToChoose() {
      return this.own.filter((v) => !v.is_copying);
    },
  },
  created() {
    this.loadMore();
  },
  methods: {
    formatDuration,
    close() {
      if (!this.isUploading) this.$emit("close");
    },
    isChosen(voice) {
      return this.chosen.some((v) => v.id === voice.id);
    },
    toggle(voice) {
      this.chosen = this.isChosen(voice) ? this.chosen.filter((v) => v.id !== voice.id) : [...this.chosen, voice];
    },
    onUploaded(voice) {
      this.own = withoutRepeats([voice], this.own);
      if (!voice.is_copying && !this.isChosen(voice) && !this.isFull) this.toggle(voice);
    },
    onScroll({ target }) {
      if (target.scrollHeight - target.scrollTop - target.clientHeight < SCROLL_RESERVE_PX) this.loadMore();
    },
    async loadMore() {
      if (this.isLoading || !this.hasMore) return;
      this.isLoading = true;
      try {
        const page = await warpnetService.getVoices({ userId: warpnetService.getOwnerProfile()?.user_id, offset: this.offset });
        this.offset += page.voices.length;
        this.own = withoutRepeats(this.own, page.voices);
        this.hasMore = page.hasMore && page.voices.length > 0;
      } catch (err) {
        this.hasMore = false;
        toast.error(err?.message || t("Couldn't load the voices"));
      } finally {
        this.isLoading = false;
      }
    },
  },
};
</script>

<style scoped>
.picker-list {
  height: 40vh;
}
</style>
