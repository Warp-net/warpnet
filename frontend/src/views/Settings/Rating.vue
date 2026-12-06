<!-- Warpnet - Decentralized Social Network -->
<template>
  <div id="app" class="flex container h-screen w-full">
    <SideNav />
    <div class="w-full h-full overflow-y-scroll no-scrollbar">
      <div class="px-5 py-3 border-b border-lighter flex items-center">
        <button
          @click="$router.push({ name: 'Settings' })"
          class="rounded-full md:pr-2 focus:outline-none hover:bg-lightblue"
          :aria-label="$t('Back')"
        >
          <i class="fas fa-arrow-left text-blue"></i>
        </button>
        <h1 class="text-xl font-bold ml-4">{{ $t('Node rating') }}</h1>
      </div>

      <Loader :loading="loading" />

      <div v-if="!loading && failed" class="px-5 py-6">
        <p class="font-bold text-lg">{{ $t('Rating is not available') }}</p>
        <p class="text-sm text-dark">
          {{ $t('This node could not read its rating. It keeps working either way.') }}
        </p>
      </div>

      <template v-if="!loading && !failed">
        <div class="px-5 py-6 border-b border-lighter">
          <div class="flex items-end">
            <p class="text-5xl font-bold" :class="tierColor(rating.tier)">{{ rating.overall }}</p>
            <p class="text-dark text-lg ml-2 mb-1">/ 1000</p>
          </div>
          <p class="mt-1 font-bold" :class="tierColor(rating.tier)">{{ tierLabel(rating.tier) }}</p>
          <p class="text-sm text-dark mt-3">
            {{ $t('Your node does not rate itself — this is what') }}
            <span class="font-bold">{{ rating.observers }}</span>
            {{ $tn(rating.observers, 'other node has observed.', 'other nodes have observed.') }}
            {{ $t('It recovers on its own as older observations age out.') }}
          </p>
        </div>

        <div
          v-if="!rating.dimensions || rating.dimensions.length === 0"
          class="flex flex-col items-center justify-center pt-10 px-5"
        >
          <p class="font-bold text-lg">{{ $t('Nothing to report') }}</p>
          <p class="text-sm text-dark text-center">
            {{ $t('No node has anything to say about yours. That is the best possible result.') }}
          </p>
        </div>

        <div
          v-for="dim in rating.dimensions"
          :key="dim.name"
          class="px-5 py-4 border-b border-lighter"
        >
          <div class="flex items-center">
            <p class="font-bold">{{ dimensionLabel(dim.name) }}</p>
            <p class="ml-auto font-bold" :class="tierColor(dim.tier)">{{ dim.score }}</p>
          </div>
          <p class="text-sm text-dark">{{ dimensionHint(dim.name) }}</p>

          <div class="mt-2 h-2 w-full rounded-full bg-lighter overflow-hidden">
            <div
              class="h-full rounded-full"
              :class="barColor(dim.tier)"
              :style="{ width: barWidth(dim.score) }"
            ></div>
          </div>

          <div v-if="dim.recent && dim.recent.length" class="mt-3">
            <p class="text-sm font-bold text-dark">{{ $t('Recently observed') }}</p>
            <div
              v-for="offence in dim.recent"
              :key="offence.kind"
              class="flex items-center text-sm py-1"
            >
              <span>{{ offenceLabel(offence.kind) }}</span>
              <span class="ml-auto text-dark">{{ offence.count }}&times;</span>
            </div>
          </div>
        </div>
      </template>
    </div>
    <DefaultRightBar :profile="ownerProfile" />
  </div>
</template>

<script>
import {defineAsyncComponent} from "vue";
import {warpnetService} from "@/service/service";
import {t} from "@/i18n";

// Offence names come from the node's own catalogue. Anything not
// listed is shown as-is rather than hidden, so a node running a newer
// build still tells its user something useful.
const OFFENCE_LABELS = {
  bad_signature: "Messages with an invalid signature",
  missing_signature: "Messages sent unsigned",
  malformed_frame: "Malformed messages",
  oversize_payload: "Oversized payloads",
  stale_or_replayed: "Stale or replayed messages",
  private_route_denied: "Requests to private routes",
  rate_limit_hit: "Requests over the rate limit",
  discovery_flood: "Excessive peer discovery",
  connection_flap: "Repeated reconnections",
  forged_observation: "Invalid rating records",
  moderation_upheld: "Moderated content",
  foreign_authorship: "Posts on behalf of another user",
  write_flood: "Excessive posting",
  false_report_burst: "Reports found groundless",
  verdict_bad_signature: "Verdicts with an invalid signature",
  verdict_no_moderator_id: "Verdicts without a moderator id",
  verdict_malformed: "Malformed verdicts",
  verdict_unsolicited: "Verdicts for rounds not assigned",
  verdict_outlier: "Verdicts against the quorum",
  audit_wrong: "Failed moderation spot-checks",
  audit_invalid: "Invalid spot-check answers",
  audit_unreachable: "Unanswered spot-checks",
};

const DIMENSIONS = {
  net: {
    label: "Network",
    hint: "How this node behaves on the wire: signatures, message framing, request volume.",
  },
  app: {
    label: "Application",
    hint: "Content and posting behaviour, including upheld moderation decisions.",
  },
  mod: {
    label: "Moderation",
    hint: "For moderator nodes: the quality and validity of the verdicts they cast.",
  },
};

export default {
  name: "SettingsRating",
  components: {
    SideNav: defineAsyncComponent(() => import('@/components/SideNav.vue')),
    DefaultRightBar: defineAsyncComponent(() => import('@/components/DefaultRightBar.vue')),
    Loader: defineAsyncComponent(() => import('@/components/Loader.vue')),
  },
  data() {
    return {
      loading: true,
      failed: false,
      ownerProfile: {},
      rating: {
        overall: 1000,
        tier: 'trusted',
        observers: 0,
        dimensions: [],
      },
    };
  },
  methods: {
    tierLabel(tier) {
      switch (tier) {
        case 'trusted': return t('Trusted');
        case 'watched': return t('Watched');
        case 'degraded': return t('Degraded');
        case 'floor': return t('Severely degraded');
        default: return tier;
      }
    },
    tierColor(tier) {
      switch (tier) {
        case 'watched': return 'text-yellow-500';
        case 'degraded': return 'text-orange-500';
        case 'floor': return 'text-red-500';
        default: return 'text-green-500';
      }
    },
    barColor(tier) {
      switch (tier) {
        case 'watched': return 'bg-yellow-500';
        case 'degraded': return 'bg-orange-500';
        case 'floor': return 'bg-red-500';
        default: return 'bg-green-500';
      }
    },
    barWidth(score) {
      const clamped = Math.max(0, Math.min(1000, Number(score) || 0));
      return `${clamped / 10}%`;
    },
    dimensionLabel(name) {
      const label = DIMENSIONS[name]?.label;
      return label ? t(label) : name;
    },
    dimensionHint(name) {
      const hint = DIMENSIONS[name]?.hint;
      return hint ? t(hint) : '';
    },
    offenceLabel(kind) {
      const label = OFFENCE_LABELS[kind];
      return label ? t(label) : kind;
    },
  },
  async created() {
    this.ownerProfile = warpnetService.getOwnerProfile();
    try {
      const resp = await warpnetService.getOwnRating();
      if (!resp || resp.overall === undefined) {
        this.failed = true;
      } else {
        this.rating = resp;
      }
    } catch (err) {
      console.error('Failed to load node rating:', err);
      this.failed = true;
    } finally {
      this.loading = false;
    }
  },
};
</script>
