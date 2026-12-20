<!--
  CloudSyncReview — what writing the chosen part of a sync's finding does,
  as Go previews it on the files as they are (asked again after each change,
  debounced; an answer to an older choice is dropped): the names new
  clusters get, the entries updated (address before and after), what is
  deleted and kept and what takes effect instead (and when a deleted
  context is kubectl's current one), what is left because the files changed
  since the sync, and whether the app must restart. Write
  starts the write; its outcome is the page's.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import type { backend } from '../../../wailsjs/go/models'
import { useCloudSyncStore } from './cloudSyncStore'
import { PREVIEW_DEBOUNCE_MS, parseCloudError } from './cloudModel'

const store = useCloudSyncStore()
const preview = shallowRef<backend.CloudSyncPreview | null>(null)
const previewError = ref('')
const previewing = ref(false)
const writing = ref(false)

const blocked = computed(() => !preview.value || preview.value.entries.some(e => e.problem))
/** kubectl's current context, when the write deletes it ('' otherwise). */
const deletesCurrent = computed(() => {
  const current = preview.value?.currentContext ?? ''
  return current && (preview.value?.deleted ?? []).some(d => d.kind === 'context' && d.name === current) ? current : ''
})
const changes = computed(() => !preview.value ? 0
  : preview.value.entries.length + preview.value.replaced.length + preview.value.deleted.length)

let request = 0
let timer: ReturnType<typeof setTimeout> | undefined

async function askPreview(): Promise<void> {
  const id = ++request
  previewing.value = true
  try {
    const answer = await store.preview()
    if (id !== request) return
    preview.value = answer
    previewError.value = ''
  } catch (error) {
    if (id !== request) return
    preview.value = null
    const { code, message } = parseCloudError(error)
    previewError.value = code === 'no-job' ? 'The sync is no longer held (it expires after half an hour): sync again.' : message
  } finally {
    if (id === request) previewing.value = false
  }
}

watch(
  () => [store.chosen, store.target, store.consent, store.found, store.running],
  () => {
    clearTimeout(timer)
    request++
    preview.value = null
    if (!store.found || store.running || store.chosenCount === 0) {
      previewing.value = false
      return
    }
    previewing.value = true
    timer = setTimeout(() => void askPreview(), PREVIEW_DEBOUNCE_MS)
  },
  { deep: true, immediate: true },
)
onUnmounted(() => clearTimeout(timer))

async function write(): Promise<void> {
  if (!preview.value || blocked.value) return
  writing.value = true
  try {
    await store.startWrite(preview.value)
  } finally {
    writing.value = false
  }
}
</script>

<template>
  <section class="space-y-3 rounded-lg border p-4" data-testid="cloud-sync-review">
    <h2 class="text-sm font-medium">What the write does</h2>
    <p v-if="store.chosenCount === 0" class="text-sm text-muted-foreground">Choose what to write above.</p>
    <p v-else-if="previewing && !preview" class="text-sm text-muted-foreground">Checking...</p>
    <p v-if="previewError" class="text-sm text-status-error" data-testid="cloud-sync-preview-error">{{ previewError }}</p>

    <template v-if="preview">
      <ul class="space-y-1 text-sm">
        <li v-for="e in preview.entries" :key="e.key" data-testid="cloud-sync-review-add">
          Adds <span class="font-medium">{{ e.name }}</span>
          <span v-if="e.problem" class="text-status-error"> — {{ e.problem === 'name-taken' ? 'the name is used already' : 'the name is not valid' }}</span>
        </li>
        <li v-for="e in preview.replaced" :key="e.key" data-testid="cloud-sync-review-replace">
          Updates <span class="font-medium">{{ e.name }}</span> to <span class="font-mono text-xs">{{ e.newServer }}</span>
        </li>
        <li v-for="d in preview.deleted" :key="`${d.kind}\n${d.file}\n${d.name}`" data-testid="cloud-sync-review-delete">
          Deletes {{ d.kind }} <span class="font-medium">{{ d.name }}</span>
        </li>
        <li v-for="kept in preview.kept" :key="`${kept.kind}\n${kept.file}\n${kept.name}`" class="text-muted-foreground">
          Keeps {{ kept.kind }} {{ kept.name }}: {{ kept.reason }}
        </li>
        <li v-for="r in preview.revealed" :key="`r\n${r.kind}\n${r.file}\n${r.name}`" class="text-muted-foreground">
          The {{ r.kind }} {{ r.name }} of {{ r.file }} takes effect instead
        </li>
        <li v-for="s in preview.skipped" :key="`s\n${s.key}`" class="text-status-warning" data-testid="cloud-sync-review-skip">
          Leaves {{ s.name || 'an entry' }}: {{ s.reason }}
        </li>
        <li v-if="deletesCurrent" class="text-status-warning" data-testid="cloud-sync-review-current">
          {{ deletesCurrent }} is kubectl's current context; it is left pointing at the deleted context, as kubectl leaves it.
        </li>
      </ul>
      <p
        v-if="preview.needsRestart"
        class="flex items-start gap-1.5 rounded-md border border-status-warning/40 bg-status-warning/10 p-3 text-sm"
        data-testid="cloud-sync-restart"
      >
        <AlertTriangle class="mt-0.5 size-4 shrink-0 text-status-warning" />
        <span>
          VorPilot has to restart to show the new clusters: open terminals, log tabs and port-forwards close. You choose
          when, after the write.
        </span>
      </p>
    </template>

    <div class="flex items-center justify-end gap-3">
      <Button :disabled="blocked || previewing || writing || changes === 0" data-testid="cloud-sync-write" @click="write">
        Write {{ changes }} {{ changes === 1 ? 'change' : 'changes' }}
      </Button>
    </div>
  </section>
</template>
