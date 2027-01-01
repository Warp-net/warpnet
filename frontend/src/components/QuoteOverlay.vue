<!-- Warpnet - Decentralized Social Network -->
<template>
  <div
    v-if="show"
    class="fixed inset-0 bg-black bg-opacity-50 z-50 flex items-center justify-center p-4"
    @click.self.stop="$emit('close')"
    @click.stop
  >
    <div class="bg-white rounded-lg w-full max-w-lg flex flex-col" @click.stop>
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <h2 class="font-bold text-lg">{{ $t('Retweet with comment') }}</h2>
        <button
          @click="$emit('close')"
          class="ml-auto text-dark hover:text-black"
          :aria-label="$t('Close')"
        >
          <i class="fas fa-times"></i>
        </button>
      </div>
      <div class="p-5">
        <textarea
          ref="composer"
          v-model="text"
          v-autogrow
          rows="4"
          :placeholder="$t('Add a comment')"
          class="w-full max-h-[40vh] rounded border border-lighter bg-white p-2 focus:outline-none focus:ring-2 focus:ring-blue"
        ></textarea>
        <div class="flex items-center justify-between">
          <div class="relative" data-emoji-anchor>
            <button
              type="button"
              @click="showEmojiPicker = !showEmojiPicker"
              class="text-lg text-blue rounded-full w-9 h-9 flex items-center justify-center hover:bg-lightblue"
              :aria-label="$t('Add emoji')"
              :title="$t('Add emoji')"
              :aria-expanded="showEmojiPicker"
            >
              <i class="far fa-smile" aria-hidden="true"></i>
            </button>
            <EmojiPicker
              v-if="showEmojiPicker"
              @select="insertEmoji"
              @close="showEmojiPicker = false"
            />
          </div>
          <span class="text-xs text-dark">{{ textLength }} / 2048</span>
        </div>

        <div class="mt-3 border border-lighter rounded p-3 bg-lightest text-sm">
          <p class="font-bold">{{ tweet.username || $t('Anonymous') }}
            <span class="text-dark font-normal ml-1">@{{ shortHandle(tweet.user_id) }}</span>
          </p>
          <p class="mt-1 line-clamp-3">{{ tweet.text }}</p>
        </div>

        <div class="flex justify-end gap-2 mt-3">
          <button
            @click="$emit('close')"
            class="px-3 py-1 rounded-full border border-lighter hover:bg-lighter"
          >{{ $t('Cancel') }}</button>
          <button
            @click="submit"
            :disabled="saving || !text.trim()"
            class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue disabled:opacity-50"
          >{{ saving ? $t('Posting…') : $t('Retweet') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script>
import {shortHandle} from "@/lib/network";
import {warpnetService} from "@/service/service";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import {defineAsyncComponent} from "vue";
import {dismissable} from "@/lib/modal.mixin";
import {byteLength, clampBytes, focusCaret, insertEmoji} from "@/lib/emoji";

const tweetByteLimit = 2048;

export default {
  name: "QuoteOverlay",
  components: {
    EmojiPicker: defineAsyncComponent(() => import('@/components/EmojiPicker.vue')),
  },
  // Escape closes the emoji picker first when it is open, so a stray Escape
  // never throws away a draft that is still being written.
  mixins: [dismissable({handler: "onEscape"})],
  props: {
    show: { type: Boolean, default: false },
    tweet: { type: Object, required: true },
  },
  emits: ['close', 'posted'],
  data() {
    return { text: '', saving: false, showEmojiPicker: false };
  },
  computed: {
    textLength() {
      return byteLength(this.text);
    },
  },
  watch: {
    text(value) {
      const clamped = clampBytes(value, tweetByteLimit);
      if (clamped !== value) this.text = clamped;
    },
    show(v) { if (v) this.text = ''; },
  },
  methods: {
    shortHandle,
    insertEmoji(emoji) {
      const field = this.$refs.composer;
      const next = insertEmoji({
        text: this.text,
        emoji,
        field,
        limit: tweetByteLimit,
        measure: byteLength,
      });
      if (!next) return;
      this.text = next.text;
      this.$nextTick(() => focusCaret(field, next.caret));
    },
    onEscape() {
      if (this.showEmojiPicker) return;
      this.$emit("close");
    },
    async submit() {
      const body = this.text.trim();
      if (!body) return;
      this.saving = true;
      try {
        // Quote semantics now ride on the regular retweet wire path —
        // a comment-bearing retweet carries the comment in `text` and
        // pins the source tweet via `quoted_tweet_id` / `quoted_user_id`.
        const result = await warpnetService.retweetTweet({
          tweetId: this.tweet.id,
          userId: this.tweet.user_id,
          username: this.tweet.username,
          text: this.tweet.text,
          comment: body,
        });
        this.$emit('posted', result);
        toast.success(t('Quote posted.'));
        this.$emit('close');
      } catch (err) {
        console.error('Failed to retweet with comment:', err);
        toast.error(err?.message || t("Couldn't post your quote. Please try again."));
      } finally {
        this.saving = false;
      }
    },
  },
};
</script>
