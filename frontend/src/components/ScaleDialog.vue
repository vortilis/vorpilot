<script lang="ts" setup>
/**
 * ScaleDialog - Dialog for scaling workload replicas
 *
 * Supports single and bulk modes:
 * - Single: shows resource name, allows any replica count
 * - Bulk: shows count of resources, applies same replica count to all
 *
 * Smart default:
 * - If any resource has replicas > 0 → default 0 (scale down)
 * - If all resources have replicas = 0 → default 1 (scale up)
 *
 * Usage:
 * ```vue
 * <ScaleDialog
 *   v-model:open="showDialog"
 *   :cluster-id="clusterId"
 *   :namespace="namespace"
 *   :resource-type="resourceType"
 *   :resources="resources"
 *   @confirm="handleScale"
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
import { useTimeout } from '@/composables/useTimeout'
import { Minus, Plus } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import type { ResourceRef } from '@/composables/keyboard/types'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, kubectlTargetOf, scaleCommands } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Cluster ID */
  clusterId: string
  /** Resource namespace */
  namespace: string
  /** Resource type (deployments, statefulsets, replicasets) */
  resourceType: string
  /** Resources to scale (single or multiple for bulk) */
  resources: ResourceRef[]
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  /** Emits new replica count on confirm */
  confirm: [replicas: number]
}>()

// Min/max limits
const MIN_REPLICAS = 0
const MAX_REPLICAS = 100

// Replica count input
const newReplicas = ref(0)

// Input ref for auto-focus (B2: focus on input field, not confirm button)
const inputRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Bulk mode = multiple resources
const isBulkMode = computed(() => props.resources.length > 1)

// Human-readable resource type for title
const resourceTypeLabel = computed(() => {
  const labels: Record<string, string> = {
    deployments: 'Deployment',
    statefulsets: 'StatefulSet',
    replicasets: 'ReplicaSet',
  }
  return labels[props.resourceType] ?? props.resourceType
})

// Compute smart default based on current replicas
const smartDefault = computed(() => {
  // If any resource has replicas > 0 → 0 (scale down scenario)
  // If all resources have replicas = 0 → 1 (scale up scenario)
  const anyRunning = props.resources.some(r => (r.replicas ?? 0) > 0)
  return anyRunning ? 0 : 1
})

// The same scale as kubectl, following the typed replica count.
const desktop = isDesktopMode()
const kubectlCommands = computed(() =>
  scaleCommands(props.resources.map(kubectlTargetOf), newReplicas.value, contextOfPlatform(desktop)))

// Whether confirm is enabled (valid number >= 0)
const canConfirm = computed(() => {
  return newReplicas.value >= MIN_REPLICAS && newReplicas.value <= MAX_REPLICAS
})

// Initialize when dialog opens
watch(() => props.open, (open) => {
  if (open) {
    // Set smart default
    newReplicas.value = smartDefault.value

    // Focus input field and select text (B2: user can immediately type new value)
    focusTimeout.set(() => {
      const el = inputRef.value?.$el as HTMLInputElement | undefined
      if (el) {
        el.focus()
        el.select()
      }
    }, 100)
  } else {
    newReplicas.value = 0
  }
}, { immediate: true })

function increment(): void {
  if (newReplicas.value < MAX_REPLICAS) {
    newReplicas.value++
  }
}

function decrement(): void {
  if (newReplicas.value > MIN_REPLICAS) {
    newReplicas.value--
  }
}

/**
 * Handle arrow key navigation in the replicas input.
 * Left arrow decrements, right arrow increments.
 * event.preventDefault() prevents cursor movement in the number input.
 * Bounds are enforced by existing increment()/decrement() functions.
 */
function handleReplicasKeydown(event: KeyboardEvent): void {
  if (event.key === 'ArrowLeft') {
    event.preventDefault()
    decrement()
  } else if (event.key === 'ArrowRight') {
    event.preventDefault()
    increment()
  }
}

function handleInputChange(val: string | number): void {
  const value = typeof val === 'number' ? val : parseInt(val, 10)
  if (!isNaN(value)) {
    newReplicas.value = Math.max(MIN_REPLICAS, Math.min(MAX_REPLICAS, value))
  } else {
    // Empty or invalid → default to 0
    newReplicas.value = 0
  }
}

function handleConfirm(): void {
  emit('confirm', newReplicas.value)
  emit('update:open', false)
}

function handleCancel(): void {
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `scale-${useId()}`

// Track in stack for depth calculation
watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
}, { immediate: true })

// Cleanup on unmount
onUnmounted(() => {
  store.popDialog(dialogId)
})

// Setup keyboard handling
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
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle v-if="isBulkMode" class="font-medium">
          Scale {{ resources.length }} {{ resourceTypeLabel }}s
        </DialogTitle>
        <DialogTitle v-else class="font-medium">
          Scale {{ resourceTypeLabel }}
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        <template v-if="isBulkMode">
          Set replica count for {{ resources.length }} selected resources
        </template>
        <template v-else>
          Set replica count for <span class="font-medium text-foreground">{{ resources[0]?.name }}</span>
        </template>
      </DialogDescription>

      <!-- Content -->
      <div class="flex flex-col gap-4 py-2">
        <!-- Bulk mode info -->
        <div v-if="isBulkMode" class="p-3 bg-muted rounded-sm text-sm text-muted-foreground text-center">
          Same replica count will be applied to all {{ resources.length }} resources
        </div>

        <!-- Replicas input -->
        <div class="flex flex-col gap-2">
          <label class="text-sm text-muted-foreground">Replicas</label>
          <div class="flex items-center gap-2">
            <Button
              variant="outline"
              size="icon"
              :disabled="newReplicas <= MIN_REPLICAS"
              @click="decrement"
            >
              <Minus class="size-4" />
            </Button>
            <Input
              ref="inputRef"
              type="number"
              :model-value="String(newReplicas)"
              :min="MIN_REPLICAS"
              :max="MAX_REPLICAS"
              class="replicas-input w-20 text-center text-lg font-medium"
              @update:model-value="handleInputChange"
              @keydown="handleReplicasKeydown"
            />
            <Button
              variant="outline"
              size="icon"
              :disabled="newReplicas >= MAX_REPLICAS"
              @click="increment"
            >
              <Plus class="size-4" />
            </Button>
          </div>
        </div>
      </div>

      <KubectlEquivalent :commands="kubectlCommands" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button
          :disabled="!canConfirm"
          tabindex="-1"
          @click="handleConfirm"
        >
          Scale
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
/* Hide number input arrows */
.replicas-input::-webkit-outer-spin-button,
.replicas-input::-webkit-inner-spin-button {
  -webkit-appearance: none;
  margin: 0;
}

.replicas-input[type='number'] {
  -moz-appearance: textfield;
}
</style>
