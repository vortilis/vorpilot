<script setup lang="ts">
/**
 * DataValueInput — one value of a ConfigMap or Secret: typed text, or a file
 * read in the browser ("From file": UTF-8 text stays text, anything else is
 * kept as binary and shown as its name and size). A long text from a file
 * shows as its size until "Show"; a secret's text is masked as it is typed
 * (CSS text-security) until "Show". Secret inputs ask password managers not
 * to offer saving them.
 */
import { computed, ref, useId } from 'vue'
import { FileUp } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { PREVIEW_LIMIT, emptyValue, type DataValue } from '../../createForm/dataRows'
import { readFileValue } from '../../createForm/fileValue'
import { formatSize, utf8Bytes } from '../../createForm/objectSize'

const props = defineProps<{
  modelValue: DataValue
  secret?: boolean
  placeholder?: string
  invalid?: boolean
  /** For screen readers: what the value is ("Value of config.yaml"). */
  label: string
}>()

const emit = defineEmits<{
  'update:modelValue': [value: DataValue]
  /**
   * A file was read: its value and name (for a key not typed yet). One event,
   * not an update plus a name: two edits in a row would build on the same
   * stale list, and the second would drop the first.
   */
  file: [value: DataValue, name: string]
}>()

const shown = ref(false)
const fileError = ref('')
const picker = ref<HTMLInputElement | null>(null)
const inputId = `data-value-${useId()}`

function isLong(value: DataValue): boolean {
  return value.binary === null && value.text.length > PREVIEW_LIMIT
}
/**
 * A long text read from a file (or there when the field mounts) shows as its
 * size until "Show"; text being typed never collapses under the cursor.
 */
const collapsed = ref(isLong(props.modelValue))
/** A secret's text is masked where it is typed until "Show" (-webkit-text-security: Chromium, WebKit, Firefox 114+). */
const masked = computed(() => props.secret && !shown.value)
const lines = computed(() => props.modelValue.text.split('\n').length)

function setText(text: string | number): void {
  fileError.value = ''
  emit('update:modelValue', { text: String(text), binary: null })
}

async function onFile(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  const read = await readFileValue(file)
  if (!read.ok) {
    fileError.value = read.error
    return
  }
  fileError.value = ''
  shown.value = false
  collapsed.value = isLong(read.value)
  emit('file', read.value, file.name)
}

function clearFile(): void {
  emit('update:modelValue', emptyValue())
}
</script>

<template>
  <div class="flex min-w-0 flex-1 flex-col gap-1">
    <div v-if="modelValue.binary" class="flex items-center gap-2 rounded-md border border-dashed px-3 py-2 text-sm" data-testid="data-value-binary">
      <span class="truncate font-mono">{{ modelValue.binary.name }}</span>
      <span class="shrink-0 text-muted-foreground">binary, {{ formatSize(modelValue.binary.bytes) }}</span>
      <Button variant="ghost" size="sm" class="ml-auto" @click="clearFile">Clear</Button>
    </div>
    <div v-else-if="collapsed && !shown" class="flex items-center gap-2 rounded-md border border-dashed px-3 py-2 text-sm" data-testid="data-value-collapsed">
      <span class="text-muted-foreground">
        <template v-if="secret">•••• </template>text, {{ formatSize(utf8Bytes(modelValue.text)) }}, {{ lines }} lines
      </span>
      <Button variant="ghost" size="sm" class="ml-auto" @click="shown = true">Show</Button>
    </div>
    <Textarea
      v-else
      :id="inputId"
      :model-value="modelValue.text"
      :placeholder="placeholder"
      :aria-label="label"
      :aria-invalid="invalid || undefined"
      rows="2"
      spellcheck="false"
      autocomplete="off"
      :data-1p-ignore="secret || undefined"
      :data-lpignore="secret || undefined"
      class="font-mono text-xs"
      :class="masked ? '[-webkit-text-security:disc]' : undefined"
      @update:model-value="setText"
    />
    <div class="flex items-center gap-1">
      <Button variant="ghost" size="sm" class="h-7 gap-1 px-2 text-xs" @click="picker?.click()">
        <FileUp class="size-3.5" />
        From file
      </Button>
      <Button
        v-if="(secret || collapsed) && !modelValue.binary && modelValue.text"
        variant="ghost" size="sm" class="h-7 px-2 text-xs"
        @click="shown = !shown"
      >
        {{ shown ? 'Hide' : 'Show' }}
      </Button>
      <input ref="picker" type="file" class="hidden" :aria-label="`${label}: from file`" @change="onFile">
    </div>
    <p v-if="fileError" class="text-xs text-destructive">{{ fileError }}</p>
  </div>
</template>
