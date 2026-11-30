<template>
  <fieldset v-if="hasData" class="section-card">
    <legend class="section-title section-title-collapsible" @click="collapsed = !collapsed">
      <ChevronRight :class="['chevron-icon size-4', !collapsed && 'chevron-open']" />
      {{ title }}
      <Button
        variant="ghost"
        size="icon"
        class="copy-button size-5"
        title="Copy YAML"
        @click.stop="handleCopy"
      >
        <Check v-if="isCopied('yaml')" class="size-3 text-status-success" />
        <Copy v-else class="size-3" />
      </Button>
    </legend>

    <pre v-show="!collapsed" class="yaml-pre"><code class="yaml-code" v-html="highlightedYaml"></code></pre>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * YamlSection - YAML view with syntax highlighting as bordered card
 *
 * Converts object data to YAML and highlights using highlight.js (YAML only).
 * Custom CSS maps hljs tokens to app CSS variables for theme consistency.
 * Used for Spec and Status sections in GenericDetail.
 */
import { ref, computed } from 'vue'
import { Copy, Check, ChevronRight } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { stringifyManifest } from '@/lib/manifestYaml'
import hljs from 'highlight.js/lib/core'
import yamlLang from 'highlight.js/lib/languages/yaml'
import { useSectionCopy } from '@/composables/useSectionCopy'

// Register YAML language once at module level (idempotent)
hljs.registerLanguage('yaml', yamlLang)

const props = defineProps<{
  title: string
  data: Record<string, unknown> | undefined
}>()

const hasData = computed(() => props.data && Object.keys(props.data).length > 0)
const collapsed = ref(true)

const { copyValue, isCopied } = useSectionCopy()

/** Raw YAML string from structured data (trimEnd removes trailing newline for clean <pre> display) */
const yamlString = computed((): string => {
  if (!props.data) return ''
  return stringifyManifest(props.data).trimEnd()
})

/** Highlighted HTML — safe for v-html (input is our own stringify output, hljs escapes entities) */
const highlightedYaml = computed((): string => {
  if (!yamlString.value) return ''
  return hljs.highlight(yamlString.value, { language: 'yaml' }).value
})

async function handleCopy(): Promise<void> {
  await copyValue('yaml', yamlString.value)
}
</script>

<style scoped>
/* .section-card, .section-title provided by globals.css @layer components */

/* ── Collapsible header ──────────────────────────────────────────────────── */
.section-title-collapsible {
  cursor: pointer;
  user-select: none;
  display: flex;
  align-items: center;
  gap: 0.25rem;
}

.chevron-icon {
  transition: transform 0.15s ease;
  color: var(--muted-foreground);
  flex-shrink: 0;
}

.chevron-open {
  transform: rotate(90deg);
}

/* ── YAML code block ─────────────────────────────────────────────────────── */
.yaml-pre {
  margin: 0;
  font-family: ui-monospace, monospace;
  font-size: 0.8rem;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
}

.yaml-code {
  display: block;
  color: var(--foreground);
}

/* ── hljs token → CSS variable mapping ──────────────────────────────────── */
/*
 * :deep() required because v-html content doesn't receive scoped attributes.
 * Uses app semantic color variables for theme-consistent syntax highlighting.
 */

/* Keys: replicas:, containers:, name: */
:deep(.hljs-attr)    { color: var(--muted-foreground); }

/* String values: "nginx:latest", "ClusterIP" */
:deep(.hljs-string)  { color: var(--status-success); }

/* Numeric values: 3, 80, 1024 */
:deep(.hljs-number)  { color: var(--status-info); }

/* Booleans and null: true, false, null */
:deep(.hljs-literal) { color: var(--status-warning); }

/* Array bullets: - */
:deep(.hljs-bullet)  { color: var(--muted-foreground); }

/* Document markers (---) and anchors */
:deep(.hljs-meta)    { color: var(--muted-foreground); font-style: italic; }

/* Comments: # ... */
:deep(.hljs-comment) { color: var(--muted-foreground); font-style: italic; }

/* Type tags: !!str, !!int */
:deep(.hljs-type)    { color: var(--status-info); font-style: italic; }
</style>
