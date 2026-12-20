<script setup lang="ts">
/**
 * WorkloadCreatePage — the create page of one workload kind: a tab per
 * container and init container, the kind's tab and the Pod tab, in the frame
 * every create page shares (CreatePageShell: name, namespace, labels,
 * annotations, preview, leaving, keys, the create). State: useWorkloadForm,
 * created here so the frame's fields and the tabs edit one object.
 *
 * After failed checks or a refusal, the first tab holding an error opens.
 * The cluster's nodes (scheduling suggestions, "can run on N nodes") are read
 * once the Pod tab is first opened, and again after an identity change.
 */
import { computed, nextTick, ref, watch } from 'vue'
import { Plus } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import CreatePageShell from '../createPage/CreatePageShell.vue'
import ContainerEditor from './ContainerEditor.vue'
import KindSection from './KindSection.vue'
import PodSection from './PodSection.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useWorkloadForm } from '../../composables/useWorkloadForm'
import { PICKERS, usePickerList } from '../../composables/usePickerList'
import { useObjectKeys } from '../../composables/useObjectKeys'
import { useAffinityNodes } from '../../affinity/useAffinityNodes'
import { addElement, removeElement } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import {
  containersPath, moveContainer, nameHint, newContainer, volumesPath, type WorkloadKind,
} from '../../createForm/workloadKinds'
import { containerTab, type TabId } from '../../createForm/workloadOwnership'
import { pageModel } from '../../composables/useCreatePage'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  kind: WorkloadKind
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()

const form = useWorkloadForm({
  clusterId: props.clusterId,
  target: props.target,
  kind: props.kind,
  namespace: props.target.namespaced ? props.startNamespace || context.namespace || '' : '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const doc = form.doc

// ─── pickers ─────────────────────────────────────────────────────────────────
const pickers = {
  configMaps: usePickerList(props.clusterId, form.namespace, PICKERS.configMaps),
  secrets: usePickerList(props.clusterId, form.namespace, PICKERS.secrets),
  pvcs: usePickerList(props.clusterId, form.namespace, PICKERS.pvcs),
  serviceAccounts: usePickerList(props.clusterId, form.namespace, PICKERS.serviceAccounts),
  services: usePickerList(props.clusterId, form.namespace, PICKERS.services),
  storageClasses: usePickerList(props.clusterId, form.namespace, PICKERS.storageClasses),
  priorityClasses: usePickerList(props.clusterId, form.namespace, PICKERS.priorityClasses),
  pullSecrets: usePickerList(props.clusterId, form.namespace, PICKERS.pullSecrets),
}
const keys = useObjectKeys(props.clusterId, form.namespace)

// ─── containers and tabs ─────────────────────────────────────────────────────
interface ContainerEntry {
  tab: TabId
  init: boolean
  index: number
  label: string
}

const containers = computed<ContainerEntry[]>(() => {
  const entries: ContainerEntry[] = []
  for (const init of [false, true]) {
    const list = getAt(doc.object, containersPath(props.kind, init))
    if (!Array.isArray(list)) continue
    list.forEach((container, index) => {
      const name = typeof container?.name === 'string' && container.name ? container.name : `container ${index + 1}`
      entries.push({ tab: containerTab(container), init, index, label: init ? `${name} (init)` : name })
    })
  }
  return entries
})
const regularCount = computed(() => containers.value.filter(c => !c.init).length)

const activeTab = ref<string>(containers.value[0]?.tab ?? 'kind')
/** A Pod has no kind tab: its spec is the pod spec. */
const hasKindTab = props.kind.name !== 'Pod'
const tabOrder = computed<string[]>(() => [...containers.value.map(c => c.tab), ...(hasKindTab ? ['kind'] : []), 'pod'])
watch(tabOrder, order => {
  if (!order.includes(activeTab.value)) activeTab.value = order[0]
})

const podTabOpened = ref(false)
watch(activeTab, tab => {
  if (tab === 'pod') podTabOpened.value = true
})
const { nodes, state: nodesState } = useAffinityNodes(() => props.clusterId, () => podTabOpened.value)

function addContainer(init: boolean): void {
  const container = newContainer(doc, props.kind)
  addElement(doc, containersPath(props.kind, init), container)
  activeTab.value = containerTab(container)
}

function removeContainer(entry: ContainerEntry): void {
  removeElement(doc, containersPath(props.kind, entry.init), entry.index)
}

function moveEntry(entry: ContainerEntry): void {
  moveContainer(doc, props.kind, entry.init, entry.index)
}

const volumeNames = computed(() => {
  const names: string[] = []
  const volumes = getAt(doc.object, volumesPath(props.kind))
  if (Array.isArray(volumes)) for (const v of volumes) if (typeof v?.name === 'string' && v.name) names.push(v.name)
  const templates = getAt(doc.object, ['spec', 'volumeClaimTemplates'])
  if (props.kind.name === 'StatefulSet' && Array.isArray(templates)) {
    for (const t of templates) if (typeof t?.metadata?.name === 'string' && t.metadata.name) names.push(t.metadata.name)
  }
  return names
})

// ─── the frame's view of the form ────────────────────────────────────────────
const model = pageModel(form, {
  dirty: form.dirty,
  showFirstError: () => {
    const first = tabOrder.value.find(tab => form.tabsWithErrors.value.has(tab as TabId))
    if (first) activeTab.value = first
  },
  onIdentityChange: () => {
    // The nodes are read again with the new identity (closing drops the old ones).
    if (!podTabOpened.value) return
    podTabOpened.value = false
    void nextTick(() => { podTabOpened.value = true })
  },
})
</script>

<template>
  <CreatePageShell
    :cluster-id="clusterId"
    :target="target"
    :model="model"
    :name-hint="nameHint(kind)"
  >
    <Tabs v-model="activeTab" class="flex flex-col gap-4">
      <div class="flex flex-wrap items-center gap-2">
        <TabsList>
          <TabsTrigger v-for="entry in containers" :key="entry.tab" :value="entry.tab" class="gap-1.5">
            {{ entry.label }}
            <span v-if="form.tabsWithErrors.value.has(entry.tab)" class="size-1.5 rounded-full bg-destructive" aria-label="has errors" />
          </TabsTrigger>
          <TabsTrigger v-if="hasKindTab" value="kind" class="gap-1.5">
            {{ kind.name }}
            <span v-if="form.tabsWithErrors.value.has('kind')" class="size-1.5 rounded-full bg-destructive" aria-label="has errors" />
          </TabsTrigger>
          <TabsTrigger value="pod" class="gap-1.5">
            Pod
            <span v-if="form.tabsWithErrors.value.has('pod')" class="size-1.5 rounded-full bg-destructive" aria-label="has errors" />
          </TabsTrigger>
        </TabsList>
        <Button variant="ghost" size="sm" @click="addContainer(false)">
          <Plus class="size-3.5" />
          Container
        </Button>
        <Button variant="ghost" size="sm" @click="addContainer(true)">
          <Plus class="size-3.5" />
          Init container
        </Button>
      </div>

      <TabsContent v-for="entry in containers" :key="entry.tab" :value="entry.tab">
        <ContainerEditor
          :path="[...containersPath(kind, entry.init), entry.index]"
          :init="entry.init"
          :first="(getAt(doc.object, [...containersPath(kind, entry.init), entry.index]) as object) === form.nameFollower"
          :last="!entry.init && regularCount === 1"
          :sidecar-supported="form.sidecarSupported.value"
          :sleep-supported="form.sleepSupported.value"
          :schema="form.schema.value"
          :schema-loading="form.schemaLoading.value"
          :volume-names="volumeNames"
          :config-maps="pickers.configMaps"
          :secrets="pickers.secrets"
          :keys="keys"
          @remove="removeContainer(entry)"
          @move="moveEntry(entry)"
        />
      </TabsContent>
      <TabsContent v-if="hasKindTab" value="kind">
        <KindSection :kind="kind" :form="form" :services="pickers.services" :storage-classes="pickers.storageClasses" />
      </TabsContent>
      <TabsContent value="pod">
        <PodSection
          :kind="kind" :form="form"
          :service-accounts="pickers.serviceAccounts" :secrets="pickers.secrets" :pull-secrets="pickers.pullSecrets"
          :config-maps="pickers.configMaps" :pvcs="pickers.pvcs" :priority-classes="pickers.priorityClasses"
          :keys="keys" :nodes="nodes" :nodes-state="nodesState"
        />
      </TabsContent>
    </Tabs>
  </CreatePageShell>
</template>
