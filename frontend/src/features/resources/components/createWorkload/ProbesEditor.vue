<script setup lang="ts">
/**
 * ProbesEditor — a container's liveness, readiness and startup probes: each
 * added on purpose, then how it checks (HandlerEditor) and its timings; what
 * the editor does not draw (gRPC, httpGet.host, terminationGracePeriodSeconds)
 * is in the probe's Other fields. A probe added but not given a check is
 * reported before any call.
 */
import { inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import HandlerEditor from './HandlerEditor.vue'
import OtherFields from './OtherFields.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { removeField, writeValue } from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import { PROBE_HANDLERS, handlerOf } from '../../createForm/variants'
import { PROBES, probeOwned } from '../../createForm/workloadOwnership'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'

defineProps<{
  /** The container. */
  path: Path
  schema: WorkloadSchema | null
}>()

const { doc } = inject(FORM_DOC)!

const LABELS: Record<(typeof PROBES)[number], { title: string; hint: string }> = {
  livenessProbe: { title: 'Liveness', hint: 'Restarts the container when it fails' },
  readinessProbe: { title: 'Readiness', hint: 'Takes the pod out of Services while it fails' },
  startupProbe: { title: 'Startup', hint: 'Holds the other probes until the container has started' },
}

const HANDLERS = [
  { value: 'httpGet' as const, label: 'HTTP GET' },
  { value: 'tcpSocket' as const, label: 'TCP port' },
  { value: 'exec' as const, label: 'Command' },
]
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="text-sm font-medium">Probes</div>
    <template v-for="probe in PROBES" :key="probe">
      <div v-if="getAt(doc.object, [...path, probe]) !== undefined" class="flex flex-col gap-3 rounded-md bg-muted/40 p-3" :data-testid="`probe-${probe}`">
        <div class="flex items-center justify-between">
          <div>
            <div class="text-sm font-medium">{{ LABELS[probe].title }}</div>
            <p class="text-xs text-muted-foreground">{{ LABELS[probe].hint }}</p>
          </div>
          <Button variant="ghost" size="icon" class="size-7" :title="`Remove the ${LABELS[probe].title.toLowerCase()} probe`" @click="removeField(doc, [...path, probe])">
            <X class="size-4" />
          </Button>
        </div>
        <HandlerEditor :path="[...path, probe]" :handlers="PROBE_HANDLERS" :options="HANDLERS" />
        <div class="grid grid-cols-5 gap-2">
          <DocField :path="[...path, probe, 'initialDelaySeconds']" label="Delay (s)" type="integer" :rules="{ min: 0 }" placeholder="0" />
          <DocField :path="[...path, probe, 'periodSeconds']" label="Every (s)" type="integer" :rules="{ min: 1 }" placeholder="10" />
          <DocField :path="[...path, probe, 'timeoutSeconds']" label="Timeout (s)" type="integer" :rules="{ min: 1 }" placeholder="1" />
          <!-- Liveness and startup take only 1: no field there. -->
          <DocField
            v-if="probe === 'readinessProbe'"
            :path="[...path, probe, 'successThreshold']" label="Successes" type="integer" :rules="{ min: 1 }" placeholder="1"
          />
          <DocField :path="[...path, probe, 'failureThreshold']" label="Failures" type="integer" :rules="{ min: 1 }" placeholder="3" />
        </div>
        <!-- Also shows an error on the probe itself ("Choose how to check"). -->
        <OtherFields :path="[...path, probe]" :owned="probeOwned(handlerOf(doc, [...path, probe], PROBE_HANDLERS))" :schema="schema" />
      </div>
    </template>
    <div class="flex flex-wrap gap-2">
      <template v-for="probe in PROBES" :key="probe">
        <Button
          v-if="getAt(doc.object, [...path, probe]) === undefined"
          variant="outline" size="sm"
          @click="writeValue(doc, [...path, probe], {})"
        >
          <Plus class="size-3.5" />
          {{ LABELS[probe].title }} probe
        </Button>
      </template>
    </div>
  </div>
</template>
