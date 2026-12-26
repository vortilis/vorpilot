<script lang="ts" setup>
/**
 * DeployPreviewBlock — what a deploy does to objects besides the file's values
 * (lib/deployPreview.ts), inside the confirmation:
 * - "Will be removed" — red, always open: the person agrees to exactly this;
 * - "The cluster changes these values" — open as well;
 * - the fields others hold — one line per object and owner, opened by a click:
 *   most deploys have some, and nothing happens to them.
 * Field paths only, interpolated: they are the cluster's text.
 */
import { ref } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import type { DeployPreviewView } from '@/lib/deployPreview'

defineProps<{ preview: DeployPreviewView }>()

const opened = ref(new Set<number>())

function toggle(index: number): void {
  const next = new Set(opened.value)
  if (!next.delete(index)) next.add(index)
  opened.value = next
}
</script>

<template>
  <div class="mt-3 max-h-[40vh] space-y-3 overflow-y-auto text-[0.8125rem] leading-normal" data-testid="deploy-preview">
    <div
      v-if="preview.removed.length"
      class="rounded-md border border-destructive px-3 py-2"
      data-testid="deploy-preview-removed"
    >
      <div class="mb-1 text-xs font-medium text-destructive">Will be removed</div>
      <div v-for="group in preview.removed" :key="group.resource" class="not-first:mt-2">
        <div class="font-medium">{{ group.resource }}</div>
        <ul class="wrap-anywhere pl-3 font-mono text-xs text-destructive">
          <li v-for="line in group.lines" :key="line">{{ line }}</li>
        </ul>
      </div>
    </div>

    <div
      v-if="preview.changed.length"
      class="rounded-md border border-status-warning px-3 py-2"
      data-testid="deploy-preview-changed"
    >
      <div class="mb-1 text-xs font-medium text-status-warning">The cluster changes these values</div>
      <div v-for="group in preview.changed" :key="group.resource" class="not-first:mt-2">
        <div class="font-medium">{{ group.resource }}</div>
        <ul class="wrap-anywhere pl-3 font-mono text-xs">
          <li v-for="line in group.lines" :key="line">{{ line }}</li>
        </ul>
      </div>
    </div>

    <ul v-if="preview.kept.length" class="space-y-1 text-xs text-muted-foreground" data-testid="deploy-preview-kept">
      <li v-for="(group, index) in preview.kept" :key="index">
        <button
          type="button"
          data-own-enter
          class="flex items-start gap-1 text-left hover:text-foreground"
          :aria-expanded="opened.has(index)"
          @click="toggle(index)"
        >
          <ChevronRight :class="['mt-0.5 size-3 shrink-0 transition-transform', { 'rotate-90': opened.has(index) }]" />
          <span class="wrap-anywhere">{{ group.summary }}</span>
        </button>
        <ul v-if="opened.has(index)" class="wrap-anywhere pl-6 font-mono">
          <li v-for="line in group.lines" :key="line">{{ line }}</li>
        </ul>
      </li>
    </ul>
  </div>
</template>
