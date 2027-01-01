<!-- Warpnet - Decentralized Social Network -->
<template>
  <div class="px-3 md:px-5 py-3">
    <nav v-if="isSelf" class="flex gap-2 mb-2" :aria-label="$t('Voices')">
      <button
        v-for="view in views"
        :key="view.id"
        type="button"
        class="px-3 py-1 text-sm rounded-full border border-lighter"
        :class="{ 'text-white bg-blue': shown === view.id }"
        :aria-pressed="shown === view.id"
        @click="shown = view.id"
      >{{ view.name }}</button>
    </nav>
    <VoiceUpdates v-if="shown === 'updates'" ref="list" />
    <VoiceList v-else ref="list" :user-id="userId" :is-self="isSelf" />
  </div>
</template>

<script>
import {t} from "@/i18n";
import VoiceList from "@/components/VoiceList.vue";
import VoiceUpdates from "@/components/VoiceUpdates.vue";

export default {
  name: "VoicesTab",
  components: { VoiceList, VoiceUpdates },
  props: {
    userId: { type: String, required: true },
    isSelf: { type: Boolean, default: false },
  },
  data() {
    return { shown: "own" };
  },
  computed: {
    views() {
      return [{ id: "own", name: t("My voices") }, { id: "updates", name: t("Friends’ updates") }];
    },
  },
  methods: {
    loadMore() {
      return this.$refs.list?.loadMore();
    },
  },
};
</script>
