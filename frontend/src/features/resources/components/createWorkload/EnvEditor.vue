<script setup lang="ts">
/**
 * EnvEditor — a container's environment: variables, each with its source
 * (a value, a key of a ConfigMap or a Secret, a field of the pod, a resource of
 * the container), and whole ConfigMaps or Secrets with an optional prefix
 * (envFrom). The source is read from the object (variants.ts); switching it
 * drops the old one. ConfigMaps and Secrets are picked from the namespace's
 * lists or typed; a key from the picked object's keys (KeyPicker) or typed.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SearchSelect from '@/components/SearchSelect.vue'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from './ObjectPicker.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, readText, removeElement, writeValue } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'
import {
  envFromSourceOf, envSourceOf, setEnvFromSource, setEnvSource, type EnvFromSource, type EnvSource,
} from '../../createForm/variants'
import type { PickerList } from '../../composables/usePickerList'
import type { ObjectKeys } from '../../composables/useObjectKeys'
import KeyPicker from './KeyPicker.vue'

const props = defineProps<{
  /** The container. */
  path: Path
  configMaps: PickerList
  secrets: PickerList
  keys: ObjectKeys
}>()

const { doc } = inject(FORM_DOC)!
const envPath = computed(() => [...props.path, 'env'])
const envFromPath = computed(() => [...props.path, 'envFrom'])

const items = (path: Path) => {
  const list = getAt(doc.object, path)
  return Array.isArray(list) ? (list as object[]) : []
}

const SOURCES: { value: EnvSource; label: string }[] = [
  { value: 'value', label: 'Value' },
  { value: 'configMapKeyRef', label: 'ConfigMap key' },
  { value: 'secretKeyRef', label: 'Secret key' },
  { value: 'fieldRef', label: 'Pod field' },
  { value: 'resourceFieldRef', label: 'Container resource' },
]

const POD_FIELDS = [
  'metadata.name', 'metadata.namespace', 'metadata.uid', 'spec.nodeName', 'spec.serviceAccountName',
  'status.podIP', 'status.podIPs', 'status.hostIP', 'status.hostIPs',
].map(value => ({ value }))

const RESOURCES = [
  'limits.cpu', 'limits.memory', 'limits.ephemeral-storage', 'requests.cpu', 'requests.memory', 'requests.ephemeral-storage',
].map(value => ({ value, label: value }))

const OPTIONAL = [
  { value: '', label: 'Required' },
  { value: 'true', label: 'Optional' },
]

const FROM_SOURCES: { value: EnvFromSource; label: string }[] = [
  { value: 'configMapRef', label: 'ConfigMap' },
  { value: 'secretRef', label: 'Secret' },
]

function writeName(path: Path, next: string): void {
  writeValue(doc, path, next.trim() || undefined)
}

const pickerFor = (source: EnvSource | EnvFromSource) =>
  source === 'secretKeyRef' || source === 'secretRef' ? props.secrets : props.configMaps
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="text-sm font-medium">Environment variables</div>
    <PathErrors :paths="[envPath]" />
    <div
      v-for="(variable, index) in items(envPath)"
      :key="itemId(variable)"
      class="flex flex-col gap-2 rounded-md bg-muted/40 p-3"
      data-testid="env-var"
    >
      <div class="flex items-start gap-2">
        <div class="flex-1">
          <DocField :path="[...envPath, index, 'name']" label="Name" required mono placeholder="LOG_LEVEL" />
        </div>
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Source</span>
          <ChoiceMenu
            name="Source"
            :options="SOURCES"
            :model-value="envSourceOf(doc, [...envPath, index])"
            @update:model-value="setEnvSource(doc, [...envPath, index], $event)"
          />
        </div>
        <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove variable ${index + 1}`" @click="removeElement(doc, envPath, index)">
          <X class="size-4" />
        </Button>
      </div>
      <PathErrors
        :paths="[[...envPath, index], [...envPath, index, 'valueFrom'], [...envPath, index, 'valueFrom', envSourceOf(doc, [...envPath, index])]]"
      />

      <template v-if="envSourceOf(doc, [...envPath, index]) === 'value'">
        <DocField :path="[...envPath, index, 'value']" label="Value" mono />
      </template>
      <div
        v-else-if="['configMapKeyRef', 'secretKeyRef'].includes(envSourceOf(doc, [...envPath, index]))"
        class="grid grid-cols-[1fr_1fr_auto] items-start gap-2"
      >
        <ObjectPicker
          :path="[...envPath, index, 'valueFrom', envSourceOf(doc, [...envPath, index]), 'name']"
          :label="envSourceOf(doc, [...envPath, index]) === 'secretKeyRef' ? 'Secret' : 'ConfigMap'"
          :picker="pickerFor(envSourceOf(doc, [...envPath, index]))"
          required
        />
        <KeyPicker
          :path="[...envPath, index, 'valueFrom', envSourceOf(doc, [...envPath, index]), 'key']"
          :source="envSourceOf(doc, [...envPath, index]) === 'secretKeyRef' ? 'secrets' : 'configmaps'"
          :object-name="readText(doc, [...envPath, index, 'valueFrom', envSourceOf(doc, [...envPath, index]), 'name'], 'string')"
          :keys="keys"
          required
        />
        <DocField
          :path="[...envPath, index, 'valueFrom', envSourceOf(doc, [...envPath, index]), 'optional']"
          label="If missing" kind="choice" type="boolean" :options="OPTIONAL"
        />
      </div>
      <div v-else-if="envSourceOf(doc, [...envPath, index]) === 'fieldRef'" class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Field<span class="text-destructive"> *</span></span>
        <SearchSelect
          :model-value="readText(doc, [...envPath, index, 'valueFrom', 'fieldRef', 'fieldPath'], 'string')"
          @update:model-value="writeName([...envPath, index, 'valueFrom', 'fieldRef', 'fieldPath'], $event)"
          :options="POD_FIELDS"
          allow-typed
          placeholder="Choose a field…"
          search-placeholder="Field, or metadata.labels['key']"
        />
        <PathErrors :paths="[[...envPath, index, 'valueFrom', 'fieldRef', 'fieldPath']]" />
        <p class="text-xs text-muted-foreground">A label or annotation by key: metadata.labels['team'].</p>
      </div>
      <div v-else class="grid grid-cols-2 items-start gap-2">
        <DocField
          :path="[...envPath, index, 'valueFrom', 'resourceFieldRef', 'resource']"
          label="Resource" kind="choice" :options="[{ value: '', label: 'Choose…' }, ...RESOURCES]" required
        />
        <DocField
          :path="[...envPath, index, 'valueFrom', 'resourceFieldRef', 'containerName']"
          label="Container" mono hint="Empty: this container"
        />
      </div>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, envPath, {})">
      <Plus class="size-3.5" />
      Add variable
    </Button>

    <div class="mt-2 text-sm font-medium">All keys of a ConfigMap or Secret</div>
    <PathErrors :paths="[envFromPath, ...items(envFromPath).flatMap((_, index) => [[...envFromPath, index], [...envFromPath, index, envFromSourceOf(doc, [...envFromPath, index])]])]" />
    <div
      v-for="(entry, index) in items(envFromPath)"
      :key="itemId(entry)"
      class="grid grid-cols-[auto_1fr_1fr_auto_auto] items-start gap-2 rounded-md bg-muted/40 p-3"
      data-testid="env-from"
    >
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">From</span>
        <ChoiceMenu
          name="From"
          :options="FROM_SOURCES"
          :model-value="envFromSourceOf(doc, [...envFromPath, index])"
          @update:model-value="setEnvFromSource(doc, [...envFromPath, index], $event)"
        />
      </div>
      <ObjectPicker
        :path="[...envFromPath, index, envFromSourceOf(doc, [...envFromPath, index]), 'name']"
        label="Name"
        :picker="pickerFor(envFromSourceOf(doc, [...envFromPath, index]))"
        required
      />
      <DocField :path="[...envFromPath, index, 'prefix']" label="Prefix" mono placeholder="APP_" />
      <DocField
        :path="[...envFromPath, index, envFromSourceOf(doc, [...envFromPath, index]), 'optional']"
        label="If missing" kind="choice" type="boolean" :options="OPTIONAL"
      />
      <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove source ${index + 1}`" @click="removeElement(doc, envFromPath, index)">
        <X class="size-4" />
      </Button>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, envFromPath, { configMapRef: {} })">
      <Plus class="size-3.5" />
      Add ConfigMap or Secret
    </Button>
  </div>
</template>
