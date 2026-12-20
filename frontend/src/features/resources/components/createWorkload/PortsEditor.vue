<script setup lang="ts">
/**
 * PortsEditor — a container's ports: name, number, protocol per row, rows
 * added and removed; the rest of a port (hostPort, hostIP) in its Other
 * fields. Rows are keyed by their ids, so removing one keeps what was typed
 * in the others.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import OtherFields from './OtherFields.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'
import { PORT_OWNED } from '../../createForm/workloadOwnership'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'

const props = defineProps<{
  /** The container's ports list. */
  path: Path
  schema: WorkloadSchema | null
}>()

const { doc } = inject(FORM_DOC)!

const ports = computed(() => {
  const list = getAt(doc.object, props.path)
  return Array.isArray(list) ? (list as object[]) : []
})

const PROTOCOLS = [
  { value: '', label: 'TCP (default)' },
  { value: 'TCP', label: 'TCP' },
  { value: 'UDP', label: 'UDP' },
  { value: 'SCTP', label: 'SCTP' },
]
</script>

<template>
  <div class="flex flex-col gap-2">
    <div class="text-sm font-medium">Ports</div>
    <PathErrors :paths="[path]" />
    <div
      v-for="(port, index) in ports"
      :key="itemId(port)"
      class="flex flex-col gap-2 rounded-md bg-muted/40 p-3"
      data-testid="container-port"
    >
      <div class="grid grid-cols-[1fr_1fr_1fr_auto] items-start gap-2">
        <DocField :path="[...path, index, 'containerPort']" label="Port" type="integer" :rules="{ min: 1, max: 65535 }" required placeholder="8080" />
        <DocField :path="[...path, index, 'name']" label="Name" placeholder="http" mono hint="For a Service to refer to it" />
        <DocField :path="[...path, index, 'protocol']" label="Protocol" kind="choice" :options="PROTOCOLS" />
        <Button
          variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove port ${index + 1}`"
          @click="removeElement(doc, path, index)"
        >
          <X class="size-4" />
        </Button>
      </div>
      <!-- Also shows an error on the port itself (its anchor). -->
      <OtherFields :path="[...path, index]" :owned="PORT_OWNED" :schema="schema" />
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, path, {})">
      <Plus class="size-3.5" />
      Add port
    </Button>
  </div>
</template>
