<script lang="ts" setup>
/**
 * TopologyOptionsDialog - Dialog for configuring topology options
 *
 * Shows options for controlling topology graph generation:
 * - Max depth (1-5)
 * - Include categories (Pods, RBAC, Network, Storage, Config, Scaling)
 * - Check NetworkPolicy blocks
 *
 * Usage:
 * ```vue
 * <TopologyOptionsDialog
 *   v-model:open="showDialog"
 *   :initial-options="currentOptions"
 *   @confirm="handleOptionsChange"
 * />
 * ```
 */
import { ref, computed, watch, useId, onUnmounted } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { DEFAULT_TOPOLOGY_OPTIONS } from '../composables/useTopology'
import { KeyboardHint } from '@/components/ui/kbd'
import type { TopologyOptions } from '@/services/adapters/types'

const props = defineProps<{
  /** Whether dialog is open (v-model) */
  open: boolean
  /** Initial options (optional, defaults to DEFAULT_TOPOLOGY_OPTIONS) */
  initialOptions?: Partial<TopologyOptions>
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [options: Omit<TopologyOptions, 'timeoutSeconds' | 'maxNodes'>]
}>()

// Options state - local copy for editing in dialog
const maxDepth = ref(DEFAULT_TOPOLOGY_OPTIONS.maxDepth)
const includePods = ref(DEFAULT_TOPOLOGY_OPTIONS.includePods)
const includeRbac = ref(DEFAULT_TOPOLOGY_OPTIONS.includeRbac)
const includeNetwork = ref(DEFAULT_TOPOLOGY_OPTIONS.includeNetwork)
const includeStorage = ref(DEFAULT_TOPOLOGY_OPTIONS.includeStorage)
const includeConfig = ref(DEFAULT_TOPOLOGY_OPTIONS.includeConfig)
const includeScaling = ref(DEFAULT_TOPOLOGY_OPTIONS.includeScaling)
const checkNetworkPolicies = ref(DEFAULT_TOPOLOGY_OPTIONS.checkNetworkPolicies)

// Helper to sync local refs from options
function syncFromOptions(opts: Partial<TopologyOptions>) {
  maxDepth.value = opts.maxDepth ?? DEFAULT_TOPOLOGY_OPTIONS.maxDepth
  includePods.value = opts.includePods ?? DEFAULT_TOPOLOGY_OPTIONS.includePods
  includeRbac.value = opts.includeRbac ?? DEFAULT_TOPOLOGY_OPTIONS.includeRbac
  includeNetwork.value = opts.includeNetwork ?? DEFAULT_TOPOLOGY_OPTIONS.includeNetwork
  includeStorage.value = opts.includeStorage ?? DEFAULT_TOPOLOGY_OPTIONS.includeStorage
  includeConfig.value = opts.includeConfig ?? DEFAULT_TOPOLOGY_OPTIONS.includeConfig
  includeScaling.value = opts.includeScaling ?? DEFAULT_TOPOLOGY_OPTIONS.includeScaling
  checkNetworkPolicies.value = opts.checkNetworkPolicies ?? DEFAULT_TOPOLOGY_OPTIONS.checkNetworkPolicies
}

// Computed options object
const currentOptions = computed(() => ({
  maxDepth: maxDepth.value,
  includePods: includePods.value,
  includeRbac: includeRbac.value,
  includeNetwork: includeNetwork.value,
  includeStorage: includeStorage.value,
  includeConfig: includeConfig.value,
  includeScaling: includeScaling.value,
  checkNetworkPolicies: checkNetworkPolicies.value,
}))

function handleConfirm() {
  emit('confirm', currentOptions.value)
  emit('update:open', false)
}

function handleCancel() {
  emit('update:open', false)
}

// Handle dialog open/close from Dialog component (e.g., clicking overlay)
function handleOpenChange(open: boolean) {
  emit('update:open', open)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `topology-options-${useId()}`

// Sync values and track in dialog stack when open changes
watch(() => props.open, (open) => {
  if (open) {
    syncFromOptions(props.initialOptions ?? DEFAULT_TOPOLOGY_OPTIONS)
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
})

// Cleanup on unmount (if dialog still open)
onUnmounted(() => {
  store.popDialog(dialogId)
})

// Setup keyboard handling
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleCancel,
  onConfirm: handleConfirm,
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="topology-options-dialog max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Topology Options</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Configure which resources to include in the topology graph.
      </DialogDescription>

      <div class="options-grid">
        <!-- Max Depth -->
        <div class="option-row option-row--input">
          <label for="max-depth" class="option-label">
            Max Depth
          </label>
          <Input
            id="max-depth"
            v-model.number="maxDepth"
            type="number"
            min="1"
            max="5"
            class="option-input"
          />
        </div>

        <div class="options-divider" />

        <!-- Include categories -->
        <label class="option-row cursor-pointer">
          <Checkbox id="include-pods" v-model="includePods" tabindex="0" />
          <span class="option-label">Include individual Pods</span>
        </label>

        <label class="option-row cursor-pointer">
          <Checkbox id="include-rbac" v-model="includeRbac" tabindex="0" />
          <span class="option-label">RBAC (ServiceAccounts, Roles)</span>
        </label>

        <label class="option-row cursor-pointer">
          <Checkbox id="include-network" v-model="includeNetwork" tabindex="0" />
          <span class="option-label">Network (Services, Ingress)</span>
        </label>

        <label class="option-row cursor-pointer">
          <Checkbox id="include-storage" v-model="includeStorage" tabindex="0" />
          <span class="option-label">Storage (PVC, PV)</span>
        </label>

        <label class="option-row cursor-pointer">
          <Checkbox id="include-config" v-model="includeConfig" tabindex="0" />
          <span class="option-label">Config (ConfigMaps, Secrets)</span>
        </label>

        <label class="option-row cursor-pointer">
          <Checkbox id="include-scaling" v-model="includeScaling" tabindex="0" />
          <span class="option-label">Scaling (HPA, PDB)</span>
        </label>

        <div class="options-divider" />

        <!-- Advanced -->
        <label class="option-row cursor-pointer">
          <Checkbox id="check-network-policies" v-model="checkNetworkPolicies" tabindex="0" />
          <span class="option-label">Check NetworkPolicy blocks</span>
        </label>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" @click="handleConfirm">
          Apply
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.options-grid {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin: 16px 0;
}

.options-divider {
  height: 1px;
  background: var(--border);
  margin: 4px 0;
}

.option-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.option-row--input {
  justify-content: space-between;
}

.option-label {
  font-size: 0.875rem;
  cursor: pointer;
}

.option-input {
  width: 80px;
}
</style>
