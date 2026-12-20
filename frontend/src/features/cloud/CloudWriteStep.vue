<!--
  CloudWriteStep — where and under which names the chosen clusters go: the
  wizard's own file or ~/.kube/config, the name template that makes the
  default names (kept per cloud), and each cluster's name (its default shown
  until the person types one). Go previews the write after each change
  (debounced; an answer to an older choice is dropped): the names it will
  use, what stops it (a name taken or invalid, a template it refuses — shown
  under the template), what it replaces (a cluster written into this file
  before, for the same identity), the file's hashes the write is checked
  against, and whether the app must restart to show the clusters. An entry
  that would hold a secret needs the person's consent. Write starts the write
  job; its progress and outcome are the next step's.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import type { backend } from '../../../wailsjs/go/models'
import { useCloudWizardStore, type WizardTarget } from './cloudWizardStore'
import { PREVIEW_DEBOUNCE_MS, parseCloudError, providerTerms } from './cloudModel'
import { CLOUD_TARGETS as TARGETS } from './cloudTargets'

const store = useCloudWizardStore()
const terms = computed(() => providerTerms(store.provider))
const PROBLEMS: Record<string, string> = {
  'name-invalid': 'not a valid name: it must be at most 253 characters, without spaces at its ends or control characters',
  'name-taken': 'used in the kubeconfig files already',
}

/** What writing the planned entry does besides adding it, for its row; '' for nothing. */
function note(entry: backend.CloudPlannedEntry | undefined): string {
  if (!entry) return ''
  if (entry.replaces) return `replaces its entry ${entry.replaces} in this file`
  if (entry.added === 'marker') return `added before for this ${terms.value.identity} in another file: one more entry is written`
  if (entry.added === 'server') return 'an entry has its address already'
  return ''
}
const preview = shallowRef<backend.CloudWritePreview | null>(null)
const previewError = ref('')
/** Why Go refused the name template ('' when it took it). */
const templateError = ref('')
const previewing = ref(false)
const writing = ref(false)
const isDefaultTemplate = computed(() => store.nameTemplate === terms.value.nameTemplate)

const byKey = computed(() => new Map(store.clusters.map(c => [c.key, c])))
const planned = computed(() => new Map((preview.value?.entries ?? []).map(e => [e.key, e])))
const blocked = computed(() => !preview.value || (preview.value.entries ?? []).some(e => e.problem))
const needsConsent = computed(() => store.selected.filter(key => byKey.value.get(key)?.staticCredentials && !store.consent.includes(key)))

let request = 0
let timer: ReturnType<typeof setTimeout> | undefined

async function askPreview(): Promise<void> {
  const id = ++request
  previewing.value = true
  try {
    const answer = await store.previewWrite()
    if (id !== request) return
    preview.value = answer
    previewError.value = ''
    templateError.value = ''
    store.keepNameTemplate() // Go took it
  } catch (error) {
    if (id !== request) return
    preview.value = null
    const { code, message } = parseCloudError(error)
    templateError.value = code === 'template-invalid' ? message : ''
    previewError.value = code === 'template-invalid' ? ''
      : code === 'no-job' ? 'The clusters listed are no longer held (they expire after half an hour): list them again.'
        : message
  } finally {
    if (id === request) previewing.value = false
  }
}

function schedulePreview(): void {
  clearTimeout(timer)
  request++ // an answer on its way is now stale
  if (store.discoveryRunning || store.selected.length === 0) {
    previewing.value = false
    return
  }
  previewing.value = true
  timer = setTimeout(() => void askPreview(), PREVIEW_DEBOUNCE_MS)
}

watch(
  () => [store.selected, store.names, store.nameTemplate, store.target, store.consent, store.discoveryRunning],
  schedulePreview,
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
  <div class="space-y-5 px-6 py-6" data-testid="cloud-write-step">
    <section class="space-y-2">
      <h2 class="text-sm font-medium">File</h2>
      <RadioGroup
        :model-value="store.target"
        class="space-y-1"
        data-testid="cloud-write-target"
        @update:model-value="(v) => { store.target = v as WizardTarget }"
      >
        <div v-for="option in TARGETS" :key="option.value" class="flex items-start gap-2">
          <RadioGroupItem :id="`cloud-target-${option.value}`" :value="option.value" class="mt-0.5" />
          <Label :for="`cloud-target-${option.value}`" class="cursor-pointer space-y-0.5 font-normal">
            <span class="block font-mono text-xs">{{ option.path }}</span>
            <span class="block text-xs text-muted-foreground">{{ option.detail }}</span>
          </Label>
        </div>
      </RadioGroup>
    </section>

    <p v-if="store.discoveryRunning" class="text-sm text-muted-foreground">Waiting for the listing to stop...</p>

    <section class="space-y-2">
      <h2 class="text-sm font-medium">Names</h2>
      <p class="text-xs text-muted-foreground">
        Each cluster gets a context, a cluster and a user of this name. The template makes the names shown; type a name
        in a row to use your own.
      </p>
      <div class="flex items-center gap-2">
        <Label for="cloud-name-template" class="shrink-0 text-xs font-normal">Template</Label>
        <Input
          id="cloud-name-template"
          class="h-8 max-w-md font-mono text-xs"
          :model-value="store.nameTemplate"
          spellcheck="false"
          data-testid="cloud-name-template"
          @update:model-value="(v) => store.setNameTemplate(String(v))"
        />
        <Button
          variant="ghost"
          size="sm"
          :disabled="isDefaultTemplate"
          data-testid="cloud-name-template-reset"
          @click="store.setNameTemplate(terms.nameTemplate)"
        >
          Reset
        </Button>
      </div>
      <p v-if="templateError" class="text-xs text-status-error" data-testid="cloud-name-template-error">{{ templateError }}</p>
      <p v-else class="text-xs text-muted-foreground">
        Parts: <span class="font-mono">{{ terms.templateParts.join(' ') }}</span>; {name} is required. Text around them may
        hold letters, digits, "-", "_" and ".". An entry written into its file before keeps its name.
      </p>
      <ul class="divide-y rounded-lg border">
        <li
          v-for="key in store.selected"
          :key="key"
          class="flex flex-wrap items-center gap-3 px-4 py-2 text-sm"
          :data-testid="`cloud-write-row-${byKey.get(key)?.name}`"
        >
          <span class="w-56 min-w-0 truncate">
            <span class="font-medium">{{ byKey.get(key)?.name }}</span>
            <span class="block truncate font-mono text-xs text-muted-foreground">{{ byKey.get(key)?.scope }} · {{ byKey.get(key)?.region }}</span>
          </span>
          <Input
            class="h-8 max-w-sm flex-1 font-mono text-xs"
            :model-value="store.names[key] ?? ''"
            :placeholder="planned.get(key)?.name ?? ''"
            :aria-label="`Name of ${byKey.get(key)?.name}`"
            data-testid="cloud-write-name"
            @update:model-value="(v) => store.setName(key, String(v))"
          />
          <span v-if="planned.get(key)?.problem" class="text-xs text-status-error" data-testid="cloud-write-problem">
            {{ PROBLEMS[planned.get(key)!.problem] ?? planned.get(key)!.problem }}
          </span>
          <span v-else-if="note(planned.get(key))" class="text-xs text-muted-foreground" data-testid="cloud-write-note">
            {{ note(planned.get(key)) }}
          </span>
          <label v-if="byKey.get(key)?.staticCredentials" class="flex items-center gap-1.5 text-xs">
            <Checkbox
              :model-value="store.consent.includes(key)"
              @update:model-value="(v: boolean | 'indeterminate') => store.setConsent(key, v === true)"
            />
            Write its secret into the file
          </label>
        </li>
      </ul>
    </section>

    <p v-if="previewError" class="text-sm text-status-error" data-testid="cloud-write-preview-error">{{ previewError }}</p>

    <p
      v-if="preview?.needsRestart"
      class="flex items-start gap-1.5 rounded-md border border-status-warning/40 bg-status-warning/10 p-3 text-sm"
      data-testid="cloud-write-restart"
    >
      <AlertTriangle class="mt-0.5 size-4 shrink-0 text-status-warning" />
      <span>
        VorPilot has to restart to show clusters of {{ preview.exists ? 'this file' : 'a new file' }}: open terminals, log tabs
        and port-forwards close. You choose when, after the write.
      </span>
    </p>
    <p v-if="needsConsent.length" class="text-sm text-muted-foreground">
      {{ needsConsent.length }} of the clusters would need their secret in the file; without your consent they are left out.
    </p>

    <div class="flex items-center justify-end gap-3">
      <span v-if="previewing" class="text-sm text-muted-foreground">Checking...</span>
      <Button
        :disabled="blocked || previewing || writing || store.discoveryRunning"
        data-testid="cloud-write"
        @click="write"
      >
        Write {{ store.selected.length }} {{ store.selected.length === 1 ? 'cluster' : 'clusters' }}
      </Button>
    </div>
  </div>
</template>
