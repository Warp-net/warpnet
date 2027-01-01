<!-- Warpnet - Decentralized Social Network -->
<template>
  <div class="px-3 md:px-5 py-2">
    <section v-for="group in groups" :key="group.title" class="mt-2">
      <h2 class="font-bold text-sm text-dark">{{ group.title }}</h2>
      <ul>
        <li v-for="voice in group.voices" :key="voice.audio_key" class="voice-row border-b border-lighter">
          <VoiceRow :voice="voice" :list="list">
            <template #actions>
              <AddVoiceButton v-if="isOthers(voice)" :voice="voice" />
            </template>
          </VoiceRow>
        </li>
      </ul>
    </section>
    <p class="py-4 text-sm text-dark text-center" role="status">
      <i v-if="isAsking" class="fas fa-circle-notch fa-spin mr-1" aria-hidden="true"></i>{{ state }}
    </p>
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {relistVoices} from "@/lib/voice/player";
import {isOthers} from "@/lib/voice/copies";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import AddVoiceButton from "@/components/AddVoiceButton.vue";
import VoiceRow from "@/components/VoiceRow.vue";

const TYPING_PAUSE_MS = 400;
const LIMITED_PAUSE_MS = 6000;
const MIN_LETTERS = 3;

export default {
  name: "VoiceResults",
  components: { AddVoiceButton, VoiceRow },
  props: { query: { type: String, required: true } },
  data() {
    return { near: [], network: [], isAsking: false, isLimited: false, isDone: false };
  },
  computed: {
    isLongEnough() {
      return (this.query.match(/[\p{L}\p{N}]/gu) || []).length >= MIN_LETTERS;
    },
    voices() {
      return [...this.near, ...this.network];
    },
    list() {
      return { id: `voice-search:${this.query}`, voices: this.voices, loadMore: null };
    },
    groups() {
      return [
        { title: t("Yours and your friends’"), voices: this.near },
        { title: t("In the Warpnet network"), voices: this.network },
      ].filter((group) => group.voices.length > 0);
    },
    state() {
      if (!this.query) return t("Enter what to look for");
      if (this.isLimited) return t("Too many searches in a row, continuing in a few seconds…");
      if (this.isAsking) return t("Asking other nodes…");
      if (!this.isLongEnough) return t("Type at least 3 letters to search the network");
      return this.isDone && this.voices.length === 0 ? t("Nothing found") : "";
    },
  },
  watch: {
    query: { immediate: true, handler: "start" },
  },
  beforeUnmount() {
    clearTimeout(this.timer);
    this.isGone = true;
  },
  methods: {
    isOthers,
    start() {
      clearTimeout(this.timer);
      this.isAsking = this.isLongEnough;
      this.isLimited = false;
      this.isDone = false;
      if (!this.query) {
        this.near = this.network = [];
        return;
      }
      if (this.isLongEnough) this.timer = setTimeout(() => this.search(true), TYPING_PAUSE_MS);
      this.search(false);
    },
    async search(isNetwork) {
      const {query} = this;
      const isStale = () => this.isGone || query !== this.query || (!isNetwork && this.isDone);
      try {
        const found = await warpnetService.searchVoices({query, isNetwork});
        if (isStale()) return;
        this.near = found.near;
        this.network = found.network;
        relistVoices(this.list);
        if (!isNetwork) return;
        this.isLimited = found.isLimited;
        if (found.isLimited) {
          this.timer = setTimeout(() => this.search(true), LIMITED_PAUSE_MS);
          return;
        }
      } catch (err) {
        if (isStale()) return;
        console.error("failed to search voices:", err);
        toast.error(err?.message || t("Couldn't search the voices"));
        if (!isNetwork) return;
      }
      this.isAsking = false;
      this.isDone = true;
    },
  },
};
</script>
