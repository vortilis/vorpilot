<!--
  ShellEnvBanner.vue — Desktop only: the app started without the PATH the
  user's shell startup files set (a slow or broken ~/.zshrc), so tools and exec
  plugins they add may not be found. Says why (shellEnvMessage) and offers a
  restart once the file is fixed.

  The status comes from useShellEnv: read once, then kept up by Go's events,
  so a late answer of the shell hides the banner and the end of the wait for
  one updates it. Closing it lasts until the app restarts (module scope, so a
  remount of the layout keeps it closed).

  Same in-flow amber banner as ClusterStateBanner, mounted beside it in AppLayout.
-->
<template>
  <div v-if="message" class="shell-env-banner" role="status" data-testid="shell-env-banner">
    <AlertTriangle class="shell-env-banner__icon" />
    <span class="shell-env-banner__text">{{ message }}</span>
    <button class="shell-env-banner__action" data-testid="shell-env-restart" @click="restart">Restart</button>
    <button class="shell-env-banner__close" aria-label="Close" data-testid="shell-env-close" @click="dismissed = true">
      <X class="shell-env-banner__icon" />
    </button>
  </div>
</template>

<script lang="ts">
import { ref } from 'vue'

// Closed until the app restarts.
const dismissed = ref(false)
</script>

<script setup lang="ts">
import { computed } from 'vue'
import { AlertTriangle, X } from 'lucide-vue-next'
import { reloadApp } from '@/composables/usePlatform'
import { useShellEnv } from '@/composables/useShellEnv'
import { shellEnvMessage } from './shellEnvMessage'

const { status } = useShellEnv()
const message = computed(() => (dismissed.value || !status.value ? null : shellEnvMessage(status.value)))

function restart(): void {
  void reloadApp()
}
</script>

<style scoped>
/* The amber of ClusterStateBanner: dark text on --status-warning reads in all four themes. */
.shell-env-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 16px;
  background: var(--status-warning);
  color: #000;
  border-bottom: 2px solid rgba(0, 0, 0, 0.25);
  font-size: 0.875rem;
  font-weight: 500;
}
.shell-env-banner__icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
}
.shell-env-banner__text {
  flex: 1;
}
.shell-env-banner__action {
  padding: 4px 12px;
  border: 1px solid rgba(0, 0, 0, 0.45);
  border-radius: 4px;
  background: rgba(0, 0, 0, 0.06);
  color: #000;
  font-weight: 600;
  cursor: pointer;
}
.shell-env-banner__action:hover {
  background: rgba(0, 0, 0, 0.12);
}
.shell-env-banner__close {
  display: flex;
  padding: 4px;
  border: none;
  background: transparent;
  color: #000;
  cursor: pointer;
}
</style>
