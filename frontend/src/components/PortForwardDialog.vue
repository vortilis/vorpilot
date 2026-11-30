<script lang="ts" setup>
/**
 * PortForwardDialog - Dialog for creating port-forward sessions
 *
 * Fetches available ports via GetExposedPorts. Desktop validates the local
 * port before submission; where the adapter cannot (a remote session, whose
 * local helper binds the port), the bind is checked when it opens.
 * Shows discovered ports as radio options + custom port option.
 * If no ports discovered, defaults to custom port input. Once a remote session
 * exists, its body is the extension's (extensions/types.ts portForward
 * dialogPanel): handing it to the helper and its state.
 *
 * Usage: Controlled via actionDialogsStore.showCustomDialog('action.portForward')
 */
import { computed, ref, watch, useId, onUnmounted } from 'vue'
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
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Label } from '@/components/ui/label'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useScoutClient } from '@/services/scoutClient'
import type { ExposedPort } from '@/services/adapters/types'
import type { PortForwardSession } from '@/stores/portForwardStore'
import { useDebounceFn } from '@vueuse/core'
import { Loader2, AlertCircle } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, portForwardCommand } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'
import { extension } from '@/extensions/registry'

/** Remote port-forward, if the extension brings it. */
const remote = extension().portForward

const props = defineProps<{
  open: boolean
  clusterId: string
  namespace: string
  targetType: 'pod' | 'service'
  targetName: string
  createSession: (params: { targetPort: number; localPort: number }) => Promise<PortForwardSession>
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [params: { targetPort: number; localPort: number }]
}>()

// Dialog keyboard integration
const dialogsStore = useActionDialogsStore()
const dialogId = `port-forward-${useId()}`

// Get scoutClient for API calls
const client = useScoutClient()

// State
const exposedPorts = ref<ExposedPort[]>([])
const selectedPortValue = ref<string>('') // "port:containerName" or "custom"
const customPort = ref<number | undefined>(undefined)
const localPort = ref<number | undefined>(undefined)
const localPortAvailable = ref<boolean | null>(null)
const canForward = ref(true)
const cantForwardReason = ref('')
const isLoading = ref(false)
const isCreating = ref(false)
const createError = ref('')
// A remote session just created: the dialog shows the extension's panel for it.
const remoteSession = ref<PortForwardSession | null>(null)
const submittedParams = ref<{ targetPort: number; localPort: number } | null>(null)

// Computed: actual target port
const targetPort = computed(() => {
  if (selectedPortValue.value === 'custom') {
    return customPort.value
  }
  const port = parseInt(selectedPortValue.value.split(':')[0], 10)
  return isNaN(port) ? null : port
})

// The same forward as kubectl — only for a local forward: a remote one (the
// extension's) runs through the hub, which a local kubectl does not.
const desktop = isDesktopMode()
const kubectlCommands = computed(() => {
  if (remote || !targetPort.value || !localPort.value) return []
  const target = {
    clusterId: props.clusterId, kind: props.targetType === 'pod' ? 'pods' : 'services',
    name: props.targetName, namespace: props.namespace,
  }
  return [portForwardCommand(target, localPort.value, targetPort.value, contextOfPlatform(desktop))]
})

// Local port validation with debounce
const checkPort = useDebounceFn(async (port: number) => {
  if (port > 0 && port < 65536 && client.checkLocalPortAvailable) {
    localPortAvailable.value = await client.checkLocalPortAvailable(port)
  } else {
    localPortAvailable.value = null
  }
}, 300)

watch(localPort, (port) => {
  if (port !== undefined) checkPort(port)
  else localPortAvailable.value = null
})

// Can confirm
const canConfirm = computed(() => {
  return remoteSession.value === null &&
    canForward.value &&
    targetPort.value !== null &&
    targetPort.value !== undefined &&
    localPort.value !== undefined &&
    localPort.value > 0 &&
    localPort.value < 65536 &&
    (!client.checkLocalPortAvailable || localPortAvailable.value === true) &&
    !isCreating.value
})

// Load data on open
async function loadData() {
  if (!client.canPortForward || !client.getExposedPorts) {
    canForward.value = false
    cantForwardReason.value = 'Port forward not supported in this mode'
    return
  }

  isLoading.value = true
  try {
    const [canResult, ports] = await Promise.all([
      client.canPortForward(props.clusterId, props.namespace, props.targetType, props.targetName),
      client.getExposedPorts(props.clusterId, props.namespace, props.targetType, props.targetName),
    ])

    canForward.value = canResult.canForward
    cantForwardReason.value = canResult.reason || ''
    exposedPorts.value = ports || []

    // Default selection: first port or custom if no ports discovered
    if (ports && ports.length > 0) {
      const firstPort = ports[0]
      selectedPortValue.value = `${firstPort.port}:${firstPort.containerName || ''}`
      localPort.value = firstPort.port
    } else {
      selectedPortValue.value = 'custom'
    }
  } catch {
    canForward.value = false
    cantForwardReason.value = 'Failed to load port information'
  } finally {
    isLoading.value = false
  }
}

function resetState() {
  exposedPorts.value = []
  selectedPortValue.value = ''
  customPort.value = undefined
  localPort.value = undefined
  localPortAvailable.value = null
  canForward.value = true
  cantForwardReason.value = ''
  createError.value = ''
  remoteSession.value = null
  submittedParams.value = null
}

async function handleForward() {
  if (!canConfirm.value || targetPort.value == null || localPort.value == null) return

  isCreating.value = true
  createError.value = ''
  const params = {
    targetPort: targetPort.value,
    localPort: localPort.value,
  }
  try {
    const session = await props.createSession(params)
    if (session.mode === 'remote') {
      remoteSession.value = session
      submittedParams.value = params
    } else {
      emit('confirm', params)
    }
  } catch (error) {
    createError.value = error instanceof Error ? error.message : String(error)
  } finally {
    isCreating.value = false
  }
}

function handleCancel() {
  if (remoteSession.value && submittedParams.value) {
    emit('confirm', submittedParams.value)
    return
  }
  emit('update:open', false)
}

function handleOpenChange(open: boolean) {
  if (!open) handleCancel()
}

// Keyboard integration (must be after handleForward is defined)
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleCancel,
  onConfirm: handleForward,
  depth: computed(() => dialogsStore.getDialogDepth(dialogId)),
})

// Watch open prop (must be after loadData and resetState are defined)
watch(() => props.open, (open) => {
  if (open) {
    dialogsStore.pushDialog(dialogId)
    loadData()
  } else {
    dialogsStore.popDialog(dialogId)
    resetState()
  }
}, { immediate: true })

// Cleanup on forced unmount (e.g., parent component removed while dialog is still open).
// The watch above covers the normal close path; onUnmounted covers the edge case where
// open is still true when the component is destroyed. Calling popDialog twice is safe
// (idempotent by design in actionDialogsStore).
onUnmounted(() => {
  dialogsStore.popDialog(dialogId)
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Port Forward</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        {{ targetType === 'pod' ? 'Pod' : 'Service' }}: <span class="font-medium text-foreground">{{ targetName }}</span>
      </DialogDescription>

      <!-- A remote session: handing it to its helper is the extension's. -->
      <template v-if="remoteSession">
        <component
          :is="remote.dialogPanel"
          v-if="remote?.dialogPanel"
          :session="remoteSession"
          :cluster-id="clusterId"
        />
        <p v-else class="text-sm text-muted-foreground">
          The port forward was created for a local helper.
        </p>
      </template>

      <!-- Loading -->
      <div v-else-if="isLoading" class="flex items-center justify-center py-8">
        <Loader2 class="size-6 animate-spin text-muted-foreground" />
      </div>

      <!-- Can't forward error -->
      <div v-else-if="!canForward" class="flex items-start gap-3 p-4 rounded-md bg-destructive/10">
        <AlertCircle class="size-5 text-destructive shrink-0 mt-0.5" />
        <div class="text-sm text-destructive">{{ cantForwardReason }}</div>
      </div>

      <!-- Port selection -->
      <div v-else class="space-y-4">
        <div v-if="createError" class="flex items-start gap-3 rounded-md bg-destructive/10 p-3">
          <AlertCircle class="mt-0.5 size-4 shrink-0 text-destructive" />
          <p class="text-sm text-destructive">{{ createError }}</p>
        </div>
        <!-- Target port selection -->
        <div class="space-y-2">
          <Label>Target Port</Label>
          <RadioGroup v-model="selectedPortValue" class="space-y-2">
            <div
              v-for="port in exposedPorts"
              :key="port.port"
              class="flex items-center space-x-2"
            >
              <RadioGroupItem :value="`${port.port}:${port.containerName || ''}`" :id="`port-${port.port}`" />
              <Label :for="`port-${port.port}`" class="font-normal">
                {{ port.port }}/{{ port.protocol }}
                <span v-if="port.name" class="text-muted-foreground ml-1">({{ port.name }})</span>
                <span v-if="port.containerName" class="text-muted-foreground ml-1">- {{ port.containerName }}</span>
              </Label>
            </div>

            <!-- Custom port option -->
            <div class="flex items-center space-x-2">
              <RadioGroupItem value="custom" id="port-custom" />
              <Label for="port-custom" class="font-normal">Custom port</Label>
              <Input
                v-if="selectedPortValue === 'custom'"
                v-model.number="customPort"
                type="number"
                min="1"
                max="65535"
                placeholder="Port"
                class="w-24 h-8"
              />
            </div>
          </RadioGroup>
        </div>

        <!-- Local port input -->
        <div class="space-y-2">
          <Label for="local-port">Local Port</Label>
          <div class="flex items-center gap-2">
            <Input
              id="local-port"
              v-model.number="localPort"
              type="number"
              min="1"
              max="65535"
              placeholder="Local port"
              class="w-32"
            />
            <span
              v-if="localPortAvailable === false"
              class="text-sm text-destructive"
            >Port in use</span>
            <span
              v-else-if="localPortAvailable === true"
              class="text-sm text-status-success"
            >Available</span>
            <span
              v-else-if="!client.checkLocalPortAvailable"
              class="text-sm text-muted-foreground"
            >Checked when the port forward opens</span>
          </div>
        </div>

        <!-- Service hint -->
        <p v-if="targetType === 'service'" class="text-sm text-muted-foreground">
          Will connect to first available pod
        </p>
      </div>

      <KubectlEquivalent :commands="kubectlCommands" :with-context="desktop" />

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          {{ remoteSession ? 'Done' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button
          v-if="!remoteSession"
          tabindex="-1"
          :disabled="!canConfirm"
          @click="handleForward"
        >
          <Loader2 v-if="isCreating" class="size-4 animate-spin mr-2" />
          Forward
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
