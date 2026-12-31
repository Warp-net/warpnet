<!-- Warpnet - Decentralized Social Network -->
<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div class="w-full h-full overflow-y-scroll no-scrollbar">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <button
          @click="$router.back()"
          class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue"
          :aria-label="$t('Back')"
        >
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Tweet#noun') }}</h1>
      </div>

      <Loader :loading="loading" />

      <div v-if="!loading && notFound" class="flex flex-col items-center justify-center pt-10">
        <p class="font-bold text-lg">{{ $t('Tweet not found') }}</p>
        <p class="text-sm text-dark">{{ $t('It may have been deleted or you don\'t have access.') }}</p>
      </div>

      <div v-if="!loading && tweet && !notFound">
        <TweetBlock v-for="a in ancestors" :key="a.id" :tweet="a" :autoloadVideo="autoloadVideo" :ownRootId="ownRootId" />
        <TweetBlock ref="rootTweet" :tweet="tweet" :autoloadVideo="autoloadVideo" :ownRootId="ownRootId" />

        <!-- Replies are not offered for a post the target network will not take
             one for; see acceptsReplies in lib/network.js. -->
        <div v-if="!canReply" class="border-t border-lighter p-3 text-sm text-dark text-left">
          {{ $t('{network} posts cannot be replied to from Warpnet.', { network: networkLabel }) }}
        </div>
        <div v-else class="border-t border-lighter p-3 flex flex-col gap-2">
          <textarea
            ref="replyBox"
            v-model="replyText"
            v-autogrow
            rows="2"
            :placeholder="$t('Tweet your reply')"
            class="w-full max-h-[60vh] rounded border border-lighter bg-white p-2 focus:outline-none focus:ring-2 focus:ring-blue text-sm"
          ></textarea>
          <AttachedVoices
            :voices="voices"
            list-id="new-reply"
            removable
            @remove="voice => voices = voices.filter(v => v.id !== voice.id)"
          />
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
            <VoiceAttachButton
              v-model="voices"
              class="mr-auto"
              :blocked-reason="tweet.price ? $t('Replies to sponsored tweets have text only') : ''"
            />
            <button
              @click="postReply"
              :disabled="posting || !hasContent"
              class="text-white bg-blue rounded-full font-semibold px-4 py-1 hover:bg-darkblue disabled:opacity-50"
            >{{ posting ? $t('Posting…') : $t('Reply') }}</button>
          </div>
        </div>

        <div v-if="replies.length > 0" class="border-t border-lighter">
          <div class="px-5 py-3 text-sm text-dark">{{ $t('Replies') }}</div>
          <TweetBlock v-for="r in familiarReplies" :key="r.id" :tweet="r" :ownRootId="ownRootId" />
          <button
            v-if="unfamiliarReplies.length > 0 && !showUnfamiliarReplies"
            type="button"
            class="flat-btn w-full px-5 py-3 text-sm text-blue text-left border-t border-lighter hover:bg-lightest"
            @click="showUnfamiliarReplies = true"
          >{{ $tn(unfamiliarReplies.length, 'Show {n} reply from unfamiliar people', 'Show {n} replies from unfamiliar people') }}</button>
          <template v-if="showUnfamiliarReplies">
            <TweetBlock v-for="r in unfamiliarReplies" :key="r.id" :tweet="r" :ownRootId="ownRootId" />
          </template>
        </div>
      </div>
    </div>
    <DefaultRightBar :profile="ownerProfile" />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {byteLength, clampBytes, focusCaret, insertEmoji} from "@/lib/emoji";
import {acceptsReplies, tweetNetwork} from "@/lib/network";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";
import VoiceAttachButton from "@/components/VoiceAttachButton.vue";

const tweetByteLimit = 2048;

export default {
  name: "Tweet",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
    TweetBlock: defineAsyncComponent(() => import('@/components/TweetBlock.vue')),
    EmojiPicker: defineAsyncComponent(() => import('@/components/EmojiPicker.vue')),
    AttachedVoices: defineAsyncComponent(() => import('@/components/AttachedVoices.vue')),
    VoiceAttachButton,
  },
  data() {
    return {
      loading: true,
      notFound: false,
      tweet: null,
      ancestors: [],
      replies: [],
      ownRootId: '',
      ownerProfile: {},
      replyText: '',
      voices: [],
      posting: false,
      showEmojiPicker: false,
      unfamiliarRepliers: {},
      showUnfamiliarReplies: false,
    };
  },
  watch: {
    replyText(value) {
      const clamped = clampBytes(value, tweetByteLimit);
      if (clamped !== value) this.replyText = clamped;
    },
  },
  computed: {
    // Under the owner's own thread, replies from people outside the circle
    // fold below the rest.
    familiarReplies() {
      return this.replies.filter((r) => !this.isUnfamiliarReply(r));
    },
    unfamiliarReplies() {
      return this.replies.filter((r) => this.isUnfamiliarReply(r));
    },
    hasContent() {
      return !!this.replyText.trim() || this.voices.length > 0;
    },
    canReply() {
      return acceptsReplies(this.tweet);
    },
    networkLabel() {
      const n = tweetNetwork(this.tweet);
      return n ? n.charAt(0).toUpperCase() + n.slice(1) : 'Warpnet';
    },
    autoloadVideo() {
      return !warpnetService.isDataSaverEnabled();
    },
  },
  methods: {
    isUnfamiliarReply(reply) {
      return Boolean(this.ownRootId && reply && this.unfamiliarRepliers[reply.user_id] === true);
    },
    checkRepliers(replies) {
      new Set(replies.map((r) => r && r.user_id).filter(Boolean)).forEach((userId) => {
        if (userId in this.unfamiliarRepliers) return;
        this.unfamiliarRepliers[userId] = false;
        warpnetService.isUnfamiliar(userId)
          .then((isUnfamiliar) => { this.unfamiliarRepliers[userId] = isUnfamiliar; })
          .catch(() => {});
      });
    },
    insertEmoji(emoji) {
      const field = this.$refs.replyBox;
      const next = insertEmoji({
        text: this.replyText,
        emoji,
        field,
        limit: tweetByteLimit,
        measure: byteLength,
      });
      if (!next) return;
      this.replyText = next.text;
      this.$nextTick(() => focusCaret(field, next.caret));
    },
    async loadTweet() {
      const tweetId = this.$route.params.id;
      const userIdHint = this.$route.query.u || this.ownerProfile?.user_id;
      const parentId = this.$route.query.parent || '';
      const rootId = this.$route.query.root || '';
      if (!tweetId) {
        this.notFound = true;
        return;
      }

      // Replies live in the thread index, not under the user's TWEETS
      // partition, so they're fetched by their parent (the tweet they reply
      // to) when the route hint says we're looking at a reply.
      const isReply = !!parentId && rootId && rootId !== tweetId;
      let fetched = null;
      if (isReply) {
        fetched = await warpnetService.getReply({
          parentId, rootId, replyId: tweetId, userId: userIdHint,
        });
        if (fetched && fetched.reply) fetched = fetched.reply;
      } else {
        fetched = await warpnetService.getTweet({userId: userIdHint, tweetId});
      }
      if (!fetched || fetched.code || !fetched.id) {
        this.notFound = true;
        return;
      }
      this.tweet = fetched;

      // The reply tree fills in below the root independently — a slow
      // thread page must not hold back the tweet itself.
      this.loadReplies();
      this.loadThreadOwner();
      this.loadAncestors();
    },
    // A reply names its parent but not the grandparent its parent is stored
    // under, so a parent is looked up as a reply to the root: the chain stops
    // at the first one that answers deeper in the thread.
    async loadAncestors() {
      const chain = [];
      let current = this.tweet;
      while (current.parent_id && chain.length < 20) {
        const isRoot = current.parent_id === current.root_id;
        let parent = null;
        try {
          parent = isRoot
            ? await warpnetService.getTweet({userId: current.parent_user_id, tweetId: current.parent_id})
            : await warpnetService.getReply({
              parentId: current.root_id, rootId: current.root_id,
              replyId: current.parent_id, userId: current.parent_user_id,
            });
        } catch (err) {
          console.warn(`failed to load the parent of ${current.id}:`, err);
        }
        if (parent && parent.reply) parent = parent.reply;
        if (!parent || parent.code || !parent.id) break;
        chain.unshift(parent);
        this.ancestors = [...chain];
        current = parent;
      }
    },
    async loadThreadOwner() {
      const owner = this.ownerProfile;
      if (!owner || !owner.user_id) return;
      if (!this.tweet.parent_id) {
        if (this.tweet.user_id === owner.user_id) this.ownRootId = this.tweet.id;
        return;
      }
      if (!this.tweet.root_id) return;
      try {
        const root = await warpnetService.getTweet({userId: owner.user_id, tweetId: this.tweet.root_id});
        if (root && root.user_id === owner.user_id) this.ownRootId = this.tweet.root_id;
      } catch (err) {
        console.warn('Failed to load the thread root:', err);
      }
    },
    async loadReplies() {
      try {
        const root = this.tweet.root_id || this.tweet.id;
        const repliesPage = await warpnetService.getReplies({
          rootId: root,
          parentId: this.tweet.id,
          // user_id is the root author only when this tweet is the root itself.
          rootUserId: root === this.tweet.id ? this.tweet.user_id : undefined,
          cursorReset: true,
        });
        this.replies = Array.isArray(repliesPage) ? repliesPage : (repliesPage?.replies || []);
        this.checkRepliers(this.replies);
      } catch (err) {
        console.error('Failed to load replies:', err);
      }
    },
    async postReply() {
      const text = this.replyText.trim();
      if (!this.hasContent || this.posting) return;
      this.posting = true;
      try {
        const root = this.tweet.root_id || this.tweet.id;
        const created = await warpnetService.replyTweet({
          rootId: root,
          parentId: this.tweet.id,
          parentUserId: this.tweet.user_id,
          text,
          voices: this.voices,
        });
        if (created && created.id) {
          this.replies = [created, ...this.replies];
        }
        this.replyText = '';
        this.voices = [];
        // Refresh the root tweet's counters so the reply count updates
        // without a full page reload.
        this.$refs.rootTweet?.loadTweetStats(this.tweet.id, this.tweet.user_id, true)
          ?.catch(err => console.error('Failed to refresh tweet stats:', err));
      } catch (err) {
        console.error('Failed to post reply:', err);
        if (this.voices.length > 0) toast.error(err?.message || t("Couldn't send the voice messages"));
      } finally {
        this.posting = false;
      }
    },
  },
  async created() {
    console.log("loading component:", this.$options.name);
    this.ownerProfile = warpnetService.getOwnerProfile();
    try {
      await this.loadTweet();
    } catch (err) {
      console.error('Failed to load tweet:', err);
      this.notFound = true;
    } finally {
      this.loading = false;
    }
  },
};
</script>
