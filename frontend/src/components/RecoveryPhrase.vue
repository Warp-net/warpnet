<!-- Warpnet - Decentralized Social Network -->
<template>
  <div>
    <p class="text-sm text-dark mb-4">
      {{ $t('Write these words down on paper, in this order, and keep them offline. If you forget your login and password, they let you set new ones, on this device or on a new one. Anyone who has them can do the same.') }}
    </p>
    <ol class="grid grid-cols-[repeat(auto-fill,minmax(7.5rem,1fr))] gap-2 mb-5" :aria-label="$t('Recovery phrase')">
      <li
        v-for="(word, index) in words"
        :key="index"
        class="rounded border border-lighter bg-lightest px-2 py-1 font-mono"
      >
        <span class="text-dark text-xs mr-1">{{ index + 1 }}.</span>{{ word }}
      </li>
    </ol>
    <p class="font-bold mb-2">{{ $t('Check that you wrote them down') }}</p>
    <label v-for="index in checkedIndexes" :key="index" class="block mb-2">
      <span class="text-sm">{{ $t('Word #{n}', { n: index + 1 }) }}</span>
      <input
        v-model="answers[index]"
        type="text"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        class="mt-1 w-full rounded border border-lighter bg-white p-2"
      />
    </label>
    <button
      type="button"
      :disabled="!isConfirmed"
      @click="$emit('confirmed')"
      class="w-full rounded-full mt-4 py-3 bg-blue text-white font-bold hover:bg-darkblue disabled:opacity-50"
    >
      {{ $t('I wrote them down') }}
    </button>
  </div>
</template>

<script>
const CHECKED_WORDS = 3;

export default {
  name: "RecoveryPhrase",
  props: {
    phrase: { type: String, required: true },
  },
  emits: ["confirmed"],
  data() {
    const count = this.phrase.trim().split(/\s+/).length;
    const indexes = new Set();
    while (indexes.size < Math.min(CHECKED_WORDS, count)) {
      indexes.add(Math.floor(Math.random() * count));
    }
    return {
      checkedIndexes: [...indexes].sort((a, b) => a - b),
      answers: {},
    };
  },
  computed: {
    words() {
      return this.phrase.trim().split(/\s+/);
    },
    isConfirmed() {
      return this.checkedIndexes.every(
        (index) => (this.answers[index] || "").trim().toLowerCase() === this.words[index],
      );
    },
  },
};
</script>
