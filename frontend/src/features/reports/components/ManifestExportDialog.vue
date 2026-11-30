<script setup lang="ts">
/**
 * ManifestExportDialog - Fetches and displays sanitized YAML manifests for selected topology nodes.
 *
 * Fires parallel getManifest({ exportMode: true, format: 'yaml' }) for each selected node.
 * Joins successful responses with "---\n" separator.
 * Shows inline error rows for failed fetches.
 * Uses highlight.js for YAML syntax highlighting (same pattern as YamlSection.vue).
 */
import { ref, computed, watch, useId, onUnmounted } from 'vue'
import { Copy, Check, Loader2, AlertCircle } from 'lucide-vue-next'
import {
  Dialog, DialogContent, DialogHeader, DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import hljs from 'highlight.js/lib/core'
import yamlLang from 'highlight.js/lib/languages/yaml'
import { useScoutClient } from '@/services/scoutClient'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useSectionCopy } from '@/composables/useSectionCopy'
import { kindToResourceType } from '../utils/kindMapping'
import type { TopologyNode } from '@/services/adapters/types'

// Register YAML language once at module level (idempotent — same pattern as YamlSection.vue)
hljs.registerLanguage('yaml', yamlLang)

const props = defineProps<{
  open: boolean
  clusterId: string
  nodes: TopologyNode[]    // selected topology nodes — each has kind, namespace, name
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
}>()

const client = useScoutClient()
const { copyValue, isCopied } = useSectionCopy()

// ─── Internal state ───────────────────────────────────────────────────────────

const isLoading = ref(false)
const combinedYaml = ref('')
const fetchErrors = ref<string[]>([])  // inline error messages for failed nodes

// Generation counter — guards against race when dialog is closed/reopened quickly
let fetchGeneration = 0

// ─── Keyboard / dialog stack ──────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `manifest-export-${useId()}`

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleClose,
  onConfirm: handleClose,    // Enter also closes (read-only dialog)
  depth: computed(() => store.getDialogDepth(dialogId)),
})

// ─── Computed ─────────────────────────────────────────────────────────────────

const title = computed(() =>
  `Export Manifests (${props.nodes.length} resource${props.nodes.length !== 1 ? 's' : ''})`
)

const highlightedYaml = computed(() => {
  if (!combinedYaml.value) return ''
  return hljs.highlight(combinedYaml.value, { language: 'yaml' }).value
})

const hasContent = computed(() => combinedYaml.value.length > 0)

// ─── Fetch logic ──────────────────────────────────────────────────────────────

async function fetchManifests(): Promise<void> {
  if (!props.nodes.length) return

  // Guard: getManifest is optional on adapter interface (matches useManifest.ts pattern)
  if (!client.getManifest) {
    fetchErrors.value = ['GetManifest not supported by current adapter']
    return
  }

  // Increment generation — stale responses from previous open will be ignored
  const generation = ++fetchGeneration

  isLoading.value = true
  combinedYaml.value = ''
  fetchErrors.value = []

  const getManifest = client.getManifest.bind(client)

  const results = await Promise.allSettled(
    props.nodes.map(node =>
      getManifest({
        clusterId: props.clusterId,
        namespace: node.namespace,
        resourceType: kindToResourceType(node.kind),
        name: node.name,
        format: 'yaml',
        exportMode: true,
      })
    )
  )

  // Discard results if dialog was closed/reopened while fetching
  if (generation !== fetchGeneration) return

  const manifests: string[] = []
  const errors: string[] = []

  results.forEach((result, index) => {
    const node = props.nodes[index]
    if (result.status === 'fulfilled') {
      manifests.push(result.value.manifest.trimEnd())
    } else {
      const msg = result.reason instanceof Error ? result.reason.message : String(result.reason)
      errors.push(`${node.kind}/${node.namespace ? node.namespace + '/' : ''}${node.name}: ${msg}`)
    }
  })

  combinedYaml.value = manifests.join('\n---\n')
  fetchErrors.value = errors
  isLoading.value = false
}

// ─── Copy ─────────────────────────────────────────────────────────────────────

async function handleCopy(): Promise<void> {
  await copyValue('yaml', combinedYaml.value)
}

// ─── Close / reset ───────────────────────────────────────────────────────────

function handleClose(): void {
  emit('update:open', false)
}

function reset(): void {
  combinedYaml.value = ''
  fetchErrors.value = []
  isLoading.value = false
}

// Watch open — fetch on open, reset on close
watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
    fetchManifests()
  } else {
    store.popDialog(dialogId)
    reset()
  }
})

</script>

<template>
  <Dialog :open="open" @update:open="val => !val && handleClose()">
    <DialogContent ref="dialogRef" class="max-w-2xl max-h-[80vh] flex flex-col">
      <DialogHeader class="pb-3 border-b border-border shrink-0">
        <DialogTitle class="font-medium">{{ title }}</DialogTitle>
      </DialogHeader>

      <!-- Loading spinner -->
      <div v-if="isLoading" class="flex-1 flex items-center justify-center py-8">
        <Loader2 class="size-6 animate-spin text-muted-foreground" />
      </div>

      <!-- Content -->
      <div v-else class="flex-1 overflow-y-auto min-h-0 space-y-3 py-2">
        <!-- Inline errors for failed fetches -->
        <div
          v-for="err in fetchErrors"
          :key="err"
          class="flex items-start gap-2 text-xs text-destructive bg-destructive/10 rounded-xs px-3 py-2"
        >
          <AlertCircle class="size-3.5 mt-0.5 shrink-0" />
          <span>{{ err }}</span>
        </div>

        <!-- All failed state -->
        <div
          v-if="!hasContent && fetchErrors.length > 0"
          class="text-sm text-muted-foreground text-center py-4"
        >
          All manifest requests failed.
        </div>

        <!-- Combined YAML -->
        <pre v-if="hasContent" class="yaml-pre"><code class="yaml-code" v-html="highlightedYaml" /></pre>
      </div>

      <!-- Copy button — full width at bottom -->
      <div v-if="hasContent" class="shrink-0 pt-3 border-t border-border">
        <Button
          variant="outline"
          class="w-full"
          @click="handleCopy"
        >
          <Check v-if="isCopied('yaml')" class="size-4 mr-2 text-status-success" />
          <Copy v-else class="size-4 mr-2" />
          {{ isCopied('yaml') ? 'Copied!' : 'Copy to clipboard' }}
        </Button>
      </div>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
/* TODO: extract shared yaml styles to a CSS layer if used in 3+ components */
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

:deep(.hljs-attr)    { color: var(--muted-foreground); }
:deep(.hljs-string)  { color: var(--status-success); }
:deep(.hljs-number)  { color: var(--status-info); }
:deep(.hljs-literal) { color: var(--status-warning); }
:deep(.hljs-bullet)  { color: var(--muted-foreground); }
:deep(.hljs-meta)    { color: var(--muted-foreground); font-style: italic; }
:deep(.hljs-comment) { color: var(--muted-foreground); font-style: italic; }
:deep(.hljs-type)    { color: var(--status-info); font-style: italic; }
</style>
