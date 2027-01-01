<!-- Warpnet - Decentralized Social Network -->
<template>
  <p v-if="voice" class="flex items-center gap-2 text-sm mb-1 min-w-0" data-testid="voice-status">
    <i class="fas fa-headphones text-dark" aria-hidden="true"></i>
    <button
      type="button"
      class="truncate text-left flat-btn hover:underline"
      :aria-label="isPlaying ? $t('Pause') : $t('Play {name}', { name: nameOf(voice) })"
      :title="$t('Is listening to this now')"
      @click="playVoice(voice, { id: `status:${userId}`, voices: [voice], loadMore: null })"
    >{{ nameOf(voice) }}</button>
    <AddVoiceButton v-if="isOthers(voice)" :voice="voice" />
  </p>
</template>

<script>
import {warpnetService} from "@/service/service";
import {nameOf, player, playVoice} from "@/lib/voice/player";
import {isOthers} from "@/lib/voice/copies";
import AddVoiceButton from "@/components/AddVoiceButton.vue";

const REFRESH_MS = 30_000;

export default {
  name: "VoiceStatus",
  components: { AddVoiceButton },
  props: {
    userId: { type: String, required: true },
  },
  data() {
    return { player, voice: null };
  },
  computed: {
    isPlaying() {
      return this.player.isPlaying && this.player.voice?.id === this.voice.id;
    },
  },
  created() {
    this.refresh();
    this.timer = setInterval(() => document.hidden || this.refresh(), REFRESH_MS);
  },
  beforeUnmount() {
    clearInterval(this.timer);
  },
  methods: {
    isOthers,
    nameOf,
    playVoice,
    async refresh() {
      try {
        const voice = await warpnetService.getVoiceStatus(this.userId);
        if (voice?.id !== this.voice?.id) this.voice = voice;
      } catch (err) {
        console.warn("failed to read the voice status:", err);
      }
    },
  },
};
</script>
