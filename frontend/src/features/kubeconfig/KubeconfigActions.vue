<!--
  KubeconfigActions — the edit buttons of the kubeconfig page's card for one
  selected row, and their dialogs. A context in effect: Rename, Namespace
  (picked from the cluster's namespaces when it is connected), Cluster, User
  (only its own file's, in effect), Use as current. A cluster in effect: New
  context (in its file, with a user of that file). Every entry: Delete, which
  takes what hangs on it and keeps what others use (KubeconfigDeleteDialog).
  A file that cannot be edited shows why instead of buttons.

  A dialog takes the files' hashes when it opens and sends those: an edit is
  refused when a file changed since, and a form says so before saving
  (KubeconfigFormDialog stale). Its warnings come from kubeconfigEdit.ts with
  what the cluster has open in the app.
-->
<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import { Button } from '@/components/ui/button'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import type { backend } from '../../../wailsjs/go/models'
import KubeconfigFormDialog, { type FormValues } from './KubeconfigFormDialog.vue'
import KubeconfigDeleteDialog from './KubeconfigDeleteDialog.vue'
import {
  editWarnings, entryRefsOf, fileEditBlock, fileHashes, firstExistingFile, hashesChanged, sameFileNames, twinFile,
  type EditKind,
} from './kubeconfigEdit'
import { useClusterNamespaces } from './useClusterNamespaces'
import type { EditRequest, KubeconfigEdit } from './useKubeconfigEdit'

type Dialog = 'rename' | 'namespace' | 'cluster' | 'user' | 'create' | 'delete' | 'use'

const props = defineProps<{
  view: backend.KubeconfigView
  id: string
  edit: KubeconfigEdit
}>()

const context = computed(() => props.view.contexts.find(c => c.id === props.id))
const cluster = computed(() => props.view.clusters.find(c => c.id === props.id))
const user = computed(() => props.view.users.find(u => u.id === props.id))
const entity = computed(() => context.value ?? cluster.value ?? user.value)
const inEffect = computed(() => !!entity.value && !entity.value.shadowedBy)
const labelOf = (path: string) => props.view.files.find(f => f.path === path)?.label ?? path
const fileLabel = computed(() => labelOf(entity.value?.file ?? ''))
const blocked = computed(() => (entity.value ? fileEditBlock(props.view, entity.value.file) : ''))
const firstFile = computed(() => firstExistingFile(props.view))
const currentBlocked = computed(() => (firstFile.value ? fileEditBlock(props.view, firstFile.value.path) : 'No file of the list exists.'))

const open = ref<Dialog | null>(null)
const snapshot = shallowRef<Record<string, string>>({})
const formError = ref('')
const actionError = ref('')
const stale = computed(() => open.value !== null && hashesChanged(props.view, snapshot.value))
const namespaces = useClusterNamespaces()

/** Contexts in effect that reach the selected cluster: what its namespaces are read through. */
const clusterContexts = computed(() => props.view.contexts
  .filter(c => !c.shadowedBy && c.clusterId === props.id)
  .map(c => c.name))

function show(dialog: Dialog): void {
  snapshot.value = fileHashes(props.view)
  formError.value = ''
  actionError.value = ''
  namespaces.reset()
  if (dialog === 'namespace' && context.value) void namespaces.load([context.value.name])
  if (dialog === 'create') void namespaces.load(clusterContexts.value)
  open.value = dialog
}

function close(value: boolean): void {
  if (!value) open.value = null
}

/** The overridden definition that takes effect on a rename, by its file's label. */
const twin = computed(() => {
  const c = context.value
  if (!c || !inEffect.value) return ''
  const file = twinFile(props.view, props.view.contexts, c.name, c.file)
  return file ? labelOf(file) : ''
})

function warningsFor(kind: EditKind): string[] {
  const c = context.value
  if (!c) return []
  return editWarnings(kind, c.name, props.edit.clusterImpact(c.name), kind === 'rename' ? twin.value : '')
}

function request(fields: Partial<EditRequest>): EditRequest {
  return {
    op: '', file: entity.value?.file ?? '', name: entity.value?.name ?? '', newName: '', value: '',
    cluster: '', user: '', namespace: '', entries: [], deleteUnused: false, ...fields,
  }
}

/** Sends an edit from a form; the form stays open with Go's refusal. */
async function submitForm(fields: Partial<EditRequest>): Promise<void> {
  formError.value = await props.edit.run(request(fields), snapshot.value)
  if (!formError.value) open.value = null
}

/** Sends an edit from a confirmation (which closes itself). */
async function submitConfirmed(fields: Partial<EditRequest>): Promise<void> {
  actionError.value = await props.edit.run(request(fields), snapshot.value)
}

const namespaceChoice = computed(() => ({ options: namespaces.names.value, loading: namespaces.loading.value }))

const form = computed(() => {
  const c = context.value
  const name = entity.value?.name ?? ''
  switch (open.value) {
    case 'rename':
      return {
        title: `Rename context ${name}`, description: `The context is renamed in ${fileLabel.value}.`, confirmLabel: 'Rename',
        nameField: { label: 'New name', initial: name }, warnings: warningsFor('rename'),
        submit: (v: FormValues) => submitForm({ op: 'rename-context', newName: v.name }),
      }
    case 'namespace':
      return {
        title: `Namespace of ${name}`, description: 'The namespace the context opens in; none set means default.', confirmLabel: 'Save',
        namespaceField: { label: 'Namespace', initial: c?.namespace ?? '', ...namespaceChoice.value },
        warnings: warningsFor('namespace'),
        submit: (v: FormValues) => submitForm({ op: 'set-namespace', value: v.namespace }),
      }
    case 'cluster':
    case 'user': {
      const kind = open.value
      return {
        title: `${kind === 'cluster' ? 'Cluster' : 'User'} of ${name}`,
        description: `Only the ${kind}s of ${fileLabel.value} can be used: a context uses its own file's.`,
        confirmLabel: 'Save',
        pickField: {
          label: kind === 'cluster' ? 'Cluster' : 'User',
          options: sameFileNames(props.view, kind, c?.file ?? ''),
          noneLabel: kind === 'user' ? 'No user' : undefined,
          initial: (kind === 'cluster' ? c?.cluster : c?.user) ?? '',
        },
        warnings: warningsFor('repoint'),
        submit: (v: FormValues) => submitForm({ op: kind === 'cluster' ? 'set-cluster' : 'set-user', value: v.pick }),
      }
    }
    case 'create':
      return {
        title: `New context with ${name}`, description: `The context is added to ${fileLabel.value}, the cluster's file.`, confirmLabel: 'Create',
        nameField: { label: 'Name', initial: '' },
        pickField: { label: 'User', options: sameFileNames(props.view, 'user', entity.value?.file ?? ''), noneLabel: 'No user', initial: '' },
        namespaceField: { label: 'Namespace', initial: '', ...namespaceChoice.value },
        warnings: [] as string[],
        submit: (v: FormValues) => submitForm({
          op: 'create-context', name: '', newName: v.name, cluster: name, user: v.pick, namespace: v.namespace,
        }),
      }
  }
  return null
})

const deleteEntries = computed(() => entryRefsOf(props.view, [props.id]))
</script>

<template>
  <div v-if="entity" class="space-y-2" data-testid="kubeconfig-actions">
    <p v-if="blocked" class="text-xs text-muted-foreground" data-testid="kubeconfig-actions-blocked">Not editable here: {{ blocked }}</p>
    <div v-else class="flex flex-wrap gap-1.5">
      <template v-if="context && inEffect">
        <Button size="sm" variant="outline" data-testid="kubeconfig-action-rename" @click="show('rename')">Rename</Button>
        <Button size="sm" variant="outline" data-testid="kubeconfig-action-namespace" @click="show('namespace')">Namespace</Button>
        <Button size="sm" variant="outline" data-testid="kubeconfig-action-cluster" @click="show('cluster')">Cluster</Button>
        <Button size="sm" variant="outline" data-testid="kubeconfig-action-user" @click="show('user')">User</Button>
        <Button
          v-if="!context.current"
          size="sm"
          variant="outline"
          :disabled="!!currentBlocked"
          :title="currentBlocked"
          data-testid="kubeconfig-action-use"
          @click="show('use')"
        >
          Use as current
        </Button>
      </template>
      <Button v-if="cluster && inEffect" size="sm" variant="outline" data-testid="kubeconfig-action-create" @click="show('create')">New context</Button>
      <Button size="sm" variant="outline" class="text-status-error" data-testid="kubeconfig-action-delete" @click="show('delete')">
        Delete
      </Button>
    </div>
    <p v-if="actionError" class="text-xs text-status-error" data-testid="kubeconfig-action-error">{{ actionError }}</p>

    <KubeconfigFormDialog
      v-if="form"
      :open="!!form"
      :title="form.title"
      :description="form.description"
      :confirm-label="form.confirmLabel"
      :name-field="form.nameField"
      :namespace-field="form.namespaceField"
      :pick-field="form.pickField"
      :warnings="form.warnings"
      :stale="stale"
      :saving="edit.saving.value"
      :error="formError"
      @update:open="close"
      @submit="form.submit"
    />
    <KubeconfigDeleteDialog
      v-if="open === 'delete'"
      :open="open === 'delete'"
      :view="view"
      :entries="deleteEntries"
      :edit="edit"
      @update:open="close"
    />
    <ConfirmDialog
      :open="open === 'use'"
      :title="`Use ${entity.name} as the current context?`"
      :message="`kubectl's current-context is written to ${firstFile?.label ?? ''}, the first file of the list, as kubectl does.`"
      :resource-names="[entity.name]"
      confirm-label="Use"
      @update:open="close"
      @confirm="submitConfirmed({ op: 'use-context' })"
    />
  </div>
</template>
