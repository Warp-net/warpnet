<!-- Warpnet - Decentralized Social Network -->
<template>
  <div class="text-left">
    <p class="font-bold">{{ $t('Whom did you follow?') }}</p>
    <p class="text-sm mt-1">
      {{ $t('The nodes of these people say that you followed them. Those you signed yourself are ticked. For the rest there is only the word of the node, and a node can call itself anyone: tick only the people you know, because your private messages to a person go to that node.') }}
    </p>
    <button type="button" class="text-blue text-sm flat-btn mt-2" @click="selectedIds = followings.map(({ user }) => user.id)">
      {{ $t('Select all') }}
    </button>
    <ul class="mt-2 max-h-[16rem] overflow-y-auto space-y-2">
      <li v-for="{ user, is_signed: isSigned } in followings" :key="user.id">
        <label class="flex items-start gap-2">
          <input v-model="selectedIds" type="checkbox" :value="user.id" class="mt-1" />
          <span class="min-w-0">
            <span class="font-bold break-words">{{ user.username || user.id }}</span>
            <span class="block text-xs break-all">{{ user.id }}</span>
            <span class="block text-xs" :class="isSigned ? 'text-green-700' : 'text-red-700'">{{ isSigned ? $t('Signed by you') : $t('Not signed') }}</span>
          </span>
        </label>
      </li>
    </ul>
    <p v-if="failedCount" class="text-red-700 text-sm font-medium mt-2" role="alert">
      {{ $t('Could not follow {n} of them. Try again, or follow them later from their profiles.', { n: failedCount }) }}
    </p>
    <div class="flex flex-wrap items-center gap-4 mt-4">
      <button
        type="button"
        :disabled="isBusy || !selectedIds.length"
        class="text-white bg-blue rounded-full font-semibold px-5 py-2 hover:bg-darkblue disabled:opacity-50"
        @click="follow"
      >
        {{ $t('Follow the selected') }}
      </button>
      <button type="button" :disabled="isBusy" class="text-blue text-sm flat-btn" @click="$emit('done')">
        {{ $t('Skip') }}
      </button>
    </div>
  </div>
</template>

<script>
import {warpnetService} from "@/service/service";

export default {
  name: "ConfirmFollowings",
  props: {
    followings: { type: Array, required: true },
  },
  emits: ["done"],
  data() {
    return {
      selectedIds: this.followings.filter((following) => following.is_signed).map(({ user }) => user.id),
      failedCount: 0,
      isBusy: false,
    };
  },
  methods: {
    async follow() {
      this.isBusy = true;
      const failedIds = [];
      for (const id of this.selectedIds) {
        try {
          const resp = await warpnetService.followUser(id);
          if (resp?.code) {
            throw new Error(resp.message);
          }
        } catch (error) {
          console.error("Failed to follow a restored following:", error);
          failedIds.push(id);
        }
      }
      this.selectedIds = failedIds;
      this.failedCount = failedIds.length;
      this.isBusy = false;
      if (!failedIds.length) {
        this.$emit("done");
      }
    },
  },
};
</script>
