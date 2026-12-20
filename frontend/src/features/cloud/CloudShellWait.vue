<!--
  CloudShellWait — while the login shell read at the app's start may still
  answer late (useShellEnv: a slow ~/.zshrc), the cloud tools wait for it, up
  to a minute after the start: it sets PATH and the cloud variables they run
  with. Says so, so a step that seems stuck is explained. Nothing otherwise.
-->
<script setup lang="ts">
import { useShellEnv } from '@/composables/useShellEnv'

const { status } = useShellEnv()
</script>

<template>
  <p v-if="status?.waiting" class="text-sm text-muted-foreground" data-testid="cloud-shell-wait">
    Waiting for {{ status.file }} to finish, for up to a minute after VorPilot started: the cloud tools need what it sets.
  </p>
</template>
