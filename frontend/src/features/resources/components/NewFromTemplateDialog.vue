<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-md">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">New from Template</DialogTitle>
      </DialogHeader>

      <div class="space-y-4">
        <!-- Name -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Name:</label>
          <Input
            ref="nameInputRef"
            :model-value="name"
            placeholder="myservice"
            @update:model-value="handleNameChange"
            :class="{ 'border-destructive': nameError }"
          />
          <p v-if="nameError" class="text-xs text-destructive">
            {{ nameError }}
          </p>
        </div>

        <!-- Namespace -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Namespace:</label>
          <Input
            v-model="namespace"
          />
          <p
            v-if="namespace && namespaceExists === false"
            class="text-xs text-muted-foreground"
          >
            Namespace will be created
          </p>
        </div>

        <!-- Selector (disabled, computed) -->
        <div class="space-y-1">
          <label class="text-sm font-medium">Selector:</label>
          <Input :model-value="selector" disabled class="bg-muted" />
        </div>

        <!-- Workload Type -->
        <div class="space-y-2">
          <label class="text-sm font-medium">Workload Type:</label>
          <RadioGroup v-model="workloadType" class="flex gap-4">
            <div class="flex items-center gap-2">
              <RadioGroupItem value="Deployment" id="workload-deployment" />
              <label for="workload-deployment" class="text-sm cursor-pointer">
                Deployment
              </label>
            </div>
            <div class="flex items-center gap-2">
              <RadioGroupItem value="StatefulSet" id="workload-statefulset" />
              <label for="workload-statefulset" class="text-sm cursor-pointer">
                StatefulSet
              </label>
            </div>
            <div class="flex items-center gap-2">
              <RadioGroupItem value="DaemonSet" id="workload-daemonset" />
              <label for="workload-daemonset" class="text-sm cursor-pointer">
                DaemonSet
              </label>
            </div>
          </RadioGroup>
        </div>

        <!-- Additional Resources -->
        <div class="space-y-2">
          <label class="text-sm font-medium">Additional Resources:</label>
          <div class="space-y-2">
            <!-- Service -->
            <div class="flex items-center gap-2">
              <Checkbox id="include-service" v-model="includeService" tabindex="0" />
              <label for="include-service" class="text-sm cursor-pointer">
                Service
              </label>
              <DropdownMenu v-if="includeService">
                <DropdownMenuTrigger as-child>
                  <Button variant="outline" size="sm" class="h-6 px-2 ml-2">
                    {{ serviceType }}
                    <ChevronDown class="size-3 ml-1" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent>
                  <DropdownMenuRadioGroup v-model="serviceType">
                    <DropdownMenuRadioItem value="ClusterIP">
                      ClusterIP
                    </DropdownMenuRadioItem>
                    <DropdownMenuRadioItem value="NodePort">
                      NodePort
                    </DropdownMenuRadioItem>
                    <DropdownMenuRadioItem value="LoadBalancer">
                      LoadBalancer
                    </DropdownMenuRadioItem>
                  </DropdownMenuRadioGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>

            <!-- ServiceAccount -->
            <div class="flex items-center gap-2">
              <Checkbox
                id="include-serviceaccount"
                v-model="includeServiceAccount"
                tabindex="0"
                :disabled="includeRbac"
              />
              <label
                for="include-serviceaccount"
                class="text-sm cursor-pointer"
                :class="{ 'text-muted-foreground': includeRbac }"
              >
                ServiceAccount
              </label>
            </div>

            <!-- Role + RoleBinding -->
            <div class="flex items-center gap-2">
              <Checkbox id="include-rbac" v-model="includeRbac" tabindex="0" />
              <label for="include-rbac" class="text-sm cursor-pointer">
                Role + RoleBinding (readonly)
              </label>
            </div>

            <!-- PVC -->
            <div class="flex items-center gap-2">
              <Checkbox id="include-pvc" v-model="includePvc" tabindex="0" />
              <label for="include-pvc" class="text-sm cursor-pointer">
                PersistentVolumeClaim
              </label>
            </div>
          </div>
        </div>
      </div>

      <DialogFooter>
        <Button variant="ghost" tabindex="-1" @click="emit('update:open', false)">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!canGenerate" @click="handleGenerate">
          Generate
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<script setup lang="ts">
/**
 * NewFromTemplateDialog - Dialog for generating Kubernetes manifests.
 * Allows configuring workload type, namespace, and additional resources.
 * Keyboard integration via useDialogKeyboard (Enter generates, Escape cancels).
 */
import { ref, computed, watch, onUnmounted, useId } from 'vue'
import { useDebounceFn } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { useContextStore } from '@/stores/contextStore'
import { useTimeout } from '@/composables/useTimeout'
import {
  generateManifest,
  getDns1123Error,
  type ManifestGeneratorConfig,
} from '../utils/manifestGenerator'
import type { WorkloadType, ServiceType } from '../utils/manifestTemplates'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { ChevronDown } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const props = defineProps<{
  open: boolean
  clusterId: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  generated: [yaml: string]
}>()

const client = useScoutClient()
const contextStore = useContextStore()
const focusTimeout = useTimeout()

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const dialogsStore = useActionDialogsStore()
const dialogId = `new-from-template-${useId()}`

watch(
  () => props.open,
  (open) => {
    if (open) {
      dialogsStore.pushDialog(dialogId)
    } else {
      dialogsStore.popDialog(dialogId)
    }
  },
  { immediate: true },
  // NOTE: second watch on props.open — existing watch below handles focus and form reset.
)

onUnmounted(() => {
  dialogsStore.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => {
    // No textarea guard needed (no textarea in this dialog).
    // RadioGroup/Checkbox use Space for activation, not Enter.
    handleGenerate()
  },
  depth: computed(() => dialogsStore.getDialogDepth(dialogId)),
})

// Form state
const name = ref('')
const namespace = ref('')
const workloadType = ref<WorkloadType>('Deployment')
const includeService = ref(false)
const serviceType = ref<ServiceType>('ClusterIP')
const includeServiceAccount = ref(false)
const includeRbac = ref(false)
const includePvc = ref(false)

// UI refs
const nameInputRef = ref<InstanceType<typeof import('@/components/ui/input').Input> | null>(null)

// Namespace existence check: null = not checked, true = exists, false = doesn't exist
const namespaceExists = ref<boolean | null>(null)

// Computed values
const selector = computed(() => (name.value ? `selector-${name.value}` : ''))

const nameError = computed(() => {
  const trimmed = name.value.trim()
  if (!trimmed) return null
  return getDns1123Error(trimmed)
})

const canGenerate = computed(() => name.value.trim() && !nameError.value)

// Auto-enable ServiceAccount when RBAC is enabled
watch(includeRbac, (value) => {
  if (value) includeServiceAccount.value = true
})

// Handle name input with auto-lowercase
function handleNameChange(value: string | number): void {
  name.value = String(value).toLowerCase()
}

// Debounced namespace existence check
const checkNamespace = useDebounceFn(async (ns: string) => {
  if (!ns) {
    namespaceExists.value = null
    return
  }
  if (!client.getResource) {
    namespaceExists.value = false
    return
  }
  try {
    await client.getResource({
      clusterId: props.clusterId,
      namespace: '', // Namespaces are cluster-scoped
      resourceType: 'namespaces',
      name: ns,
    })
    namespaceExists.value = true
  } catch {
    // On any error assume namespace doesn't exist (safe default)
    namespaceExists.value = false
  }
}, 300)

// Watch namespace changes for existence check
watch(namespace, (ns) => {
  namespaceExists.value = null // Reset while checking
  checkNamespace(ns.trim())
})

// Handle generate
function handleGenerate(): void {
  if (!canGenerate.value) return

  const config: ManifestGeneratorConfig = {
    name: name.value.trim(),
    namespace: namespace.value.trim(),
    selector: selector.value,
    workloadType: workloadType.value,
    includeService: includeService.value,
    serviceType: serviceType.value,
    includeServiceAccount: includeServiceAccount.value,
    includeRbac: includeRbac.value,
    includePvc: includePvc.value,
  }

  // Pass false if null (not checked) - safe because either namespace is empty
  // (no Namespace resource needed) or check failed (add Namespace to be safe)
  const yaml = generateManifest(config, namespaceExists.value ?? false)
  emit('generated', yaml)
  emit('update:open', false)
}

// Dialog open/close handling
watch(
  () => props.open,
  (open) => {
    if (open) {
      // Initialize namespace from contextStore
      namespace.value = contextStore.namespace ?? ''
      focusTimeout.set(() => {
        // Input component wraps native input - need to access via $el
        const el = nameInputRef.value?.$el?.querySelector('input') ?? nameInputRef.value?.$el
        ;(el as HTMLElement)?.focus()
      }, 100)
      // Check namespace existence if preset
      if (namespace.value) {
        checkNamespace(namespace.value)
      }
    } else {
      // Reset form
      name.value = ''
      namespace.value = ''
      workloadType.value = 'Deployment'
      includeService.value = false
      serviceType.value = 'ClusterIP'
      includeServiceAccount.value = false
      includeRbac.value = false
      includePvc.value = false
      namespaceExists.value = null
    }
  }
)
</script>
