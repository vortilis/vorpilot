<script setup lang="ts">
/**
 * ContainerEditor — one container of the pod, on its tab: name, image and how
 * it starts, ports, environment, resources, volume mounts, probes and hooks
 * (for a container that keeps running), security, and its Other fields. An
 * init container can be a sidecar (it keeps running beside the others) where
 * the cluster runs them; turning that off drops the probes and hooks a
 * container that runs to completion may not have.
 */
import { computed, inject } from 'vue'
import { ArrowLeftRight, Trash2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import EnvEditor from './EnvEditor.vue'
import MountsEditor from './MountsEditor.vue'
import OtherFields from './OtherFields.vue'
import LifecycleEditor from './LifecycleEditor.vue'
import PathErrors from './PathErrors.vue'
import PortsEditor from './PortsEditor.vue'
import ProbesEditor from './ProbesEditor.vue'
import ResourcesEditor from './ResourcesEditor.vue'
import SecurityEditor from './SecurityEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { hasDraft, removeField, writeValue } from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import { containerOwned, isSidecar } from '../../createForm/workloadOwnership'
import { RUNNING_ONLY_FIELDS } from '../../createForm/workloadKinds'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'
import type { PickerList } from '../../composables/usePickerList'
import type { ObjectKeys } from '../../composables/useObjectKeys'

const props = defineProps<{
  path: Path
  init: boolean
  /** The container the object started with: it takes the object's name until renamed. */
  first: boolean
  /** The only regular container cannot be removed or made an init container. */
  last: boolean
  sidecarSupported: boolean
  sleepSupported: boolean
  schema: WorkloadSchema | null
  schemaLoading: boolean
  volumeNames: readonly string[]
  configMaps: PickerList
  secrets: PickerList
  keys: ObjectKeys
}>()

const emit = defineEmits<{ remove: []; move: [] }>()

const { doc } = inject(FORM_DOC)!

const container = computed(() => getAt(doc.object, props.path))
const sidecar = computed(() => props.init && isSidecar(container.value, props.sidecarSupported))
/** It keeps running (a regular container or a sidecar): probes and hooks apply. */
const runs = computed(() => !props.init || sidecar.value)
const owned = computed(() => containerOwned({ init: props.init, sidecar: sidecar.value }))

const PULL_POLICIES = [
  { value: '', label: 'Default (by the image tag)' },
  { value: 'Always', label: 'Always' },
  { value: 'IfNotPresent', label: 'If not present' },
  { value: 'Never', label: 'Never' },
]

const RUN_MODES = [
  { value: '', label: 'Runs to completion before the others start' },
  { value: 'Always', label: 'Sidecar: starts first and keeps running' },
]

function setRunMode(mode: string): void {
  if (mode === 'Always') {
    writeValue(doc, [...props.path, 'restartPolicy'], 'Always')
    return
  }
  writeValue(doc, [...props.path, 'restartPolicy'], undefined)
  for (const field of RUNNING_ONLY_FIELDS) removeField(doc, [...props.path, field])
}
</script>

<template>
  <div class="flex flex-col gap-5">
    <div class="flex items-center justify-between gap-2">
      <span class="text-xs text-muted-foreground">{{ init ? 'Init container' : 'Container' }}</span>
      <div class="flex gap-1">
        <Button v-if="!(last && !init)" variant="ghost" size="sm" @click="emit('move')">
          <ArrowLeftRight class="size-3.5" />
          {{ init ? 'Make it a regular container' : 'Make it an init container' }}
        </Button>
        <Button v-if="!(last && !init)" variant="ghost" size="sm" class="text-destructive" @click="emit('remove')">
          <Trash2 class="size-3.5" />
          Remove
        </Button>
      </div>
    </div>

    <!-- The first container also shows an error on the list itself; restartPolicy has no field on a regular one. -->
    <PathErrors :paths="[...(path[path.length - 1] === 0 ? [path.slice(0, -1)] : []), path, [...path, 'restartPolicy']]" />

    <div class="grid grid-cols-2 gap-4">
      <DocField
        :path="[...path, 'name']" label="Name" required mono
        :hint="first && !init && !hasDraft(doc, [...path, 'name']) ? 'Follows the object name until you change it' : undefined"
      />
      <DocField :path="[...path, 'image']" label="Image" required mono placeholder="nginx:1.27" />
      <DocField :path="[...path, 'imagePullPolicy']" label="Image pull policy" kind="choice" :options="PULL_POLICIES" />
      <div v-if="init && sidecarSupported" class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Runs</span>
        <ChoiceMenu name="Runs" wide :options="RUN_MODES" :model-value="sidecar ? 'Always' : ''" @update:model-value="setRunMode" />
      </div>
    </div>

    <div class="grid grid-cols-2 gap-4">
      <DocField :path="[...path, 'command']" label="Command" kind="list" hint="Replaces the image's entrypoint" placeholder="/bin/sh" />
      <DocField :path="[...path, 'args']" label="Arguments" kind="list" placeholder="-c" />
      <DocField :path="[...path, 'workingDir']" label="Working directory" mono placeholder="/app" />
    </div>

    <PortsEditor :path="[...path, 'ports']" :schema="schema" />
    <EnvEditor :path="path" :config-maps="configMaps" :secrets="secrets" :keys="keys" />

    <div class="flex flex-col gap-2">
      <div class="text-sm font-medium">Resources</div>
      <PathErrors :paths="[[...path, 'resources']]" />
      <ResourcesEditor :path="path" />
    </div>

    <MountsEditor :path="path" :volume-names="volumeNames" />

    <template v-if="runs">
      <ProbesEditor :path="path" :schema="schema" />
      <LifecycleEditor :path="path" :schema="schema" :sleep-supported="sleepSupported" />
    </template>

    <div class="flex flex-col gap-2">
      <div class="text-sm font-medium">Security</div>
      <SecurityEditor :path="[...path, 'securityContext']" scope="container" />
    </div>

    <OtherFields :path="path" :owned="owned" :schema="schema" :loading="schemaLoading" />
  </div>
</template>
