<script setup lang="ts">
/**
 * HandlerEditor — how a probe checks a container, or what a lifecycle hook
 * runs: an HTTP GET (path, port by number or name, HTTP or HTTPS, headers), a
 * TCP port, a command, or a pause (sleep, where the cluster runs it). The
 * choice is read from the object; switching drops the old handler
 * (variants.ts). A handler with no hand-made editor (a probe's gRPC) is set in
 * the probe's Other fields.
 */
import { computed, inject } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import KeyValueEditor from '../createForm/KeyValueEditor.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, readPairs, writePairs, type Row } from '../../createForm/formDoc'
import { handlerOf, setHandler, type Handler } from '../../createForm/variants'
import type { Path } from '../../createForm/objectPath'

const props = withDefaults(defineProps<{
  /** The probe or hook. */
  path: Path
  handlers: readonly Handler[]
  /** Labels of the handlers offered, in order. */
  options: readonly { value: Handler; label: string }[]
  label?: string
}>(), { label: 'Check by' })

const { doc } = inject(FORM_DOC)!
const handler = computed(() => handlerOf(doc, props.path, props.handlers))
const choices = computed(() => [
  ...(handler.value === null ? [{ value: 'none' as const, label: 'Choose…' }] : []),
  ...props.options,
  // A handler set elsewhere (gRPC through Other fields) shows as itself.
  ...(handler.value && !props.options.some(o => o.value === handler.value) ? [{ value: handler.value, label: handler.value }] : []),
])

const SCHEMES = [
  { value: '', label: 'HTTP' },
  { value: 'HTTPS', label: 'HTTPS' },
]

function choose(value: string): void {
  if (value !== 'none') setHandler(doc, props.path, props.handlers, value as Handler)
}

const headersPath = computed(() => [...props.path, 'httpGet', 'httpHeaders'])
function setHeaders(rows: { key: string; value: string; id?: number }[]): void {
  writePairs(doc, headersPath.value, rows.map((row, index): Row => ({ id: row.id ?? -(index + 1), key: row.key, value: row.value })))
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="flex flex-col gap-1.5">
      <span class="text-sm font-medium">{{ label }}</span>
      <ChoiceMenu wide :name="label" :options="choices" :model-value="handler ?? 'none'" @update:model-value="choose" />
    </div>

    <div v-if="handler === 'httpGet'" class="grid grid-cols-3 gap-3">
      <DocField :path="[...path, 'httpGet', 'path']" label="Path" mono placeholder="/healthz" />
      <DocField :path="[...path, 'httpGet', 'port']" label="Port" type="intOrString" :rules="{ min: 1, max: 65535 }" required mono placeholder="8080 or http" />
      <DocField :path="[...path, 'httpGet', 'scheme']" label="Scheme" kind="choice" :options="SCHEMES" />
      <div class="col-span-3 flex flex-col gap-1.5">
        <span class="text-sm font-medium">Headers</span>
        <KeyValueEditor
          :model-value="readPairs(doc, headersPath)"
          key-placeholder="Header"
          :invalid="Boolean(fieldError(doc, headersPath))"
          @update:model-value="setHeaders"
        />
        <p v-if="fieldError(doc, headersPath)" class="text-xs text-destructive">{{ fieldError(doc, headersPath) }}</p>
      </div>
    </div>
    <DocField
      v-else-if="handler === 'tcpSocket' && options.some(o => o.value === 'tcpSocket')"
      :path="[...path, 'tcpSocket', 'port']" label="Port" type="intOrString" :rules="{ min: 1, max: 65535 }" required mono
    />
    <DocField
      v-else-if="handler === 'exec'"
      :path="[...path, 'exec', 'command']" label="Command" kind="list" required placeholder="cat"
      hint="Runs in the container; exit code 0 means success"
    />
    <DocField
      v-else-if="handler === 'sleep'"
      :path="[...path, 'sleep', 'seconds']" label="Seconds" type="integer" :rules="{ min: 0 }" required
    />
    <!-- A handler without an editor here (gRPC) shows its errors in Other fields. -->
    <PathErrors v-if="handler && options.some(o => o.value === handler)" :paths="[[...path, handler]]" />
  </div>
</template>
