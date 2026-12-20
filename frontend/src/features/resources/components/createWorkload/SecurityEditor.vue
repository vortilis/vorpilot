<script setup lang="ts">
/**
 * SecurityEditor — the usual parts of a securityContext, for a container or
 * the whole pod: who it runs as, the file system group (pod), the flags
 * (container) and the seccomp profile. Every flag has three states — not set,
 * yes, no — because "not set" is not "no": allowPrivilegeEscalation left unset
 * is true. Capabilities come with the usual hardening one click away (drop
 * ALL, add NET_BIND_SERVICE). The rest (privileged, SELinux, sysctls…) is in
 * Other fields.
 */
import { computed, inject } from 'vue'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { readItems, writeItems } from '../../createForm/formDoc'
import { seccompTypeOf, setSeccompType, type SeccompType } from '../../createForm/variants'
import type { Path } from '../../createForm/objectPath'

const props = defineProps<{
  /** The securityContext. */
  path: Path
  scope: 'container' | 'pod'
}>()

const { doc } = inject(FORM_DOC)!
const seccompPath = computed(() => [...props.path, 'seccompProfile'])

const TRI_STATE = [
  { value: '', label: 'Not set' },
  { value: 'true', label: 'Yes' },
  { value: 'false', label: 'No' },
]

/** The usual hardening: drop everything, add back only binding to a low port. */
const SUGGESTIONS = [
  { label: 'Drop ALL', list: 'drop', value: 'ALL' },
  { label: 'Add NET_BIND_SERVICE', list: 'add', value: 'NET_BIND_SERVICE' },
] as const

function has(list: 'add' | 'drop', value: string): boolean {
  return readItems(doc, [...props.path, 'capabilities', list], 'string').includes(value)
}

function append(list: 'add' | 'drop', value: string): void {
  const at = [...props.path, 'capabilities', list]
  writeItems(doc, at, [...readItems(doc, at, 'string').filter(item => item.trim() !== ''), value], 'string')
}

const SECCOMP: { value: SeccompType; label: string }[] = [
  { value: '', label: 'Not set' },
  { value: 'RuntimeDefault', label: "The runtime's default" },
  { value: 'Localhost', label: 'A profile on the node' },
  { value: 'Unconfined', label: 'Unconfined' },
]
</script>

<template>
  <!-- An error on the securityContext itself shows on its row in Other fields, or on the container. -->
  <div class="flex flex-col gap-3">
    <div class="grid grid-cols-3 gap-3">
      <DocField :path="[...path, 'runAsUser']" label="User ID" type="integer" :rules="{ min: 0 }" placeholder="1000" />
      <DocField :path="[...path, 'runAsGroup']" label="Group ID" type="integer" :rules="{ min: 0 }" placeholder="1000" />
      <DocField
        v-if="scope === 'pod'"
        :path="[...path, 'fsGroup']" label="Volume group ID" type="integer" :rules="{ min: 0 }" placeholder="2000"
        hint="Owns the files of mounted volumes"
      />
      <DocField :path="[...path, 'runAsNonRoot']" label="Must not run as root" kind="choice" type="boolean" :options="TRI_STATE" />
      <template v-if="scope === 'container'">
        <DocField :path="[...path, 'readOnlyRootFilesystem']" label="Read-only root file system" kind="choice" type="boolean" :options="TRI_STATE" />
        <DocField
          :path="[...path, 'allowPrivilegeEscalation']" label="Privilege escalation" kind="choice" type="boolean" :options="TRI_STATE"
          hint="Not set means allowed"
        />
      </template>
    </div>

    <template v-if="scope === 'container'">
      <div class="grid grid-cols-2 gap-3">
        <DocField :path="[...path, 'capabilities', 'add']" label="Add capabilities" kind="list" placeholder="NET_BIND_SERVICE" mono />
        <DocField :path="[...path, 'capabilities', 'drop']" label="Drop capabilities" kind="list" placeholder="ALL" mono hint="ALL drops every one" />
      </div>
      <div class="flex flex-wrap gap-2">
        <Button
          v-for="suggestion in SUGGESTIONS" :key="suggestion.label" variant="ghost" size="sm"
          :disabled="has(suggestion.list, suggestion.value)" @click="append(suggestion.list, suggestion.value)"
        >
          {{ suggestion.label }}
        </Button>
      </div>
      <PathErrors :paths="[[...path, 'capabilities']]" />
    </template>

    <div class="grid grid-cols-2 gap-3">
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Seccomp profile</span>
        <ChoiceMenu
          wide name="Seccomp profile" :options="SECCOMP" :model-value="seccompTypeOf(doc, seccompPath)"
          @update:model-value="setSeccompType(doc, seccompPath, $event)"
        />
        <PathErrors :paths="[seccompPath, [...seccompPath, 'type']]" />
      </div>
      <DocField
        v-if="seccompTypeOf(doc, seccompPath) === 'Localhost'"
        :path="[...seccompPath, 'localhostProfile']" label="Profile path" required mono placeholder="profiles/audit.json"
        hint="Relative to the kubelet's seccomp directory"
      />
    </div>
  </div>
</template>
