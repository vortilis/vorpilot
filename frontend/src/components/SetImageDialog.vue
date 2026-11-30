<script lang="ts" setup>
/**
 * SetImageDialog - Dialog for updating container image
 *
 * Fetches current containers via GetManifest and allows user to select
 * container and set new image.
 *
 * Usage:
 * ```vue
 * <SetImageDialog
 *   v-model:open="showDialog"
 *   :cluster-id="clusterId"
 *   :namespace="namespace"
 *   :resource-type="resourceType"
 *   :resource-name="resourceName"
 *   @confirm="handleSetImage"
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
import { Loader2 } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, setImageCommand } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'

interface ContainerInfo {
  name: string
  image: string
  isInit?: boolean
}

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Cluster ID */
  clusterId: string
  /** Resource namespace */
  namespace: string
  /** Resource type (deployments, statefulsets, daemonsets, replicasets) */
  resourceType: string
  /** Resource name */
  resourceName: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  /** Emits container name and new image on confirm */
  confirm: [containerName: string, image: string]
}>()

// Manifest fetching
const { resource, isLoading, error, fetch, reset } = useManifest()

// Container state
const containers = ref<ContainerInfo[]>([])
const selectedContainer = ref('')
const newImage = ref('')

// Confirm button ref for auto-focus
const confirmButtonRef = ref<ComponentPublicInstance | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Current image for selected container
const currentImage = computed(() => {
  const container = containers.value.find(c => c.name === selectedContainer.value)
  return container?.image ?? ''
})

// Human-readable resource type for description
const resourceTypeLabel = computed(() => {
  const labels: Record<string, string> = {
    deployments: 'Deployment',
    statefulsets: 'StatefulSet',
    daemonsets: 'DaemonSet',
    replicasets: 'ReplicaSet',
  }
  return labels[props.resourceType] ?? props.resourceType
})

// Whether confirm is enabled
const canConfirm = computed(() => {
  return !isLoading.value &&
    selectedContainer.value !== '' &&
    newImage.value !== '' &&
    newImage.value !== currentImage.value
})

// The same change as kubectl, once there is one to confirm.
const desktop = isDesktopMode()
const kubectlCommands = computed(() => {
  if (!canConfirm.value) return []
  const target = { clusterId: props.clusterId, kind: props.resourceType, name: props.resourceName, namespace: props.namespace }
  return [setImageCommand(target, selectedContainer.value, newImage.value, contextOfPlatform(desktop))]
})

// Fetch manifest when dialog opens
watch(() => props.open, async (open) => {
  if (open) {
    await fetch({
      clusterId: props.clusterId,
      namespace: props.namespace,
      resourceType: props.resourceType,
      name: props.resourceName,
    })

    // Extract containers from manifest
    if (resource.value) {
      const spec = resource.value.spec as Record<string, unknown> | undefined
      const template = spec?.template as Record<string, unknown> | undefined
      const podSpec = template?.spec as Record<string, unknown> | undefined
      const containerList = podSpec?.containers as Array<{ name: string; image: string }> | undefined
      const initContainerList = podSpec?.initContainers as Array<{ name: string; image: string }> | undefined

      const allContainers: ContainerInfo[] = []

      // Add regular containers
      if (containerList && containerList.length > 0) {
        allContainers.push(...containerList.map(c => ({
          name: c.name,
          image: c.image,
        })))
      }

      // Add init containers (marked with isInit)
      if (initContainerList && initContainerList.length > 0) {
        allContainers.push(...initContainerList.map(c => ({
          name: c.name,
          image: c.image,
          isInit: true,
        })))
      }

      if (allContainers.length > 0) {
        containers.value = allContainers

        // Auto-select first container
        selectedContainer.value = containers.value[0].name
        newImage.value = containers.value[0].image
      }
    }

    // Focus confirm button after loading
    focusTimeout.set(() => {
      const el = confirmButtonRef.value?.$el as HTMLElement | undefined
      el?.focus()
    }, 100)
  } else {
    reset()
    containers.value = []
    selectedContainer.value = ''
    newImage.value = ''
  }
}, { immediate: true })

// Update newImage when container changes
watch(selectedContainer, (containerName) => {
  const container = containers.value.find(c => c.name === containerName)
  if (container) {
    newImage.value = container.image
  }
})

function handleConfirm(): void {
  emit('confirm', selectedContainer.value, newImage.value)
  emit('update:open', false)
}

function handleCancel(): void {
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `setimage-${useId()}`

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
    <DialogContent ref="dialogRef" class="max-w-md">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Set Image</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Update container image for {{ resourceTypeLabel }}
        <span class="font-medium text-primary">{{ resourceName }}</span>
      </DialogDescription>

      <!-- Loading state -->
      <div v-if="isLoading" class="flex items-center justify-center gap-3 p-6 text-muted-foreground">
        <Loader2 class="size-6 animate-spin" />
        <span>Loading containers...</span>
      </div>

      <!-- Error state -->
      <div v-else-if="error" class="p-4 text-center text-destructive">
        {{ error }}
      </div>

      <!-- No containers -->
      <div v-else-if="containers.length === 0" class="p-4 text-center text-destructive">
        No containers found
      </div>

      <!-- Content -->
      <div v-else class="flex flex-col gap-4 py-2">
        <!-- Container selector -->
        <div class="flex flex-col gap-1.5">
          <label class="text-sm text-muted-foreground">Container</label>
          <select
            v-model="selectedContainer"
            class="w-full h-9 px-3 py-2 bg-background border border-input rounded-sm text-sm focus:outline-hidden focus:ring-2 focus:ring-ring"
          >
            <option
              v-for="container in containers"
              :key="container.name"
              :value="container.name"
            >
              {{ container.isInit ? `(init) ${container.name}` : container.name }}
            </option>
          </select>
        </div>

        <!-- Current image (read-only) -->
        <div class="flex flex-col gap-1.5">
          <label class="text-sm text-muted-foreground">Current Image</label>
          <code class="block px-3 py-2 bg-muted rounded-sm text-sm text-muted-foreground break-all">{{ currentImage }}</code>
        </div>

        <!-- New image input -->
        <div class="flex flex-col gap-1.5">
          <label class="text-sm text-muted-foreground">New Image</label>
          <Input
            v-model="newImage"
            type="text"
            placeholder="nginx:1.21.0"
            class="w-full"
          />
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
          Update Image
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

