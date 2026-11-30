<!--
  HelmSourcesSection — Desktop's chart sources for the Helm releases pages:
  the user's Helm repositories (read-only here; `helm repo add` edits them)
  and the app's own list, which can hold OCI repositories Helm's files cannot.
  An own source keeps its password in the system keychain: the form takes a
  new one, never shows the stored one. Changes apply at once, no restart. An
  own source named like one of the user's Helm repositories is not used, and
  says so; entries of the file that are not valid are named, not hidden. A
  source is tried before it is saved (Test tries it alone); one that cannot be
  read is saved only on "Save anyway".
-->
<script setup lang="ts">
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import { Plus, Pencil, Trash2, KeyRound, TriangleAlert } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import HelmPicker from '@/features/reports/helm/HelmPicker.vue'
import { helmErrorMessage, type HelmSource } from '@/services/adapters/types-helm'
import { checkFailedText, checkPassedText, formGeneration, type HelmSourceCheck } from './helmSourceCheck'
import {
  GetHelmAppSources,
  ListHelmSources,
  RemoveHelmAppSource,
  SaveHelmAppSource,
  TestHelmAppSource,
} from '../../../wailsjs/go/backend/ScoutBackend'

interface AppSource {
  name: string
  kind: string
  url: string
  username: string
  hasPassword: boolean
  shadowed: boolean
}

const KINDS = [
  { value: 'http', label: 'HTTP repository (index.yaml)' },
  { value: 'oci', label: 'OCI registry' },
]

const helmRepos = shallowRef<HelmSource[]>([])
const own = shallowRef<AppSource[]>([])
const loadError = ref('')
const problem = ref('')
const loaded = ref(false)

/** The form: null when closed; previousName '' adds a source. */
const form = ref<{ previousName: string; name: string; kind: string; url: string; username: string; password: string; forget: boolean } | null>(null)
const formError = ref('')
const saving = ref(false)
const removing = ref('')
/** The last check of the form as it stands: null before one, or after an edit. */
const check = ref<HelmSourceCheck | null>(null)
const testing = ref(false)

async function load() {
  loadError.value = ''
  try {
    const [all, mine] = await Promise.all([ListHelmSources(), GetHelmAppSources()])
    helmRepos.value = (all.sources ?? []).filter(s => s.origin === 'helm')
    own.value = mine?.sources ?? []
    problem.value = mine?.problem ?? ''
  } catch (err) {
    loadError.value = helmErrorMessage(err)
  } finally {
    loaded.value = true
  }
}
onMounted(load)

function add() {
  form.value = { previousName: '', name: '', kind: 'http', url: '', username: '', password: '', forget: false }
  formError.value = ''
  check.value = null
}

function edit(source: AppSource) {
  form.value = { previousName: source.name, name: source.name, kind: source.kind, url: source.url, username: source.username, password: '', forget: false }
  formError.value = ''
  check.value = null
}

const editing = computed(() => own.value.find(s => s.name === form.value?.previousName))
const urlHint = computed(() => (form.value?.kind === 'oci' ? 'oci://registry.example.com/charts' : 'https://charts.example.com'))
// A check speaks of the form as it was: any edit makes it stale, and an
// answer still on its way when the form changed is dropped.
const generation = formGeneration()
watch(form, () => {
  check.value = null
  generation.bump()
}, { deep: true })
/** The form names no credentials: no user, no new password, none kept. */
const anonymous = computed(() => {
  const f = form.value
  return !!f && !f.username.trim() && !f.password && (!editing.value?.hasPassword || f.forget)
})

function input(skipCheck: boolean) {
  const f = form.value!
  return {
    previousName: f.previousName, name: f.name, kind: f.kind, url: f.url, username: f.username,
    password: f.password, setPassword: f.password !== '' || f.forget, skipCheck,
  }
}

async function test() {
  if (!form.value || testing.value) return
  testing.value = true
  formError.value = ''
  const fresh = generation.start()
  try {
    const result = await TestHelmAppSource(input(false))
    if (fresh()) check.value = result
  } catch (err) {
    if (fresh()) formError.value = helmErrorMessage(err)
  } finally {
    testing.value = false
  }
}

async function save(skipCheck = false) {
  if (!form.value || saving.value) return
  saving.value = true
  formError.value = ''
  const fresh = generation.start()
  try {
    const result = await SaveHelmAppSource(input(skipCheck))
    if (result.error) {
      // Not saved: the form says why and offers "Save anyway" — unless it
      // changed meanwhile, when that answer is about a form that is gone.
      if (fresh()) check.value = result
      return
    }
    form.value = null
    await load()
  } catch (err) {
    formError.value = helmErrorMessage(err)
  } finally {
    saving.value = false
  }
}

async function remove(name: string) {
  if (removing.value !== name) {
    removing.value = name // a second click confirms
    return
  }
  try {
    await RemoveHelmAppSource(name)
    removing.value = ''
    await load()
  } catch (err) {
    loadError.value = helmErrorMessage(err)
  }
}
</script>

<template>
  <div class="space-y-4 text-sm" data-testid="helm-sources-section">
    <p v-if="!loaded" class="text-muted-foreground">Loading…</p>
    <p v-if="loadError" class="text-status-error">{{ loadError }}</p>

    <div v-if="loaded">
      <h3 class="text-xs font-medium uppercase tracking-wide text-muted-foreground">From your Helm</h3>
      <p v-if="helmRepos.length === 0" class="text-muted-foreground">No repositories (helm repo add adds them).</p>
      <ul v-else class="mt-1 space-y-0.5">
        <li v-for="repo in helmRepos" :key="repo.name" class="flex gap-2">
          <span class="font-medium">{{ repo.name }}</span>
          <span class="truncate text-muted-foreground">{{ repo.url }}</span>
        </li>
      </ul>
    </div>

    <div v-if="loaded">
      <h3 class="text-xs font-medium uppercase tracking-wide text-muted-foreground">Added here</h3>
      <p v-if="problem" class="text-status-error" data-testid="helm-own-sources-problem">{{ problem }}</p>
      <p v-if="own.length === 0 && !form" class="text-muted-foreground">None yet. OCI registries go here: Helm keeps no list of them.</p>
      <ul class="mt-1 space-y-1" data-testid="helm-own-sources">
        <li v-for="source in own" :key="source.name" class="flex items-center gap-2">
          <span class="font-medium">{{ source.name }}</span>
          <span class="rounded-sm bg-muted px-1 text-xs uppercase">{{ source.kind }}</span>
          <span class="min-w-0 flex-1 truncate text-muted-foreground">{{ source.url }}</span>
          <span
            v-if="source.shadowed" class="flex items-center gap-1 text-xs text-status-warning"
            :data-testid="`helm-source-shadowed-${source.name}`"
          >
            <TriangleAlert class="size-3.5" />
            Not used: a Helm repository has this name
          </span>
          <span v-if="source.username" class="text-xs text-muted-foreground">{{ source.username }}</span>
          <KeyRound v-if="source.hasPassword" class="size-3.5 text-muted-foreground" title="Password kept in the system keychain" />
          <Button variant="ghost" size="sm" class="h-7 px-2" title="Edit" @click="edit(source)">
            <Pencil class="size-3.5" />
          </Button>
          <Button
            variant="ghost" size="sm" class="h-7 px-2" :class="removing === source.name ? 'text-destructive' : ''"
            :title="removing === source.name ? 'Click again to remove' : 'Remove'" :data-testid="`helm-source-remove-${source.name}`"
            @click="remove(source.name)"
          >
            <Trash2 class="size-3.5" />
            <span v-if="removing === source.name" class="ml-1 text-xs">Remove?</span>
          </Button>
        </li>
      </ul>

      <div v-if="form" class="mt-3 space-y-2 rounded-md border p-3" data-testid="helm-source-form">
        <div class="flex flex-wrap items-center gap-2">
          <Input v-model="form.name" placeholder="Name" aria-label="Name" class="h-8 w-40" data-testid="helm-source-name" />
          <HelmPicker v-model="form.kind" :options="KINDS" label="Source kind" />
        </div>
        <Input v-model="form.url" :placeholder="urlHint" aria-label="URL" class="h-8" data-testid="helm-source-url" />
        <div class="flex flex-wrap items-center gap-2">
          <Input v-model="form.username" placeholder="User name (optional)" aria-label="User name" class="h-8 w-48" />
          <Input
            v-model="form.password" type="password" autocomplete="new-password" aria-label="Password" class="h-8 w-56" data-testid="helm-source-password"
            :placeholder="editing?.hasPassword ? 'New password (empty keeps the stored one)' : 'Password or token (optional)'"
          />
          <label v-if="editing?.hasPassword" class="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Checkbox v-model="form.forget" :disabled="form.password !== ''" />
            Forget the stored password
          </label>
        </div>
        <p class="text-xs text-muted-foreground">The password goes to the system keychain, nowhere else.</p>
        <p v-if="formError" class="text-status-error" data-testid="helm-source-error">{{ formError }}</p>
        <p v-if="check" :class="check.error ? 'text-status-warning' : 'text-status-success'" data-testid="helm-source-check">
          {{ check.error ? checkFailedText(check) : checkPassedText(check, anonymous) }}
        </p>
        <div class="flex gap-2">
          <Button size="sm" :disabled="saving || !form.name.trim() || !form.url.trim()" data-testid="helm-source-save" @click="save()">
            Save
          </Button>
          <Button
            v-if="check?.error" size="sm" variant="outline" :disabled="saving" data-testid="helm-source-save-anyway"
            @click="save(true)"
          >
            Save anyway
          </Button>
          <Button
            size="sm" variant="outline" :disabled="testing || !form.name.trim() || !form.url.trim()" data-testid="helm-source-test"
            @click="test"
          >
            {{ testing ? 'Testing…' : 'Test' }}
          </Button>
          <Button size="sm" variant="outline" @click="form = null">Cancel</Button>
        </div>
      </div>
      <Button v-if="!form" variant="outline" size="sm" class="mt-3" data-testid="helm-source-add" @click="add">
        <Plus class="mr-1 size-4" />
        Add a source
      </Button>
    </div>
  </div>
</template>
