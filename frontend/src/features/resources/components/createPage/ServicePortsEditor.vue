<script setup lang="ts">
/**
 * ServicePortsEditor — the ports of a Service: a row per port with its name,
 * port, target port (a number, or the name of a container's port), protocol
 * and application protocol; the node port too on NodePort and LoadBalancer.
 * A row's own error (a port and protocol used twice) shows under it, the
 * list's ("Add a port") above. Rows edit the form's object (FORM_DOC).
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import { itemId } from '../../createForm/itemIds'

const props = defineProps<{
  /** NodePort and LoadBalancer: a node port per port. */
  nodePorts: boolean
  /** A line under the heading (what ports mean for this type). */
  note?: string
}>()

const { doc } = inject(FORM_DOC)!
const LIST = ['spec', 'ports'] as const

const ports = computed(() => {
  const list = getAt(doc.object, LIST)
  return Array.isArray(list) ? list.map((port, index) => ({ key: itemId(port as object), index })) : []
})

const PROTOCOLS = [{ value: '', label: 'TCP' }, { value: 'UDP', label: 'UDP' }, { value: 'SCTP', label: 'SCTP' }]
const PORT_RULES = { min: 1, max: 65535 }
</script>

<template>
  <section class="flex flex-col gap-3">
    <h2 class="text-sm font-medium">Ports</h2>
    <p v-if="props.note" class="text-xs text-muted-foreground">{{ props.note }}</p>
    <PathErrors :paths="[[...LIST]]" />
    <div v-for="port in ports" :key="port.key" class="flex flex-col gap-2 rounded-md border p-3" data-testid="service-port">
      <div class="flex items-start gap-2">
        <div class="grid flex-1 grid-cols-4 gap-2">
          <DocField :path="[...LIST, port.index, 'name']" label="Name" mono placeholder="http" />
          <DocField :path="[...LIST, port.index, 'port']" label="Port" type="integer" :rules="PORT_RULES" required mono placeholder="80" />
          <DocField
            :path="[...LIST, port.index, 'targetPort']" label="Target port" type="intOrString" :rules="PORT_RULES" mono
            placeholder="8080 or http" hint="Defaults to the port"
          />
          <DocField :path="[...LIST, port.index, 'protocol']" label="Protocol" kind="choice" :options="PROTOCOLS" />
        </div>
        <Button
          variant="ghost" size="icon" class="mt-6 size-8 shrink-0" :aria-label="`Remove port ${port.index + 1}`"
          @click="removeElement(doc, [...LIST], port.index)"
        >
          <X class="size-4" />
        </Button>
      </div>
      <div class="grid grid-cols-4 gap-2">
        <DocField
          v-if="props.nodePorts"
          :path="[...LIST, port.index, 'nodePort']" label="Node port" type="integer" :rules="PORT_RULES" mono
          placeholder="Chosen by the cluster"
        />
        <DocField :path="[...LIST, port.index, 'appProtocol']" label="App protocol" mono placeholder="http, kubernetes.io/h2c…" />
      </div>
      <PathErrors :paths="[[...LIST, port.index]]" />
    </div>
    <div>
      <Button variant="outline" size="sm" class="gap-1" @click="addElement(doc, [...LIST], {})">
        <Plus class="size-3.5" />
        Add port
      </Button>
    </div>
  </section>
</template>
