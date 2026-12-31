<!-- Warpnet - Decentralized Social Network -->
<template>
  <!--
    Live mirror of cmd/node/member/auth/auth.go validatePassword. Keep
    the rules list and the regex literals in sync — if backend rules
    change, this file must too, otherwise the UI will report "OK" for
    a password the server then rejects. The one thing only the server checks
    is whether the password is easy to guess: it has the list of words.
  -->
  <ul class="mt-2 space-y-1 text-xs" aria-live="polite">
    <li v-for="rule in rules" :key="rule.label" class="flex items-center gap-2">
      <i
        :class="rule.ok
          ? 'fas fa-check-circle text-green-600'
          : 'far fa-circle text-dark'"
        aria-hidden="true"
      ></i>
      <span :class="rule.ok ? 'text-green-700' : 'text-dark'">
        {{ rule.label }}
      </span>
    </li>
    <li class="text-dark">
      {{ $t('Not a common word, a name or a year with a few characters around: anyone can try such passwords at home. Four words that have nothing to do with each other are good.') }}
    </li>
  </ul>
</template>

<script>
import { passwordRules } from "@/lib/password";

export default {
  name: "PasswordRules",
  props: {
    password: { type: String, default: "" },
  },
  computed: {
    rules() {
      return passwordRules(this.password);
    },
  },
};
</script>
