<!-- Warpnet - Decentralized Social Network -->
<template>
  <button
    v-bind="$attrs"
    type="button"
    class="text-lg text-blue rounded-full w-9 h-9 flex items-center justify-center hover:bg-lightblue"
    :class="{ 'opacity-50 cursor-not-allowed': !!blockedReason }"
    :disabled="!!blockedReason"
    :aria-label="$t('Attach voice messages')"
    :title="blockedReason || $t('Attach voice messages')"
    @click="isOpen = true"
  >
    <VoiceWaveIcon />
  </button>
  <AttachVoicesOverlay v-if="isOpen" :voices="modelValue" @close="isOpen = false" @chosen="choose" />
</template>

<script>
import {defineAsyncComponent} from "vue";
import VoiceWaveIcon from "@/components/VoiceWaveIcon.vue";

export default {
  name: "VoiceAttachButton",
  inheritAttrs: false,
  components: {
    VoiceWaveIcon,
    AttachVoicesOverlay: defineAsyncComponent(() => import("@/components/AttachVoicesOverlay.vue")),
  },
  props: {
    modelValue: { type: Array, required: true },
    blockedReason: { type: String, default: "" },
  },
  emits: ["update:modelValue"],
  data() {
    return { isOpen: false };
  },
  methods: {
    choose(voices) {
      this.isOpen = false;
      this.$emit("update:modelValue", voices);
    },
  },
};
</script>
