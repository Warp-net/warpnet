<!-- Warpnet - Decentralized Social Network -->
<template>
  <ul v-if="voices.length" class="mt-1 mb-2 rounded-lg border border-lighter bg-white text-black text-sm md:text-base overflow-hidden">
    <li v-for="(voice, index) in voices" :key="voice.id" :class="{ 'border-t border-lighter': index > 0 }">
      <p v-if="isDeleted(voice)" class="px-3 py-2 text-dark italic">{{ $t('The voice message was deleted') }}</p>
      <VoiceRow v-else :voice="voice" :list="list">
        <template #actions>
          <button
            v-if="removable"
            type="button"
            class="w-7 h-7 flex-shrink-0 opacity-60 hover:opacity-100"
            :aria-label="$t('Remove {name}', { name: nameOf(voice) })"
            :title="$t('Remove the voice message')"
            @click="$emit('remove', voice)"
          >
            <i class="fas fa-times" aria-hidden="true"></i>
          </button>
          <AddVoiceButton v-else-if="isOthers(voice)" :voice="voice" />
        </template>
      </VoiceRow>
    </li>
  </ul>
</template>

<script>
import {warpnetService} from "@/service/service";
import {nameOf} from "@/lib/voice/player";
import {isOthers} from "@/lib/voice/copies";
import AddVoiceButton from "@/components/AddVoiceButton.vue";
import VoiceRow from "@/components/VoiceRow.vue";

export default {
  name: "AttachedVoices",
  components: { AddVoiceButton, VoiceRow },
  props: {
    voices: { type: Array, required: true },
    listId: { type: String, required: true },
    removable: { type: Boolean, default: false },
  },
  emits: ["remove"],
  data() {
    return { deleted: {} };
  },
  computed: {
    list() {
      return { id: this.listId, voices: this.voices.filter((v) => !this.isDeleted(v)), loadMore: null };
    },
    ids() {
      return this.voices.map((v) => v.id).join();
    },
  },
  watch: {
    ids: { immediate: true, handler: "findDeleted" },
  },
  methods: {
    isOthers,
    nameOf,
    isDeleted(voice) {
      return this.deleted[voice.id] === true;
    },
    findDeleted() {
      if (this.removable) return;
      for (const voice of this.voices) {
        if (voice.id in this.deleted) continue;
        warpnetService.isVoiceDeleted(voice).then((isDeleted) => { this.deleted[voice.id] = isDeleted; });
      }
    },
  },
};
</script>
