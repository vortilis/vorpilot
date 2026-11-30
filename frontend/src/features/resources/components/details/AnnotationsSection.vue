<template>
  <fieldset class="section-card">
    <legend class="section-title">Annotations</legend>

    <div v-if="hasAnnotations">
      <div
        v-for="[key, value] in visibleEntries"
        :key="key"
        class="annotation-row"
      >
        <span class="annotation-key">{{ key }}:</span>
        <span
          :class="['annotation-value', isTruncated(value) && !expandedKeys.has(key) && 'truncated']"
          @click="toggleExpand(key, value)"
        >
          {{ displayValue(key, value) }}
        </span>
        <Button
          variant="ghost"
          size="icon"
          class="copy-button size-5"
          title="Copy key=value"
          @click.stop="handleCopy(key, value)"
        >
          <Check v-if="isCopied(`annotation-${key}`)" class="size-3 text-status-success" />
          <Copy v-else class="size-3" />
        </Button>
      </div>
      <button v-if="canToggle" class="section-toggle-btn" @click="listExpanded = !listExpanded">
        {{ listExpanded ? 'Collapse' : `Show all (${allEntries.length})` }}
      </button>
    </div>

    <div v-else class="section-empty">
      No annotations
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * AnnotationsSection - Annotations display as bordered card
 *
 * Shows filtered annotations (hides system annotations).
 * Shows first MAX_VISIBLE annotations, with Show all / Collapse toggle.
 * Click on truncated value to expand individual value.
 * Per-value copy button copies key=value pair.
 */
import { ref, reactive, computed } from 'vue'
import { Copy, Check } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useSectionCopy } from '@/composables/useSectionCopy'

const MAX_VISIBLE = 3

const props = defineProps<{
  annotations?: Record<string, string>
}>()

const hasAnnotations = computed(() => props.annotations && Object.keys(props.annotations).length > 0)
const allEntries = computed(() =>
  props.annotations ? Object.entries(props.annotations).sort(([a], [b]) => a.localeCompare(b)) : []
)

const listExpanded = ref(false)
const canToggle = computed(() => allEntries.value.length > MAX_VISIBLE)
const visibleEntries = computed(() =>
  canToggle.value && !listExpanded.value
    ? allEntries.value.slice(0, MAX_VISIBLE)
    : allEntries.value
)

// Track which individual values are expanded
const expandedKeys = reactive(new Set<string>())

// Per-value copy
const { copyValue, isCopied } = useSectionCopy()

const MAX_LENGTH = 100

function isTruncated(value: string): boolean {
  return value.length > MAX_LENGTH
}

function displayValue(key: string, value: string): string {
  if (expandedKeys.has(key) || value.length <= MAX_LENGTH) {
    return value
  }
  return `${value.slice(0, MAX_LENGTH)}...`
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
  await copyValue(`annotation-${key}`, `${key}=${value}`)
}
</script>

<style scoped>
/* .section-card, .section-title, .section-empty, .section-toggle-btn provided by globals.css @layer components */

.annotation-row {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  padding: 0.125rem 0;
  font-family: ui-monospace, monospace;
  font-size: 0.8rem;
  line-height: 1.5;
}

.annotation-key {
  color: var(--muted-foreground);
  max-width: 60%;
  overflow-wrap: break-word;
}

.annotation-value {
  color: var(--status-success);
  word-break: break-all;
  flex: 1;
}

.annotation-value.truncated {
  cursor: pointer;
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
}

.annotation-value.truncated:hover {
  color: var(--primary);
}

</style>
