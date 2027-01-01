<!-- Warpnet - Decentralized Social Network -->
<template>
  <div class="voice" :class="{ 'bg-lightblue': isCurrent }">
    <div class="flex items-center gap-2 px-1 md:gap-3 md:px-2 py-2">
      <button
        type="button"
        class="rounded-full w-8 h-8 flex-shrink-0 flex items-center justify-center text-white bg-blue hover:bg-darkblue"
        :aria-label="isPlaying ? $t('Pause') : $t('Play {name}', { name: nameOf(voice) })"
        @click="playVoice(voice, list)"
      >
        <i class="text-xs" :class="isPlaying ? 'fas fa-pause' : 'fas fa-play'" aria-hidden="true"></i>
      </button>
      <div class="flex-1 min-w-0">
        <p class="voice-name w-full truncate" :title="nameOf(voice)">
          <template v-if="hasSpeaker && voice.speaker"><b>{{ voice.speaker }}</b> — </template>{{ voice.title }}
        </p>
        <slot name="note"></slot>
      </div>
      <span v-if="voice.holders > 1" class="holders text-xs text-dark flex-shrink-0">{{ $tn(voice.holders, 'At {n} person', 'At {n} people') }}</span>
      <slot name="actions"></slot>
      <span class="voice-duration text-sm text-dark flex-shrink-0 tabular-nums">{{ formatDuration(voice.duration_ms / 1000) }}</span>
    </div>
  </div>
</template>

<script>
import {formatDuration, nameOf, player, playVoice} from "@/lib/voice/player";

export default {
  name: "VoiceRow",
  props: {
    voice: { type: Object, required: true },
    list: { type: Object, required: true },
    hasSpeaker: { type: Boolean, default: true },
  },
  data() {
    return { player };
  },
  computed: {
    isCurrent() {
      return this.player.voice?.id === this.voice.id;
    },
    isPlaying() {
      return this.isCurrent && this.player.isPlaying;
    },
  },
  methods: {
    formatDuration,
    nameOf,
    playVoice,
  },
};
</script>

<style scoped>
@media (max-width: 767px) {
  .holders {
    display: none;
  }
  .voice-name {
    white-space: normal;
    overflow-wrap: anywhere;
  }
}
</style>
