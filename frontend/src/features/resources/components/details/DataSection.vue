<template>
  <fieldset class="section-card">
    <legend class="section-title">Data</legend>

    <div v-if="hasData">
      <div
        v-for="(value, key) in data"
        :key="key"
        class="data-row"
      >
        <span class="data-key">{{ keyLabel(key as string, value as string) }}</span>
        <span
          :class="['data-value', isTruncated(value as string) && !expandedKeys.has(key as string) && 'truncated']"
          @click="toggleExpand(key as string, value as string)"
        >
          {{ displayValue(key as string, value as string) }}
        </span>
        <Button
          variant="ghost"
          size="icon"
          class="copy-button size-5"
          title="Copy value"
          @click.stop="handleCopy(key as string, value as string)"
        >
          <Check v-if="isCopied(`data-${key}`)" class="size-3 text-status-success" />
          <Copy v-else class="size-3" />
        </Button>
      </div>
    </div>

    <div v-else class="section-empty">
      No data
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * DataSection - Data display for ConfigMap/Secret as bordered card
 *
 * Displays key: value pairs.
 * Click on truncated value to expand.
 * Per-value copy button copies raw string value (multiline as-is).
 * Optional showByteSizes prop: when true, shows "(N bytes)" in key label (for Secret).
 */
import { reactive, computed } from 'vue'
import { Copy, Check } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useSectionCopy } from '@/composables/useSectionCopy'

const props = defineProps<{
  data?: Record<string, unknown>
  showByteSizes?: boolean  // Show byte count in key label (for Secret)
}>()

const hasData = computed(() => props.data && Object.keys(props.data).length > 0)

// Track which individual values are expanded
const expandedKeys = reactive(new Set<string>())

// Per-value copy
const { copyValue, isCopied } = useSectionCopy()

const MAX_LENGTH = 80

/** Key label with optional byte count for Secret data values */
function keyLabel(key: string, value: string): string {
  if (!props.showByteSizes || !value) return `${key}:`
  return `${key} (${value.length} bytes):`
}

function isTruncated(value: string): boolean {
  if (!value) return false
  return value.length > MAX_LENGTH || value.includes('\n')
}

function displayValue(key: string, value: string): string {
  if (!value) return '(empty)'
  if (expandedKeys.has(key)) {
    return value
  }
  // For collapsed: show single line, truncated
  const singleLine = value.replace(/\n/g, '\\n')
  if (singleLine.length > MAX_LENGTH) {
    return singleLine.slice(0, MAX_LENGTH) + '...'
  }
  return singleLine
}

function toggleExpand(key: string, value: string) {
  if (!isTruncated(value)) return
  if (expandedKeys.has(key)) {
    expandedKeys.delete(key)
  } else {
    expandedKeys.add(key)
  }
}

async function handleCopy(key: string, value: string) {
  await copyValue(`data-${key}`, value)
}
</script>

<style scoped>
/* .section-card, .section-title, .section-empty provided by globals.css @layer components */

.data-row {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  padding: 0.125rem 0;
  font-size: 0.875rem;
}

.data-key {
  color: var(--muted-foreground);
  flex-shrink: 0;
}

.data-value {
  color: var(--foreground);
  word-break: break-all;
  white-space: pre-wrap;
  font-family: ui-monospace, monospace;
  font-size: 0.8rem;
  flex: 1;
}

.data-value.truncated {
  cursor: pointer;
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
  white-space: nowrap;
}

.data-value.truncated:hover {
  color: var(--primary);
}
</style>
