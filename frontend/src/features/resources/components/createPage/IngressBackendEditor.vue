<script setup lang="ts">
/**
 * IngressBackendEditor — where an Ingress path (or the default backend) sends
 * its traffic: a Service and one of its ports, or a resource (apiGroup, kind,
 * name) — one of the two. The port is typed or picked from the Service's own
 * ports (read once per Service), a number or a port name; a port the Service
 * does not have is warned about, since the server takes it and the
 * controller answers 503. Fields edit the form's object (FORM_DOC).
 */
import { computed, inject, ref, useId, watch } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SearchSelect from '@/components/SearchSelect.vue'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError } from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import {
  backendKindOf, backendPortHint, backendPortText, setBackendKind, setBackendPort, type BackendKind,
} from '../../createForm/ingressKinds'
import type { PickerList } from '../../composables/usePickerList'
import type { ServicePortReads } from '../../composables/useIngressForm'

const props = defineProps<{
  path: Path
  services: PickerList
  portReads: ServicePortReads
}>()

const { doc } = inject(FORM_DOC)!
const portId = `backend-port-${useId()}`

const KINDS: readonly { value: BackendKind; label: string }[] = [
  { value: 'service', label: 'Service' },
  { value: 'resource', label: 'Resource (apiGroup, kind, name)' },
]
const kind = computed({
  get: () => backendKindOf(doc, props.path),
  set: (next: BackendKind) => setBackendKind(doc, props.path, next),
})

const serviceName = computed(() => String(getAt(doc.object, [...props.path, 'service', 'name']) ?? ''))
const portsEntry = computed(() => (serviceName.value ? props.portReads.entry('services', serviceName.value) : undefined))
const ports = computed(() => (portsEntry.value?.status === 'ready' ? portsEntry.value.value : null))

const portOpen = ref(false)
watch(portOpen, open => {
  if (open && serviceName.value) void props.portReads.load('services', serviceName.value)
})
// A port already set is checked against the Service picked after it (the warning below).
watch(serviceName, name => {
  if (name && backendPortText(doc.object, props.path)) void props.portReads.load('services', name)
})
const portOptions = computed(() => (ports.value ?? []).flatMap(port => [
  { value: String(port.port), label: port.name ? `${port.port} (${port.name})` : String(port.port) },
  ...(port.name ? [{ value: port.name, label: `${port.name} (${port.port})` }] : []),
]))
const port = computed({
  get: () => backendPortText(doc.object, props.path),
  set: (text: string) => setBackendPort(doc, props.path, text),
})
const portError = computed(() =>
  fieldError(doc, [...props.path, 'service', 'port'])
  ?? fieldError(doc, [...props.path, 'service', 'port', 'number'])
  ?? fieldError(doc, [...props.path, 'service', 'port', 'name']))
const portHint = computed(() => backendPortHint(ports.value, port.value))
</script>

<template>
  <div class="flex flex-col gap-2" data-testid="ingress-backend">
    <div class="grid grid-cols-3 gap-2">
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Backend</span>
        <ChoiceMenu v-model="kind" name="Backend" wide :options="KINDS" />
      </div>
      <template v-if="kind === 'service'">
        <ObjectPicker :path="[...path, 'service', 'name']" label="Service" :picker="services" required />
        <div class="flex flex-col gap-1.5">
          <label :for="portId" class="text-sm font-medium">Port<span class="text-destructive"> *</span></label>
          <SearchSelect
            :id="portId"
            v-model="port"
            v-model:open="portOpen"
            :options="portOptions"
            :loading="portsEntry?.status === 'loading'"
            allow-typed
            placeholder="80 or http"
            empty-text="Type a port number or name."
            :aria-invalid="Boolean(portError) || undefined"
          />
          <p v-if="portError" class="text-xs text-destructive">{{ portError }}</p>
          <p v-else-if="portHint" class="text-xs text-status-warning" data-testid="backend-port-hint">{{ portHint }}</p>
        </div>
      </template>
      <template v-else>
        <DocField :path="[...path, 'resource', 'kind']" label="Kind" required mono placeholder="StorageBucket" />
        <DocField :path="[...path, 'resource', 'name']" label="Name" required mono />
        <DocField :path="[...path, 'resource', 'apiGroup']" label="API group" mono placeholder="k8s.example.com" />
      </template>
    </div>
    <PathErrors :paths="[path, [...path, 'service'], [...path, 'resource']]" />
  </div>
</template>
