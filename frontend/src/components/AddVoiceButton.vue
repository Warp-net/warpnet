<!-- Warpnet - Decentralized Social Network -->
<template>
  <span v-if="state === 'waiting'" class="text-xs text-dark flex-shrink-0" role="status">{{ $t('Waiting for {name} to come online', { name: ownerName }) }}</span>
  <button
    v-else
    type="button"
    class="add-voice-btn flex-shrink-0"
    :disabled="state !== ''"
    :aria-label="label"
    :title="label"
    @click="copyVoice(voice)"
  >
    <i :class="icon" aria-hidden="true"></i>
  </button>
</template>

<script>
import {copyState, copyVoice, watchCopy} from "@/lib/voice-copies";
import {warpnetService} from "@/service/service";
import {t} from "@/i18n";

const ICONS = {"": "fas fa-plus", copying: "fas fa-circle-notch fa-spin", added: "fas fa-check"};

export default {
  name: "AddVoiceButton",
  props: { voice: { type: Object, required: true } },
  data() {
    return { ownerName: "…" };
  },
  computed: {
    state() {
      return copyState(this.voice);
    },
    label() {
      return { "": t("Add to my voices"), copying: t("Being copied to you"), added: t("Already in your voices") }[this.state];
    },
    icon() {
      return ICONS[this.state];
    },
  },
  watch: {
    voice: { immediate: true, handler: watchCopy },
    state: {
      immediate: true,
      async handler(state) {
        if (state !== "waiting") return;
        const user = await warpnetService.getProfile(this.voice.user_id).catch(() => null);
        this.ownerName = user?.username || t("the owner");
      },
    },
  },
  methods: { copyVoice },
};
</script>

<style scoped>
.add-voice-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  border-radius: 9999px;
  opacity: 0.6;
}
.add-voice-btn:hover {
  opacity: 1;
}
</style>
