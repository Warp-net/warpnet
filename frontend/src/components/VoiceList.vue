<!-- Warpnet - Decentralized Social Network -->
<template>
  <div>
    <div class="flex items-center justify-between mb-2 min-h-[2.25rem]">
      <p class="text-sm text-dark">{{ total ? $tn(total, '{n} voice message', '{n} voice messages') : '' }}</p>
      <button
        v-if="isSelf"
        type="button"
        class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue"
        @click="overlay = { voice: null }"
      >{{ $t('Upload mp3') }}</button>
    </div>

    <p v-if="isOffline && voices.length" class="text-sm text-dark mb-2">
      {{ $t('This user is offline. Voice messages you have already listened to can still be played.') }}
    </p>
    <Loader :loading="isLoading && voices.length === 0" />
    <div v-if="isLoaded && voices.length === 0" class="flex flex-col items-center justify-center w-full pt-10">
      <p class="font-bold text-lg">{{ $t('No voices yet') }}</p>
      <p class="text-sm text-dark text-center">{{ emptyReason }}</p>
    </div>

    <div ref="list">
      <section v-for="speaker in speakers" :key="speaker.key" :aria-label="speaker.name || $t('No author')">
        <div class="flex items-center gap-2 px-1 md:px-2 pt-4 pb-1">
          <h2 class="font-bold text-lg truncate">{{ speaker.name || $t('No author') }}</h2>
          <button
            type="button"
            class="voice-btn flex-shrink-0"
            :aria-label="$t('Play all: {name}', { name: speaker.name || $t('No author') })"
            :title="$t('Play all')"
            @click="playGroup(speaker, isSameSpeaker)"
          >
            <i class="fas fa-play text-xs" aria-hidden="true"></i>
          </button>
        </div>
        <div v-for="album in speaker.albums" :key="album.key">
          <div v-if="speaker.albums.length > 1 || album.name" class="flex items-center gap-2 px-1 md:px-2 py-1 text-dark">
            <h3 class="font-semibold truncate">{{ album.name || $t('No album') }}</h3>
            <button
              type="button"
              class="voice-btn flex-shrink-0"
              :aria-label="$t('Play all: {name}', { name: album.name || $t('No album') })"
              :title="$t('Play all')"
              @click="playGroup(album, isSameAlbum)"
            >
              <i class="fas fa-play text-xs" aria-hidden="true"></i>
            </button>
            <button
              v-if="isSelf && album.name"
              type="button"
              class="voice-btn flex-shrink-0"
              :aria-label="$t('Edit album {name}', { name: album.name })"
              :title="$t('Edit album')"
              @click="editedAlbum = { speaker: speaker.name || '', album: album.name }"
            >
              <i class="fas fa-pencil-alt text-xs" aria-hidden="true"></i>
            </button>
          </div>
          <ul>
            <li
              v-for="voice in album.voices"
              :key="voice.id"
              :data-id="voice.id"
              class="voice-row group border-b border-lighter"
              :class="{ 'opacity-50': draggedId === voice.id }"
            >
              <VoiceRow :voice="voice" :list="list" :has-speaker="false">
                <template v-if="isSelf && voice.is_copying" #note>
                  <p class="text-xs text-dark" role="status">
                    <template v-if="voice.is_waiting">{{ $t('Waiting for {name} to come online', { name: sourceNames[voice.source_user_id] || '…' }) }}</template>
                    <i v-else class="fas fa-circle-notch fa-spin" :aria-label="$t('Being copied to you')" role="img"></i>
                  </p>
                </template>
                <template #actions>
                  <AddVoiceButton v-if="!isSelf" :voice="voice" />
                  <div v-else class="voice-actions flex items-center gap-1 flex-shrink-0">
                    <button type="button" class="voice-btn" :aria-label="$t('Edit the voice message')" :title="$t('Edit the voice message')" @click="overlay = { voice }">
                      <i class="fas fa-pencil-alt" aria-hidden="true"></i>
                    </button>
                    <button type="button" class="voice-btn" :aria-label="$t('Delete the voice message')" :title="$t('Delete the voice message')" @click="removing = voice">
                      <i class="fas fa-times" aria-hidden="true"></i>
                    </button>
                    <button
                      type="button"
                      class="voice-btn voice-grip"
                      :aria-label="$t('Move the voice message: drag it or press the up and down arrows')"
                      :title="$t('Drag to change the order')"
                      @pointerdown.prevent="startDrag($event, voice)"
                      @keydown.up.prevent="shift(voice, -1)"
                      @keydown.down.prevent="shift(voice, 1)"
                    >
                      <i class="fas fa-grip-vertical" aria-hidden="true"></i>
                    </button>
                  </div>
                </template>
              </VoiceRow>
            </li>
          </ul>
        </div>
      </section>
    </div>

    <VoiceOverlay v-if="overlay" :voice="overlay.voice" @close="overlay = null" @saved="onSaved" />
    <AlbumOverlay
      v-if="editedAlbum"
      :speaker="editedAlbum.speaker"
      :album="editedAlbum.album"
      @close="editedAlbum = null"
      @changed="refresh"
    />
    <ConfirmDialog
      :show="removing !== null"
      :title="$t('Delete the voice message')"
      :message="removing ? $t('Delete “{name}” from your voices? The file is removed from your node.', { name: nameOf(removing) }) : ''"
      :confirm-label="$t('Delete')"
      :destructive="true"
      @cancel="removing = null"
      @confirm="remove"
    />
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";
import {forgetVoice, nameOf, playVoice, relistVoices, updateVoice, withoutRepeats} from "@/lib/player";
import {forgetCopy} from "@/lib/voice-copies";
import {groupKey, groupVoices, speakerKey} from "@/lib/voice-groups";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import AddVoiceButton from "@/components/AddVoiceButton.vue";
import AlbumOverlay from "@/components/AlbumOverlay.vue";
import ConfirmDialog from "@/components/ConfirmDialog.vue";
import Loader from "@/components/Loader.vue";
import VoiceOverlay from "@/components/VoiceOverlay.vue";
import VoiceRow from "@/components/VoiceRow.vue";

const COPY_CHECK_MS = 2000;

export default {
  name: "VoiceList",
  components: { AddVoiceButton, AlbumOverlay, ConfirmDialog, Loader, VoiceOverlay, VoiceRow },
  props: {
    userId: { type: String, required: true },
    isSelf: { type: Boolean, default: false },
  },
  data() {
    return {
      voices: [],
      total: 0,
      hasMore: true,
      isLoading: false,
      isLoaded: false,
      isOffline: false,
      isUnsupported: false,
      sourceNames: {},
      overlay: null,
      removing: null,
      editedAlbum: null,
      draggedId: "",
    };
  },
  computed: {
    speakers() {
      return groupVoices(this.voices);
    },
    list() {
      return {
        id: `voices:${this.userId}`,
        voices: this.voices,
        loadMore: this.hasMore ? this.loadPage : null,
      };
    },
    emptyReason() {
      if (this.isUnsupported) return t("This user has an old version of Warpnet without voices.");
      if (this.isOffline) return t("This user is offline, the voice messages will show up when they are back.");
      return this.isSelf ? t("Voice messages you upload will show up here.") : t("Voice messages this user uploads will show up here.");
    },
  },
  watch: {
    voices: "watchCopying",
  },
  created() {
    this.loadMore();
  },
  beforeUnmount() {
    this.stopDrag?.();
    clearTimeout(this.copyTimer);
    this.isGone = true;
  },
  methods: {
    nameOf,
    isSameSpeaker: (a, b) => speakerKey(a) === speakerKey(b),
    isSameAlbum: (a, b) => groupKey(a) === groupKey(b),
    loadPage(offset) {
      return warpnetService.getVoices({userId: this.userId, offset});
    },
    watchCopying() {
      clearTimeout(this.copyTimer);
      const copying = this.isSelf ? this.voices.filter((v) => v.is_copying) : [];
      if (this.isGone || copying.length === 0) return;
      this.loadSourceNames(copying.filter((v) => v.is_waiting));
      this.copyTimer = setTimeout(async () => {
        if (!this.draggedId) await this.reload().catch((err) => console.warn("failed to check the copied voices:", err));
        this.watchCopying();
      }, COPY_CHECK_MS);
    },
    async loadSourceNames(voices) {
      for (const {source_user_id: id} of voices) {
        if (id in this.sourceNames) continue;
        this.sourceNames[id] = "…";
        const user = await warpnetService.getProfile(id).catch(() => null);
        this.sourceNames[id] = user?.username || t("the owner");
      }
    },
    playGroup(group, isSame) {
      const [first] = group.voices;
      const start = this.voices.indexOf(first);
      const isCut = this.hasMore && start + group.voices.length === this.voices.length;
      playVoice(first, {
        id: `${this.list.id}:${group.key}`,
        voices: group.voices,
        loadMore: isCut ? async (offset) => {
          const page = await this.loadPage(start + offset);
          const voices = page.voices.filter((v) => isSame(v, first));
          return {voices, hasMore: page.hasMore && voices.length === page.voices.length};
        } : null,
      });
    },
    async loadMore() {
      if (this.isLoading || !this.hasMore) return;
      this.isLoading = true;
      try {
        const page = await this.loadPage(this.voices.length);
        this.apply(page, withoutRepeats(this.voices, page.voices));
      } catch (err) {
        console.error("failed to load voices:", err);
        toast.error(err?.message || t("Couldn't load the voices"));
      } finally {
        this.isLoading = false;
      }
    },
    apply(page, voices) {
      this.voices = voices;
      this.total = page.total;
      this.hasMore = page.hasMore;
      this.isOffline = page.isOffline;
      this.isUnsupported = page.isUnsupported;
      this.isLoaded = true;
    },
    async reload() {
      const wanted = this.voices.length + 1;
      let voices = [];
      let page = null;
      do {
        page = await this.loadPage(voices.length);
        voices = withoutRepeats(voices, page.voices);
      } while (page.hasMore && page.voices.length > 0 && voices.length < wanted);
      this.apply(page, voices);
      relistVoices(this.list);
    },
    async onSaved(voice) {
      updateVoice(voice);
      await this.refresh();
    },
    async refresh() {
      try {
        await this.reload();
      } catch (err) {
        console.error("failed to refresh voices:", err);
        toast.error(err?.message || t("Couldn't load the voices"));
      }
    },
    async remove() {
      const voice = this.removing;
      this.removing = null;
      try {
        await warpnetService.deleteVoice(voice.id);
      } catch (err) {
        console.error("failed to delete a voice:", err);
        toast.error(err?.message || t("Couldn't delete the voice message"));
        return;
      }
      this.voices = this.voices.filter((v) => v.id !== voice.id);
      this.total--;
      forgetVoice(voice.id);
      forgetCopy(voice.audio_key);
    },
    indexOf(voiceId) {
      return this.voices.findIndex((v) => v.id === voiceId);
    },
    placeAt(voiceId, index) {
      const from = this.indexOf(voiceId);
      if (from < 0 || from === index || !this.voices[index]) return;
      if (groupKey(this.voices[index]) !== groupKey(this.voices[from])) return;
      const voices = [...this.voices];
      voices.splice(index, 0, voices.splice(from, 1)[0]);
      this.voices = voices;
    },
    startDrag(event, voice) {
      if (event.button > 0) return;
      const before = this.voices;
      this.draggedId = voice.id;
      const onMove = (e) => {
        const row = document.elementFromPoint(e.clientX, e.clientY)?.closest(".voice-row");
        if (!row || !this.$refs.list?.contains(row)) return;
        this.placeAt(voice.id, this.indexOf(row.dataset.id));
        this.$nextTick(() => {
          this.$refs.list?.querySelector(`[data-id="${voice.id}"]`)?.scrollIntoView?.({block: "nearest"});
        });
      };
      const onUp = () => {
        this.stopDrag();
        this.commitOrder(voice.id, before);
      };
      this.stopDrag = () => {
        this.draggedId = "";
        this.stopDrag = null;
        document.removeEventListener("pointermove", onMove);
        document.removeEventListener("pointerup", onUp);
        document.removeEventListener("pointercancel", onUp);
      };
      document.addEventListener("pointermove", onMove);
      document.addEventListener("pointerup", onUp);
      document.addEventListener("pointercancel", onUp);
    },
    async shift(voice, step) {
      const before = this.voices;
      this.placeAt(voice.id, this.indexOf(voice.id) + step);
      await this.commitOrder(voice.id, before);
    },
    async commitOrder(voiceId, before) {
      const index = this.indexOf(voiceId);
      if (index < 0 || before[index]?.id === voiceId) return;
      try {
        if (index === this.voices.length - 1) await this.loadMore();
        const next = this.voices[index + 1];
        const isInside = next && groupKey(next) === groupKey(this.voices[index]);
        await warpnetService.moveVoice({voiceId, beforeId: isInside ? next.id : ""});
        relistVoices(this.list);
      } catch (err) {
        console.error("failed to move a voice:", err);
        this.voices = withoutRepeats(before, this.voices);
        toast.error(err?.message || t("Couldn't change the order"));
      }
    },
  },
};
</script>

<style scoped>
.voice-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  border-radius: 9999px;
  opacity: 0.6;
}
.voice-btn:hover {
  opacity: 1;
}
.voice-grip {
  cursor: grab;
  touch-action: none;
}
@media (hover: hover) {
  .voice-row:not(:hover):not(:focus-within) .voice-actions {
    position: absolute;
    opacity: 0;
    pointer-events: none;
  }
}
</style>
