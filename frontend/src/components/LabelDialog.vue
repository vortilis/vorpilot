<script lang="ts" setup>
/**
 * LabelDialog - Dialog for managing resource labels
 *
 * Supports single resource and bulk modes:
 * - Single: fetches and shows current labels, allows edit/add/remove
 * - Bulk: only add/remove labels (applied to all selected resources)
 *
 * Usage:
 * ```vue
 * <LabelDialog
 *   v-model:open="showDialog"
 *   :cluster-id="clusterId"
 *   :namespace="namespace"
 *   :resource-type="resourceType"
 *   :resource-names="selectedNames"
 *   @confirm="handleLabel"
 * />
 * ```
 */
import { computed, ref, watch, useId, onUnmounted, type ComponentPublicInstance } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useManifest } from '@/composables/useManifest'
import { useTimeout } from '@/composables/useTimeout'
import { Loader2, Plus, X } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, labelCommands, type KubectlTarget } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'

interface LabelEdit {
  key: string
  value: string
  isNew: boolean
}

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Cluster ID */
  clusterId: string
  /** Resource namespace */
  namespace: string
  /** Resource type */
  resourceType: string
  /** Resource names (single or multiple for bulk) */
  resourceNames: string[]
  /** The labelled resources for the kubectl equivalent; absent: no line. */
  kubectlTargets?: KubectlTarget[]
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  /** Emits labels to add/update and keys to remove */
  confirm: [labels: Record<string, string>, removeLabels: string[]]
}>()

// Bulk mode = multiple resources
const isBulkMode = computed(() => props.resourceNames.length > 1)

// Human-readable resource type for description
const resourceTypeLabel = computed(() => {
  const labels: Record<string, string> = {
    deployments: 'Deployment',
    statefulsets: 'StatefulSet',
    daemonsets: 'DaemonSet',
    replicasets: 'ReplicaSet',
    pods: 'Pod',
    services: 'Service',
    configmaps: 'ConfigMap',
    secrets: 'Secret',
  }
  return labels[props.resourceType] ?? props.resourceType
})

// Manifest fetching (only for single mode)
const { resource, isLoading, error, fetch, reset } = useManifest()

// Labels editing
const labels = ref<LabelEdit[]>([])
const removeLabels = ref<string[]>([])

// New label inputs
const newKey = ref('')
const newValue = ref('')

// Confirm button ref
const confirmButtonRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Current labels from resource (single mode only)
const currentLabels = computed<Record<string, string>>(() => {
  if (isBulkMode.value || !resource.value) return {}
  const metadata = resource.value.metadata as Record<string, unknown> | undefined
  return (metadata?.labels as Record<string, string>) ?? {}
})

// Whether confirm is enabled (has changes)
const hasChanges = computed(() => {
  // Has new labels
  const hasNewLabels = labels.value.some(l => l.isNew && l.key.trim() !== '')
  // Has modifications
  const hasModifiedLabels = labels.value.some(l => {
    if (l.isNew) return false
    const original = currentLabels.value[l.key]
    return original !== undefined && original !== l.value
  })
  // Has removals
  const hasRemovals = removeLabels.value.length > 0
  // Has pending add from inputs
  const hasPendingAdd = newKey.value.trim() !== ''

  return hasNewLabels || hasModifiedLabels || hasRemovals || hasPendingAdd
})

const canConfirm = computed(() => {
  if (isBulkMode.value) {
    return hasChanges.value
  }
  return !isLoading.value && hasChanges.value
})

// Label validation (kubernetes rules)
const labelKeyPattern = /^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)*[a-z0-9]([-a-z0-9]*[a-z0-9])?(\/[a-z0-9]([-a-z0-9]*[a-z0-9])?)?$/i
const labelValuePattern = /^([a-z0-9]([-a-z0-9_.]*[a-z0-9])?)?$/i

function isValidLabelKey(key: string): boolean {
  if (!key) return false
  if (key.length > 253) return false
  return labelKeyPattern.test(key)
}

function isValidLabelValue(value: string): boolean {
  if (value.length > 63) return false
  if (!value) return true // empty is valid
  return labelValuePattern.test(value)
}

// Fetch manifest when dialog opens (single mode only)
watch(() => props.open, async (open) => {
  if (open) {
    if (!isBulkMode.value) {
      await fetch({
        clusterId: props.clusterId,
        namespace: props.namespace,
        resourceType: props.resourceType,
        name: props.resourceNames[0],
      })

      // Load current labels
      if (resource.value) {
        const metadata = resource.value.metadata as Record<string, unknown> | undefined
        const resourceLabels = (metadata?.labels as Record<string, string>) ?? {}
        labels.value = Object.entries(resourceLabels).map(([key, value]) => ({
          key,
          value,
          isNew: false,
        }))
      }
    }

    focusTimeout.set(() => {
      const el = confirmButtonRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 100)
  } else {
    reset()
    labels.value = []
    removeLabels.value = []
    newKey.value = ''
    newValue.value = ''
  }
}, { immediate: true })

function addLabel(): void {
  const key = newKey.value.trim()
  const value = newValue.value.trim()

  if (!key || !isValidLabelKey(key)) return

  // A key removed a moment ago and added again is kept, not removed: the
  // patch would otherwise add and then remove it.
  removeLabels.value = removeLabels.value.filter(k => k !== key)

  // Check if key already exists
  const existing = labels.value.find(l => l.key === key)
  if (existing) {
    existing.value = value
  } else {
    labels.value.push({ key, value, isNew: true })
  }

  newKey.value = ''
  newValue.value = ''
}

function removeLabel(index: number): void {
  const label = labels.value[index]
  if (!label.isNew) {
    // Mark existing label for removal
    removeLabels.value.push(label.key)
  }
  labels.value.splice(index, 1)
}

// Labels to add or update: new ones and changed values.
const labelsToUpdate = computed(() => {
  const out: Record<string, string> = {}
  for (const l of labels.value) {
    if (!l.key.trim()) continue
    if (l.isNew || currentLabels.value[l.key] !== l.value) out[l.key] = l.value
  }
  return out
})

// The same change as kubectl. A key still in the input counts as Confirm will
// add it (addLabel): a change when it is new or changes a value, and no
// longer a removal.
const desktop = isDesktopMode()
const kubectlCommands = computed(() => {
  if (!props.kubectlTargets) return []
  const set = { ...labelsToUpdate.value }
  let remove = removeLabels.value
  const pendingKey = newKey.value.trim()
  if (pendingKey && isValidLabelKey(pendingKey)) {
    const value = newValue.value.trim()
    const existing = labels.value.find(l => l.key === pendingKey)
    const removed = remove.includes(pendingKey)
    if (removed || !existing || existing.isNew || currentLabels.value[pendingKey] !== value) set[pendingKey] = value
    else delete set[pendingKey]
    remove = remove.filter(k => k !== pendingKey)
  }
  if (Object.keys(set).length === 0 && remove.length === 0) return []
  return labelCommands(props.kubectlTargets, set, remove, contextOfPlatform(desktop))
})

function handleConfirm(): void {
  // Add pending label if any
  if (newKey.value.trim()) {
    addLabel()
  }
  emit('confirm', labelsToUpdate.value, removeLabels.value)
  emit('update:open', false)
}

function handleCancel(): void {
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `label-${useId()}`

watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
}, { immediate: true })

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => {
    if (canConfirm.value) {
      handleConfirm()
    }
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-xl">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle v-if="isBulkMode" class="font-medium">
          Label {{ resourceNames.length }} resources
        </DialogTitle>
        <DialogTitle v-else class="font-medium">Edit Labels</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        <template v-if="isBulkMode">
          Add or remove labels from selected resources
        </template>
        <template v-else>
          Manage labels for {{ resourceTypeLabel }}
          <span class="font-medium text-primary">{{ resourceNames[0] }}</span>
        </template>
      </DialogDescription>

      <!-- Loading state (single mode only) -->
      <div v-if="!isBulkMode && isLoading" class="flex items-center justify-center gap-3 p-6 text-muted-foreground">
        <Loader2 class="size-6 animate-spin" />
        <span>Loading labels...</span>
      </div>

      <!-- Error state -->
      <div v-else-if="!isBulkMode && error" class="p-4 text-center text-destructive">
        {{ error }}
      </div>

      <!-- Content -->
      <div v-else class="flex flex-col gap-4 py-2">
        <!-- Bulk mode info -->
        <div v-if="isBulkMode" class="p-3 bg-muted rounded-sm text-sm text-muted-foreground text-center">
          Labels will be applied to {{ resourceNames.length }} resources
        </div>

        <!-- Current labels (single mode only) -->
        <div v-if="!isBulkMode && labels.length > 0" class="flex flex-col gap-2">
          <label class="text-sm text-muted-foreground">Current Labels</label>
          <div class="flex flex-col gap-1.5 max-h-[180px] overflow-y-auto">
            <div
              v-for="(label, index) in labels"
              :key="label.key"
              class="flex items-center gap-1 px-2 py-1 bg-muted rounded-sm"
            >
              <span class="font-mono text-sm shrink-0">{{ label.key }}</span>
              <span class="text-muted-foreground">=</span>
              <Input
                v-model="label.value"
                type="text"
                class="flex-1 h-7 text-sm"
                placeholder="value"
              />
              <Button
                variant="ghost"
                size="icon"
                class="shrink-0 size-6 text-muted-foreground hover:text-destructive"
                @click="removeLabel(index)"
              >
                <X class="size-3.5" />
              </Button>
            </div>
          </div>
        </div>

        <!-- Add new label -->
        <div class="flex flex-col gap-2">
          <label class="text-sm text-muted-foreground">Add Label</label>
          <div class="flex items-center gap-2">
            <Input
              v-model="newKey"
              type="text"
              placeholder="key"
              class="w-40 font-mono text-sm"
              :class="{ 'border-destructive': newKey && !isValidLabelKey(newKey) }"
            />
            <span class="text-muted-foreground">=</span>
            <Input
              v-model="newValue"
              type="text"
              placeholder="value"
              class="flex-1 text-sm"
              :class="{ 'border-destructive': newValue && !isValidLabelValue(newValue) }"
            />
            <Button
              variant="outline"
              size="icon"
              :disabled="!newKey || !isValidLabelKey(newKey)"
              @click="addLabel"
            >
              <Plus class="size-4" />
            </Button>
          </div>
          <div v-if="newKey && !isValidLabelKey(newKey)" class="text-xs text-destructive">
            Invalid label key format
          </div>
        </div>

        <!-- Pending removals indicator -->
        <div v-if="removeLabels.length > 0" class="flex flex-wrap items-center gap-1.5 py-2 px-3 bg-destructive/10 rounded-sm">
          <span class="text-xs text-destructive">Will remove:</span>
          <code
            v-for="key in removeLabels"
            :key="key"
            class="px-1.5 py-0.5 text-xs text-destructive bg-destructive/20 rounded"
          >{{ key }}</code>
        </div>
      </div>

      <KubectlEquivalent :commands="kubectlCommands" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button
          ref="confirmButtonRef"
          tabindex="-1"
          :disabled="!canConfirm"
          @click="handleConfirm"
        >
          Apply Labels
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
