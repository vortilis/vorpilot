<!--
  HelmPreviewHooks — the hooks an upgrade preview found the new revision
  would run (pre- and post-upgrade), in Helm's order, as a panel of its own:
  hooks are objects Helm creates around the upgrade and a failing one fails
  it, so they must not hide among the rest. Their permissions and dry run are
  in HelmPreviewProblems with the manifest's.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Webhook } from 'lucide-vue-next'
import type { HelmHook } from '@/services/adapters/types-helm'

const props = defineProps<{ hooks: HelmHook[] }>()

const title = computed(() => `This upgrade runs ${props.hooks.length} hook${props.hooks.length === 1 ? '' : 's'}`)

function events(hook: HelmHook): string[] {
  return hook.events.filter(e => e === 'pre-upgrade' || e === 'post-upgrade')
}
</script>

<template>
  <div
    v-if="hooks.length"
    class="flex items-start gap-2 rounded-sm border border-status-info/40 bg-status-info/10 p-2 text-sm"
    data-testid="helm-preview-hooks"
  >
    <Webhook class="size-4 mt-0.5 shrink-0 text-status-info" />
    <div class="min-w-0 flex-1">
      <p class="font-medium">{{ title }}</p>
      <p class="text-xs text-muted-foreground">
        Helm creates these objects before (pre-upgrade) or after (post-upgrade) applying the manifest; a hook that
        fails fails the upgrade.
      </p>
      <ul class="mt-1.5 space-y-1 max-h-32 overflow-y-auto">
        <li v-for="hook in hooks" :key="`${hook.kind}/${hook.name}`" class="flex flex-wrap items-center gap-1.5 text-xs">
          <span
            v-for="event in events(hook)" :key="event"
            class="rounded-sm bg-status-info/20 px-1.5 py-0.5 font-mono text-status-info"
          >{{ event }}</span>
          <span class="font-medium">{{ hook.kind }} {{ hook.name }}</span>
          <span v-if="hook.namespace" class="text-muted-foreground">in {{ hook.namespace }}</span>
          <span v-if="hook.weight" class="text-muted-foreground">· weight {{ hook.weight }}</span>
          <span v-if="hook.deletePolicies.length" class="text-muted-foreground">· deleted {{ hook.deletePolicies.join(', ') }}</span>
        </li>
      </ul>
    </div>
  </div>
</template>
