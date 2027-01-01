<!-- Warpnet - Decentralized Social Network -->
<template>
  <div>
    <Loader :loading="isLoading && voices.length === 0" />
    <div v-if="isLoaded && voices.length === 0" class="flex flex-col items-center justify-center w-full pt-10">
      <p class="font-bold text-lg">{{ $t('No updates yet') }}</p>
      <p class="text-sm text-dark text-center">{{ $t('When people you follow add voice messages, they show up here.') }}</p>
    </div>
    <section v-for="group in groups" :key="group.key" class="mb-3">
      <h2 class="px-1 md:px-2 py-1 text-sm text-dark">
        <router-link :to="{ name: 'Profile', params: { id: group.userId } }" class="font-bold hover:underline">{{ authors[group.userId] || '…' }}</router-link>:
        {{ $tn(group.voices.length, '{n} voice message', '{n} voice messages') }}, {{ $filters.timeago(group.addedAt) }}
      </h2>
      <ul>
        <li v-for="voice in group.voices" :key="`${voice.user_id}:${voice.id}`" class="border-b border-lighter">
          <VoiceRow :voice="voice" :list="list">
            <template #actions><AddVoiceButton :voice="voice" /></template>
          </VoiceRow>
        </li>
      </ul>
    </section>
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {withoutRepeats} from "@/lib/voice/player";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import AddVoiceButton from "@/components/AddVoiceButton.vue";
import Loader from "@/components/Loader.vue";
import VoiceRow from "@/components/VoiceRow.vue";

export default {
  name: "VoiceUpdates",
  components: { AddVoiceButton, Loader, VoiceRow },
  data() {
    return { voices: [], authors: {}, hasMore: true, isLoading: false, isLoaded: false };
  },
  computed: {
    list() {
      return { id: "voice-updates", voices: this.voices, loadMore: this.hasMore ? (offset) => warpnetService.getVoiceUpdates({ offset }) : null };
    },
    groups() {
      const groups = [];
      for (const voice of this.voices) {
        const key = `${voice.user_id}:${voice.created_at}`;
        if (groups.at(-1)?.key !== key) groups.push({ key, userId: voice.user_id, addedAt: voice.created_at, voices: [] });
        groups.at(-1).voices.push(voice);
      }
      return groups;
    },
  },
  created() {
    this.loadMore();
  },
  methods: {
    async loadMore() {
      if (this.isLoading || !this.hasMore) return;
      this.isLoading = true;
      try {
        const page = await warpnetService.getVoiceUpdates({ offset: this.voices.length });
        this.voices = withoutRepeats(this.voices, page.voices);
        this.hasMore = page.hasMore;
        this.isLoaded = true;
        this.loadAuthors();
      } catch (err) {
        console.error("failed to load voice updates:", err);
        toast.error(err?.message || t("Couldn't load the voices"));
      } finally {
        this.isLoading = false;
      }
    },
    loadAuthors() {
      const unknown = [...new Set(this.voices.map((v) => v.user_id))].filter((id) => !(id in this.authors));
      return Promise.all(unknown.map(async (id) => {
        const user = await warpnetService.getProfile(id).catch(() => null);
        this.authors[id] = user?.username || t("Anonymous");
      }));
    },
  },
};
</script>
