<script setup lang="ts">
/**
 * ClusterCloudSignIn — the "Sign in" of a cluster whose cloud's CLI signs it
 * in (useCloudContextSignIn), for the cluster page's header and the
 * unavailable body's actions: "Sign in", and while it runs "Cancel sign-in",
 * since a browser window closed before the sign-in ends is never noticed.
 *
 * A sign-in started here does not outlive the component: it cancels the one
 * it started when it goes, and only that one (another page may have started
 * the sign-in that runs). The parents key it by context, so a page reused for
 * another cluster takes this one down with its sign-in.
 */
import { onUnmounted } from 'vue'
import { LogIn, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { cancelCloudSignInOf, useCloudContextSignIn } from '../useCloudContextSignIn'

const props = defineProps<{ context: string; probing: boolean }>()

const { signingIn, busy, signIn, cancel } = useCloudContextSignIn(() => props.context)

/** The context whose sign-in this component started and that has not ended. */
let started = ''

async function start(): Promise<void> {
  started = props.context
  try {
    await signIn()
  } finally {
    started = ''
  }
}

onUnmounted(() => { void cancelCloudSignInOf(started) })
</script>

<template>
  <Button v-if="signingIn" size="sm" variant="outline" data-testid="cluster-cloud-sign-in-cancel" @click="cancel">
    <X class="size-4" />
    Cancel sign-in
  </Button>
  <Button v-else size="sm" :disabled="busy || probing" data-testid="cluster-cloud-sign-in" @click="start">
    <LogIn class="size-4" />
    Sign in
  </Button>
</template>
