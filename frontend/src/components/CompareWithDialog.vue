<script setup lang="ts">
/**
 * CompareWithDialog — picks the other side of "Compare with…": a cluster of
 * the live catalog, a namespace and a name of the same resource type. It
 * starts on the source's cluster, namespace and name, so comparing the same
 * resource in another cluster is a cluster choice and Enter.
 *
 * All three are SearchSelects (the app's popover list with search). Namespace
 * and name list the namespaces of the chosen cluster and up to SUGGESTIONS
 * resources of the type in the chosen namespace (none for Secrets), read when
 * the cluster or namespace changes; the search text can be taken as the value
 * ("Use “…”"), so a list that cannot be read (no permission to list
 * namespaces, for instance) still lets the name be typed. A cluster-scoped
 * type has no namespace. While a list is open, Enter picks in it rather than
 * confirming the dialog.
 */
import { computed, onUnmounted, reactive, ref, useId, watch } from 'vue'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import SearchSelect from './SearchSelect.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useScoutClient } from '@/services/scoutClient'
import { clusterLabel } from '@/lib/clusterDisplay'
import type { CompareSide } from '@/lib/resourceCompare'

const props = defineProps<{
  open: boolean
  /** The resource the comparison starts from. */
  source: CompareSide
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [target: CompareSide]
}>()

/**
 * How many names (and namespaces) a list read suggests at most. The read
 * returns whole objects, so it stays small.
 */
const SUGGESTIONS = 200
/**
 * Types whose names are not suggested: a list would bring every object's
 * content (secret values, Helm release secrets of hundreds of KB each) into
 * the page only to show names.
 */
const NO_NAME_SUGGESTIONS = new Set(['secrets'])
/** Wait after the namespace is typed before listing its names. */
const NAME_LIST_DELAY_MS = 300

const clustersStore = useClustersStore()
const client = useScoutClient()

const clusterId = ref('')
const namespace = ref('')
const name = ref('')
const namespaceOptions = ref<string[]>([])
const nameOptions = ref<string[]>([])
const namespacesLoading = ref(false)
const namesLoading = ref(false)
/** An open picker owns Enter (it picks an item); the dialog confirms only when none is. */
const pickerOpen = reactive({ cluster: false, namespace: false, name: false })

const namespaced = computed(() => props.source.namespace !== '')
const clusters = computed(() => clustersStore.clusters.map(c => ({ value: c.context, label: clusterLabel(c) })))
const target = computed<CompareSide>(() => ({
  clusterId: clusterId.value,
  resourceType: props.source.resourceType,
  namespace: namespaced.value ? namespace.value.trim() : '',
  name: name.value.trim(),
}))
const sameAsSource = computed(() =>
  target.value.clusterId === props.source.clusterId && target.value.namespace === props.source.namespace &&
  target.value.name === props.source.name)
const canConfirm = computed(() =>
  !!target.value.clusterId && !!target.value.name && (!namespaced.value || !!target.value.namespace) && !sameAsSource.value)

// A list that lands after the cluster or namespace changed again is dropped.
let namespaceRead = 0
let nameRead = 0

async function names(cluster: string, ns: string, resourceType: string): Promise<string[]> {
  if (!client.listResources || !cluster) return []
  try {
    const response = await client.listResources({ clusterId: cluster, namespace: ns, resourceType, limit: SUGGESTIONS })
    return response.items
      .map(item => (item.metadata as { name?: string } | undefined)?.name ?? '')
      .filter(Boolean)
      .sort()
  } catch {
    return []
  }
}

async function loadNamespaces(): Promise<void> {
  const started = ++namespaceRead
  namespacesLoading.value = namespaced.value
  const found = namespaced.value ? await names(clusterId.value, '', 'namespaces') : []
  if (started !== namespaceRead) return
  namespaceOptions.value = found
  namespacesLoading.value = false
}

async function loadNames(): Promise<void> {
  const started = ++nameRead
  if ((namespaced.value && !namespace.value.trim()) || NO_NAME_SUGGESTIONS.has(props.source.resourceType)) {
    nameOptions.value = []
    namesLoading.value = false
    return
  }
  namesLoading.value = true
  const found = await names(clusterId.value, namespaced.value ? namespace.value.trim() : '', props.source.resourceType)
  if (started !== nameRead) return
  nameOptions.value = found
  namesLoading.value = false
}

let nameTimer: ReturnType<typeof setTimeout> | null = null
function cancelNamesSoon(): void {
  if (nameTimer) clearTimeout(nameTimer)
  nameTimer = null
}
function loadNamesSoon(): void {
  cancelNamesSoon()
  nameTimer = setTimeout(() => { nameTimer = null; void loadNames() }, NAME_LIST_DELAY_MS)
}

watch(() => props.open, (open) => {
  if (!open) {
    cancelNamesSoon()
    return
  }
  clusterId.value = props.source.clusterId
  namespace.value = props.source.namespace
  name.value = props.source.name
  void loadNamespaces()
  void loadNames()
}, { immediate: true })

watch(clusterId, (now, before) => {
  if (!props.open || now === before) return
  void loadNamespaces()
  void loadNames()
})
watch(namespace, () => { if (props.open) void loadNamesSoon() })

function handleConfirm(): void {
  if (pickerOpen.cluster || pickerOpen.namespace || pickerOpen.name) return
  if (!canConfirm.value) return
  emit('confirm', target.value)
  emit('update:open', false)
}

const dialogs = useActionDialogsStore()
const dialogId = `compare-with-${useId()}`
watch(() => props.open, (open) => (open ? dialogs.pushDialog(dialogId) : dialogs.popDialog(dialogId)), { immediate: true })
onUnmounted(() => {
  cancelNamesSoon()
  dialogs.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: handleConfirm,
  depth: computed(() => dialogs.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-md">
      <DialogHeader class="border-b border-border pb-3">
        <DialogTitle class="font-medium">Compare with…</DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        Compare <span class="font-medium text-foreground">{{ source.name }}</span> with a resource of the same type
        in any cluster.
      </DialogDescription>

      <div class="flex flex-col gap-3 py-2">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm text-muted-foreground">Cluster</span>
          <SearchSelect
            v-model="clusterId"
            v-model:open="pickerOpen.cluster"
            :options="clusters"
            search-placeholder="Search clusters…"
            empty-text="No cluster found."
            data-testid="compare-with-cluster"
          />
        </div>
        <div v-if="namespaced" class="flex flex-col gap-1.5">
          <span class="text-sm text-muted-foreground">Namespace</span>
          <SearchSelect
            v-model="namespace"
            v-model:open="pickerOpen.namespace"
            :options="namespaceOptions.map(value => ({ value }))"
            :loading="namespacesLoading"
            allow-typed
            placeholder="Namespace"
            search-placeholder="Search or type a namespace…"
            empty-text="No namespace found: type one."
            data-testid="compare-with-namespace"
          />
        </div>
        <div class="flex flex-col gap-1.5">
          <span class="text-sm text-muted-foreground">Name</span>
          <SearchSelect
            v-model="name"
            v-model:open="pickerOpen.name"
            :options="nameOptions.map(value => ({ value }))"
            :loading="namesLoading"
            allow-typed
            placeholder="Name"
            search-placeholder="Search or type a name…"
            empty-text="Nothing found: type the name."
            data-testid="compare-with-name"
          />
        </div>
        <p v-if="sameAsSource" class="text-xs text-muted-foreground">Pick another cluster, namespace or name.</p>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="emit('update:open', false)">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!canConfirm" data-testid="compare-with-confirm" @click="handleConfirm">
          Compare
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
