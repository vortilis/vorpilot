<template>
  <fieldset class="section-card">
    <legend class="section-title">Labels</legend>

    <div v-if="hasLabels">
      <div
        v-for="[key, value] in visibleEntries"
        :key="key"
        class="label-row"
      >
        <span class="label-key">{{ key }}:</span>
        <span class="label-value">{{ value }}</span>
        <Button
          variant="ghost"
          size="icon"
          class="copy-button size-5"
          title="Copy key=value"
          @click.stop="handleCopy(key, value)"
        >
          <Check v-if="isCopied(`label-${key}`)" class="size-3 text-status-success" />
          <Copy v-else class="size-3" />
        </Button>
      </div>
      <button v-if="canToggle" class="section-toggle-btn" @click="expanded = !expanded">
        {{ expanded ? 'Collapse' : `Show all (${allEntries.length})` }}
      </button>
    </div>

    <div v-else class="section-empty">
      No labels
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * LabelsSection - Labels display as bordered card
 *
 * Per-label copy button copies key=value pair (kubectl selector format).
 * Shows first MAX_VISIBLE labels, with Show all / Collapse toggle.
 */
import { ref, computed } from 'vue'
import { Copy, Check } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useSectionCopy } from '@/composables/useSectionCopy'

const MAX_VISIBLE = 3

const props = defineProps<{
  labels?: Record<string, string>
}>()

const hasLabels = computed(() => props.labels && Object.keys(props.labels).length > 0)
const allEntries = computed(() =>
  props.labels ? Object.entries(props.labels).sort(([a], [b]) => a.localeCompare(b)) : []
)

const expanded = ref(false)
const canToggle = computed(() => allEntries.value.length > MAX_VISIBLE)
const visibleEntries = computed(() =>
  canToggle.value && !expanded.value
    ? allEntries.value.slice(0, MAX_VISIBLE)
    : allEntries.value
)

const { copyValue, isCopied } = useSectionCopy()

async function handleCopy(key: string, value: string) {
  await copyValue(`label-${key}`, `${key}=${value}`)
}
</script>

<style scoped>
/* .section-card, .section-title, .section-empty, .section-toggle-btn provided by globals.css @layer components */

.label-row {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  padding: 0.125rem 0;
  font-family: ui-monospace, monospace;
  font-size: 0.8rem;
  line-height: 1.5;
}

.label-key {
  color: var(--muted-foreground);
  max-width: 60%;
  overflow-wrap: break-word;
}

.label-value {
  color: var(--status-success);
  word-break: break-all;
  flex: 1;
}

</style>
