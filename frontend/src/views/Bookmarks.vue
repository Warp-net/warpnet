<!-- Warpnet - Decentralized Social Network -->
<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div
      class="w-full h-full overflow-y-scroll no-scrollbar"
      v-scroll:bottom="loadMore"
    >
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <button
          @click="goBack()"
          class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue"
          :aria-label="$t('Back')"
        >
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Bookmarks') }}</h1>
      </div>

      <Loader :loading="loading" />

      <div
        v-if="!loading && bookmarks.length === 0"
        class="flex flex-col items-center justify-center pt-10 px-5"
      >
        <p class="font-bold text-lg">{{ $t('Save tweets for later') }}</p>
        <p class="text-sm text-dark text-center">
          {{ $t('Bookmark tweets to easily find them again in the future. Your bookmarks are private — only you can see them.') }}
        </p>
      </div>

      <template v-for="b in bookmarks" :key="b.tweet_id || b.tweet?.id">
        <TweetBlock v-if="b.tweet && b.tweet.id" :tweet="b.tweet" />
      </template>
    </div>
    <DefaultRightBar :profile="ownerProfile" />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";

export default {
  name: "Bookmarks",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
    TweetBlock: defineAsyncComponent(() => import('@/components/TweetBlock.vue')),
  },
  data() {
    return {
      loading: true,
      bookmarks: [],
      done: false,
      ownerProfile: {},
    };
  },
  methods: {
    goBack() {
      if (window.history.length > 1) this.$router.back();
      else this.$router.push({ name: "Home" });
    },
    async hydrateBookmarks(items) {
      await Promise.all(items.map(async (b) => {
        try {
          const tweet = await warpnetService.getTweet({
            userId: b.owner_user_id || this.ownerProfile.user_id,
            tweetId: b.tweet_id,
          });
          if (tweet && tweet.id) b.tweet = tweet;
        } catch (e) {
          console.warn('bookmark hydrate failed:', b, e);
        }
      }));
    },
    async loadMore() {
      if (this.done || this.loading) return;
      const resp = await warpnetService.getBookmarks(false);
      const items = resp?.items || [];
      if (items.length === 0) { this.done = true; return; }
      this.bookmarks = this.bookmarks.concat(items);
      this.hydrateBookmarks(this.bookmarks.slice(-items.length));
    },
  },
  async created() {
    console.log("loading component:", this.$options.name);
    this.ownerProfile = warpnetService.getOwnerProfile();
    try {
      const resp = await warpnetService.getBookmarks(true);
      this.bookmarks = resp?.items || [];
      if (this.bookmarks.length === 0 && (resp?.cursor === 'end')) this.done = true;
      await Promise.race([
        this.hydrateBookmarks(this.bookmarks),
        new Promise((resolve) => setTimeout(resolve, 1000)),
      ]);
    } catch (err) {
      console.error('Failed to load bookmarks:', err);
    } finally {
      this.loading = false;
    }
  },
};
</script>
