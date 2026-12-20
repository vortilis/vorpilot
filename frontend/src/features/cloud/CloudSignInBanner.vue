<!--
  CloudSignInBanner — a running sign-in, above every step of Add from cloud
  and above the sync: it is finished in the browser and can be cancelled
  here. The CLI does not notice a browser window closed before the sign-in
  ends: it waits until its time is up, and every Sign in button with it.
-->
<script setup lang="ts">
import { LogIn } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'

defineProps<{
  /** Who signs in, as the page names them. */
  identity: string
}>()

const emit = defineEmits<{ cancel: [] }>()
</script>

<template>
  <div class="flex items-center gap-2 border-b bg-accent/40 px-6 py-2 text-sm" data-testid="cloud-sign-in-running">
    <LogIn class="size-4 shrink-0" />
    <span class="flex-1">
      Finish the sign-in of {{ identity }} in the browser. It is cancelled if you leave this page.
    </span>
    <Button variant="ghost" size="sm" data-testid="cloud-sign-in-cancel-all" @click="emit('cancel')">Cancel sign-in</Button>
  </div>
</template>
