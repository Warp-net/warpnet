<!-- Warpnet - Decentralized Social Network -->
<template>
  <section
    v-if="player.voice"
    ref="bar"
    class="fixed inset-x-0 bottom-14 sm:bottom-0 z-40 bg-lightest border-t border-lighter px-3 md:px-5 py-2 flex items-center gap-3"
    :aria-label="$t('Voice player')"
  >
    <div class="flex items-center gap-1 flex-shrink-0">
      <button type="button" class="player-btn wide-only" :aria-label="$t('Previous voice message')" :title="$t('Previous voice message')" @click="playPrevious">
        <i class="fas fa-step-backward" aria-hidden="true"></i>
      </button>
      <button
        type="button"
        class="rounded-full w-10 h-10 flex items-center justify-center text-white bg-blue hover:bg-darkblue"
        :aria-label="player.isPlaying ? $t('Pause') : $t('Play')"
        :title="player.isPlaying ? $t('Pause') : $t('Play')"
        @click="togglePlay"
      >
        <i :class="playIcon" aria-hidden="true"></i>
      </button>
      <button type="button" class="player-btn" :aria-label="$t('Next voice message')" :title="$t('Next voice message')" @click="playNext">
        <i class="fas fa-step-forward" aria-hidden="true"></i>
      </button>
    </div>

    <div class="flex-1 min-w-0">
      <div class="flex items-baseline gap-3 text-sm">
        <p class="truncate flex-1" :title="nameOf(player.voice)">
          <b v-if="player.voice.speaker">{{ player.voice.speaker }}</b><template v-if="player.voice.speaker"> — </template>{{ player.voice.title }}
        </p>
        <span class="wide-only text-xs text-dark flex-shrink-0 tabular-nums">{{ formatDuration(shownPosition) }} / {{ formatDuration(player.duration) }}</span>
      </div>
      <input
        type="range"
        class="player-range w-full"
        min="0"
        step="1"
        :max="Math.max(1, Math.floor(player.duration))"
        :value="shownPosition"
        :aria-label="$t('Position in the voice message')"
        :aria-valuetext="formatDuration(shownPosition)"
        @input="dragged = Number($event.target.value)"
        @change="onSeek"
      />
    </div>

    <div class="flex items-center gap-1 flex-shrink-0">
      <AddVoiceButton v-if="isOthers(player.voice)" :voice="player.voice" />
      <button
        type="button"
        class="player-btn"
        :class="{ 'player-btn-on': player.isBroadcast }"
        :aria-pressed="player.isBroadcast"
        :aria-label="$t('Show this voice message in my status')"
        :title="player.isBroadcast ? $t('Everyone sees in your profile what you are listening to') : $t('Show this voice message in my status')"
        @click="player.isBroadcast = !player.isBroadcast"
      >
        <i class="fas fa-bullhorn" aria-hidden="true"></i>
      </button>
      <button
        type="button"
        class="player-btn"
        :class="{ 'player-btn-on': player.isShuffled }"
        :aria-pressed="player.isShuffled"
        :aria-label="$t('Shuffle')"
        :title="$t('Shuffle')"
        @click="toggleShuffle"
      >
        <i class="fas fa-random" aria-hidden="true"></i>
      </button>
      <button
        type="button"
        class="player-btn relative"
        :class="{ 'player-btn-on': player.repeat !== 'off' }"
        :aria-label="repeatLabel"
        :title="repeatLabel"
        @click="toggleRepeat"
      >
        <i class="fas fa-redo-alt" aria-hidden="true"></i>
        <span v-if="player.repeat === 'one'" class="absolute bottom-0 right-1 text-xs font-bold" aria-hidden="true">1</span>
      </button>
      <label class="hidden md:flex items-center gap-2 px-2 text-dark" :title="$t('Volume')">
        <i :class="player.volume === 0 ? 'fas fa-volume-mute' : 'fas fa-volume-up'" aria-hidden="true"></i>
        <input
          type="range"
          class="player-range w-20"
          min="0"
          max="1"
          step="0.05"
          :value="player.volume"
          :aria-label="$t('Volume')"
          @input="setVolume(Number($event.target.value))"
        />
      </label>
      <button type="button" class="player-btn" :aria-label="$t('Close the player')" :title="$t('Close the player')" @click="stopPlayer">
        <i class="fas fa-times" aria-hidden="true"></i>
      </button>
    </div>
  </section>
</template>

<script>
import {
  formatDuration, nameOf, playNext, playPrevious, player, seek, setVolume, stopPlayer, togglePlay, toggleRepeat, toggleShuffle,
} from "@/lib/voice/player";
import {isOthers} from "@/lib/voice/copies";
import {t} from "@/i18n";
import {warpnetService} from "@/service/service";
import AddVoiceButton from "@/components/AddVoiceButton.vue";

const STATUS_REFRESH_MS = 60_000;

export default {
  name: "VoicePlayer",
  components: { AddVoiceButton },
  data() {
    return { player, dragged: null };
  },
  computed: {
    statusVoice() {
      return this.player.isBroadcast && this.player.isPlaying ? this.player.voice : null;
    },
    shownPosition() {
      return Math.floor(this.dragged ?? this.player.position);
    },
    playIcon() {
      if (this.player.isPlaying && this.player.isLoading) return "fas fa-circle-notch fa-spin";
      return this.player.isPlaying ? "fas fa-pause" : "fas fa-play";
    },
    repeatLabel() {
      return { off: t("Repeat: off"), all: t("Repeat: whole list"), one: t("Repeat: this voice message") }[this.player.repeat];
    },
  },
  watch: {
    statusVoice(voice, previous) {
      if (voice?.id !== previous?.id) this.sendStatus();
    },
    "player.voice": {
      immediate: true,
      flush: "post",
      handler() {
        document.documentElement.style.setProperty("--player-h", `${this.$refs.bar?.offsetHeight || 0}px`);
      },
    },
  },
  methods: {
    formatDuration, isOthers, nameOf, playNext, playPrevious, setVolume, stopPlayer, togglePlay, toggleRepeat, toggleShuffle,
    async sendStatus() {
      clearTimeout(this.statusTimer);
      if (this.statusVoice) this.statusTimer = setTimeout(this.sendStatus, STATUS_REFRESH_MS);
      try {
        await warpnetService.setVoiceStatus(this.statusVoice);
      } catch (err) {
        console.warn("failed to change the voice status:", err);
      }
    },
    onSeek(event) {
      this.dragged = null;
      seek(Number(event.target.value));
    },
  },
  beforeUnmount() {
    clearTimeout(this.statusTimer);
    document.documentElement.style.removeProperty("--player-h");
  },
};
</script>

<style scoped>
.player-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  border-radius: 9999px;
  opacity: 0.65;
}
.player-btn:hover,
.player-btn-on {
  opacity: 1;
}
.player-btn-on {
  color: #8f1414;
}
.dark .player-btn-on {
  color: #b89a5a;
}
.player-range {
  accent-color: #8f1414;
  height: 1rem;
  cursor: pointer;
}
.dark .player-range {
  accent-color: #a58a4a;
}
@media (max-width: 767px) {
  .wide-only {
    display: none;
  }
}
</style>
