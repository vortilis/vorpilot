<script lang="ts" setup>
/**
 * SetEnvDialog - Dialog for managing environment variables
 *
 * Allows adding, updating, and removing environment variables for containers.
 * Fetches current env vars via GetManifest.
 *
 * Usage:
 * ```vue
 * <SetEnvDialog
 *   v-model:open="showDialog"
 *   :cluster-id="clusterId"
 *   :namespace="namespace"
 *   :resource-type="resourceType"
 *   :resource-name="resourceName"
 *   @confirm="handleSetEnv"
 * />
 * ```
 */
import { computed, ref, watch, useId, onUnmounted, nextTick, type ComponentPublicInstance } from 'vue'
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
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useManifest } from '@/composables/useManifest'
import { useTimeout } from '@/composables/useTimeout'
import { useScoutClient } from '@/services/scoutClient'
import { Loader2, Plus, X } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, setEnvCommand } from '@/lib/kubectlEquivalent'
import KubectlEquivalent from './KubectlEquivalent.vue'

interface EnvFromSource {
  type: 'configmap' | 'secret'
  name: string
  prefix?: string
}

interface ContainerInfo {
  name: string
  env: Array<{ name: string; value: string; valueFrom?: string }>
  envFrom: EnvFromSource[]
}

interface EnvVarEdit {
  name: string
  value: string
  isNew: boolean
  /** If set, value comes from external source (secret/configmap) - read-only */
  valueFrom?: string
}

interface EnvFromEntry {
  key: string
  value: string
}

interface EnvFromKeysResult {
  entries: EnvFromEntry[]
  loading: boolean
  error?: string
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
  /** Emits container name, env vars to add/update, and vars to remove */
  confirm: [containerName: string, envVars: Array<{ name: string; value: string }>, removeVars: string[]]
}>()

// Manifest fetching
const { resource, isLoading, error, fetch, reset } = useManifest()

// Scout client for envFrom keys fetch
const client = useScoutClient()

// EnvFrom keys cache (session-scoped)
const envFromKeysCache = ref<Map<string, EnvFromKeysResult>>(new Map())

// Container state
const containers = ref<ContainerInfo[]>([])
const selectedContainer = ref('')

// Env vars editing
const envVars = ref<EnvVarEdit[]>([])
const removeVars = ref<string[]>([])

// Confirm button ref
const confirmButtonRef = ref<ComponentPublicInstance | null>(null)

// Env list container ref for auto-scroll
const envListRef = ref<HTMLElement | null>(null)

// Safe timeout with auto-cleanup on unmount
const focusTimeout = useTimeout()

// Current env vars for selected container
const currentEnvVars = computed(() => {
  const container = containers.value.find(c => c.name === selectedContainer.value)
  return container?.env ?? []
})

// Current envFrom sources for selected container (bulk imports)
const currentEnvFrom = computed(() => {
  const container = containers.value.find(c => c.name === selectedContainer.value)
  return container?.envFrom ?? []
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

// Whether confirm is enabled (has changes)
const hasChanges = computed(() => {
  // Has new vars
  const hasNewVars = envVars.value.some(v => v.isNew && v.name.trim() !== '')
  // Has modifications
  const hasModifiedVars = envVars.value.some(v => {
    if (v.isNew) return false
    const original = currentEnvVars.value.find(e => e.name === v.name)
    return original && original.value !== v.value
  })
  // Has removals
  const hasRemovals = removeVars.value.length > 0

  return hasNewVars || hasModifiedVars || hasRemovals
})

const canConfirm = computed(() => !isLoading.value && hasChanges.value)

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

      interface EnvVarRaw {
        name: string
        value?: string
        valueFrom?: {
          secretKeyRef?: { name: string; key: string }
          configMapKeyRef?: { name: string; key: string }
          fieldRef?: { fieldPath: string }
          resourceFieldRef?: { resource: string }
        }
      }

      interface EnvFromRaw {
        configMapRef?: { name: string }
        secretRef?: { name: string }
        prefix?: string
      }

      const containerList = podSpec?.containers as Array<{
        name: string
        env?: EnvVarRaw[]
        envFrom?: EnvFromRaw[]
      }> | undefined

      if (containerList && containerList.length > 0) {
        containers.value = containerList.map(c => ({
          name: c.name,
          env: (c.env ?? []).map(e => {
            // Detect valueFrom source
            let valueFrom: string | undefined
            if (e.valueFrom?.secretKeyRef) {
              valueFrom = `secret:${e.valueFrom.secretKeyRef.name}/${e.valueFrom.secretKeyRef.key}`
            } else if (e.valueFrom?.configMapKeyRef) {
              valueFrom = `configmap:${e.valueFrom.configMapKeyRef.name}/${e.valueFrom.configMapKeyRef.key}`
            } else if (e.valueFrom?.fieldRef) {
              valueFrom = `field:${e.valueFrom.fieldRef.fieldPath}`
            } else if (e.valueFrom?.resourceFieldRef) {
              valueFrom = `resource:${e.valueFrom.resourceFieldRef.resource}`
            }

            return {
              name: e.name,
              value: e.value ?? '',
              valueFrom,
            }
          }),
          // Extract envFrom (bulk imports from ConfigMap/Secret)
          envFrom: (c.envFrom ?? [])
            .map(ef => ({
              type: (ef.configMapRef ? 'configmap' : 'secret') as 'configmap' | 'secret',
              name: ef.configMapRef?.name ?? ef.secretRef?.name ?? '',
              prefix: ef.prefix,
            }))
            .filter(ef => ef.name),
        }))

        // Auto-select first container
        selectedContainer.value = containers.value[0].name
        loadEnvVars(containers.value[0].env)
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
    envVars.value = []
    removeVars.value = []
    envFromKeysCache.value.clear()
  }
}, { immediate: true })

// Reload env vars when container changes
watch(selectedContainer, (containerName) => {
  const container = containers.value.find(c => c.name === containerName)
  if (container) {
    loadEnvVars(container.env)
    removeVars.value = []
  }
})

function loadEnvVars(env: Array<{ name: string; value: string; valueFrom?: string }>): void {
  envVars.value = env.map(e => ({
    name: e.name,
    value: e.value,
    isNew: false,
    valueFrom: e.valueFrom,
  }))
}

function addEnvVar(): void {
  envVars.value.push({ name: '', value: '', isNew: true })
  // Auto-scroll to bottom after DOM update
  nextTick(() => {
    envListRef.value?.scrollTo({ top: envListRef.value.scrollHeight, behavior: 'smooth' })
  })
}

function removeEnvVar(index: number): void {
  const envVar = envVars.value[index]
  if (!envVar.isNew) {
    // Mark existing var for removal
    removeVars.value.push(envVar.name)
  }
  envVars.value.splice(index, 1)
}

// ─────────────────────────────────────────────────────────────────────────────
// EnvFrom Keys Fetch (for popup preview)
// ─────────────────────────────────────────────────────────────────────────────

async function fetchEnvFromKeys(source: EnvFromSource): Promise<void> {
  const cacheKey = `${source.type}:${source.name}`

  // Already fetched successfully
  const cached = envFromKeysCache.value.get(cacheKey)
  if (cached && !cached.loading && !cached.error) return

  // Set loading state (triggers reactivity)
  envFromKeysCache.value.set(cacheKey, { entries: [], loading: true })

  try {
    // Unary API call - same for Wails and gRPC-Web
    const response = await client.getManifest!({
      clusterId: props.clusterId,
      namespace: props.namespace,
      resourceType: source.type === 'configmap' ? 'configmaps' : 'secrets',
      name: source.name,
      format: 'json',
    })

    const manifest = JSON.parse(response.manifest) as Record<string, unknown>
    const data = manifest.data as Record<string, string> | undefined
    const entries: EnvFromEntry[] = data
      ? Object.entries(data)
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([key, value]) => ({ key, value }))
      : []

    envFromKeysCache.value.set(cacheKey, { entries, loading: false })
  } catch (e) {
    envFromKeysCache.value.set(cacheKey, {
      entries: [],
      loading: false,
      error: e instanceof Error ? e.message : 'Failed to fetch',
    })
  }
}

function handlePopoverOpen(source: EnvFromSource, open: boolean): void {
  if (open) {
    fetchEnvFromKeys(source)
  }
}

function getEnvFromKeys(source: EnvFromSource): EnvFromKeysResult {
  return envFromKeysCache.value.get(`${source.type}:${source.name}`) || { entries: [], loading: false }
}

// Vars to add or update: named ones that are new or changed.
const varsToUpdate = computed(() => envVars.value
  .filter(v => v.name.trim() !== '')
  .filter(v => {
    if (v.isNew) return true
    const original = currentEnvVars.value.find(e => e.name === v.name)
    return !original || original.value !== v.value
  })
  .map(v => ({ name: v.name.trim(), value: v.value })))

// Removals, without a var removed and then added again under the same name:
// it is set, not removed.
const varsToRemove = computed(() => {
  const set = new Set(varsToUpdate.value.map(v => v.name))
  return removeVars.value.filter(name => !set.has(name))
})

// The same change as kubectl, once there is one.
const desktop = isDesktopMode()
const kubectlCommands = computed(() => {
  if (!selectedContainer.value || (varsToUpdate.value.length === 0 && varsToRemove.value.length === 0)) return []
  const target = { clusterId: props.clusterId, kind: props.resourceType, name: props.resourceName, namespace: props.namespace }
  return [setEnvCommand(target, selectedContainer.value, varsToUpdate.value, varsToRemove.value, contextOfPlatform(desktop))]
})

function handleConfirm(): void {
  emit('confirm', selectedContainer.value, varsToUpdate.value, varsToRemove.value)
  emit('update:open', false)
}

function handleCancel(): void {
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `setenv-${useId()}`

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
        <DialogTitle class="font-medium">Edit Environment</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Manage environment variables for {{ resourceTypeLabel }}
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
              {{ container.name }}
            </option>
          </select>
        </div>

        <!-- envFrom sources (bulk imports) - click to see keys -->
        <div v-if="currentEnvFrom.length > 0" class="p-3 bg-muted/50 rounded-sm border border-input">
          <div class="text-xs text-muted-foreground mb-1.5">
            Also loading from:
          </div>
          <div class="flex flex-wrap gap-1.5">
            <Popover
              v-for="source in currentEnvFrom"
              :key="`${source.type}:${source.name}`"
              @update:open="(open: boolean) => handlePopoverOpen(source, open)"
            >
              <PopoverTrigger as-child>
                <button
                  type="button"
                  class="px-1.5 py-0.5 text-xs bg-muted rounded cursor-pointer hover:bg-accent transition-colors"
                >
                  <code>{{ source.type }}:{{ source.name }}{{ source.prefix ? ` (${source.prefix}*)` : '' }}</code>
                </button>
              </PopoverTrigger>
              <PopoverContent class="w-auto min-w-56 max-w-lg p-3" side="bottom" align="start">
                <div class="space-y-2">
                  <!-- Header -->
                  <div class="flex items-center gap-1.5 text-sm font-medium">
                    <span class="capitalize">{{ source.type }}</span>
                    <span class="text-muted-foreground">/</span>
                    <span class="text-primary">{{ source.name }}</span>
                  </div>

                  <!-- Prefix -->
                  <div v-if="source.prefix" class="text-xs text-muted-foreground">
                    Prefix: <code class="bg-muted px-1 rounded">{{ source.prefix }}</code>
                  </div>

                  <!-- Loading -->
                  <div v-if="getEnvFromKeys(source).loading" class="flex items-center gap-2 text-sm text-muted-foreground">
                    <Loader2 class="size-4 animate-spin" />
                    <span>Loading...</span>
                  </div>

                  <!-- Error -->
                  <div v-else-if="getEnvFromKeys(source).error" class="text-xs text-destructive">
                    {{ getEnvFromKeys(source).error }}
                  </div>

                  <!-- Entries -->
                  <template v-else>
                    <div v-if="getEnvFromKeys(source).entries.length === 0" class="text-xs text-muted-foreground italic">
                      No keys
                    </div>
                    <div v-else class="space-y-1">
                      <div class="text-xs text-muted-foreground">
                        {{ getEnvFromKeys(source).entries.length }} keys:
                      </div>
                      <div class="max-h-40 overflow-y-auto space-y-0.5">
                        <code
                          v-for="entry in getEnvFromKeys(source).entries"
                          :key="entry.key"
                          class="block text-xs break-all"
                        ><span class="text-foreground">{{ source.prefix ? `${source.prefix}${entry.key}` : entry.key }}</span><span class="text-muted-foreground">=</span><span :class="source.type === 'secret' ? 'text-muted-foreground italic' : 'text-primary'">{{ source.type === 'secret' ? '***' : entry.value }}</span></code>
                      </div>
                    </div>
                  </template>

                  <!-- Security note for secrets -->
                  <div v-if="source.type === 'secret'" class="text-xs text-muted-foreground italic border-t border-border pt-2 mt-2">
                    Values hidden
                  </div>
                </div>
              </PopoverContent>
            </Popover>
          </div>
        </div>

        <!-- Env vars list -->
        <div class="flex flex-col gap-2">
          <label class="text-sm text-muted-foreground">Environment Variables</label>

          <div v-if="envVars.length === 0" class="p-4 text-center text-sm text-muted-foreground bg-muted rounded-sm">
            No environment variables defined
          </div>

          <div v-else ref="envListRef" class="flex flex-col gap-3 max-h-[280px] overflow-y-auto p-3 border border-input rounded-sm">
            <div
              v-for="(envVar, index) in envVars"
              :key="index"
              class="flex gap-2"
            >
              <!-- Key/Value inputs -->
              <div class="flex-1 flex flex-col gap-1.5">
                <Input
                  v-model="envVar.name"
                  type="text"
                  placeholder="KEY"
                  class="font-mono text-sm tracking-wide"
                  :disabled="!envVar.isNew"
                />
                <!-- Value from external source (read-only) -->
                <div
                  v-if="envVar.valueFrom"
                  class="flex items-center h-9 px-3 bg-muted rounded-sm text-sm text-muted-foreground italic"
                  :title="envVar.valueFrom"
                >
                  {{ envVar.valueFrom }}
                </div>
                <!-- Editable value -->
                <Input
                  v-else
                  v-model="envVar.value"
                  type="text"
                  placeholder="value"
                  class="text-sm"
                />
              </div>

              <!-- Remove button with bracket -->
              <div class="flex flex-col items-center shrink-0">
                <span class="text-primary/40 text-lg leading-none">╮</span>
                <Button
                  variant="ghost"
                  size="icon"
                  class="text-muted-foreground hover:text-destructive"
                  @click="removeEnvVar(index)"
                >
                  <X class="size-4" />
                </Button>
                <span class="text-primary/40 text-lg leading-none">╯</span>
              </div>
            </div>
          </div>

          <Button
            variant="outline"
            size="sm"
            class="self-start gap-1"
            @click="addEnvVar"
          >
            <Plus class="size-4" />
            Add Variable
          </Button>
        </div>

        <!-- Pending removals indicator -->
        <div v-if="removeVars.length > 0" class="flex flex-wrap items-center gap-1.5 py-2 px-3 bg-destructive/10 rounded-sm">
          <span class="text-xs text-destructive">Will remove:</span>
          <code
            v-for="name in removeVars"
            :key="name"
            class="px-1.5 py-0.5 text-xs text-destructive bg-destructive/20 rounded"
          >{{ name }}</code>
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
          Update Env
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

