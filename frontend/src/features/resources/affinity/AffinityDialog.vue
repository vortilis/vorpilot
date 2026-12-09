<script setup lang="ts">
/**
 * AffinityDialog — the "Affinity" workload action (custom dialog
 * 'action.affinity'): edits where a Deployment, StatefulSet, DaemonSet or
 * CronJob runs its pods — nodeSelector, node affinity, tolerations and pod
 * (anti-)affinity — and applies them as one JSON merge patch of the pod spec
 * (affinityPatch.ts), dry-run first. The cluster's nodes, read once on open,
 * feed the suggestions and "pods can run on N of M nodes"; without permission
 * to list nodes the dialog works on typed values alone. The dialog reads and
 * resolves its own store entry. Concurrent edits of these three fields made
 * after the dialog opened are overwritten (last writer wins).
 */
import { computed, ref, shallowRef, watch, useId, onUnmounted } from 'vue'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import type { ResourceRef as KeyboardResourceRef } from '@/composables/keyboard/types'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useNotificationStore } from '@/stores/notificationStore'
import { useScoutClient } from '@/services/scoutClient'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, kubectlTargetOf, mergePatchCommand } from '@/lib/kubectlEquivalent'
import { extractSimpleName } from '@/lib/resourceUtils'
import {
  formFromPodSpec, keptNotes, normalizedForm, objectAt, podSpecFieldsFromForm, podSpecOf, podSpecPath,
  type AffinityForm, type Obj,
} from './affinityModel'
import { affinityMergePatch } from './affinityPatch'
import { daemonSetTolerations, fitsNode, summarizeNodes } from './nodeScheduling'
import { useAffinityNodes } from './useAffinityNodes'
import AffinityNodesTab from './AffinityNodesTab.vue'
import AffinityTolerationsTab from './AffinityTolerationsTab.vue'
import AffinityPodsTab from './AffinityPodsTab.vue'

interface AffinityDialogContext { resource: KeyboardResourceRef }

const DIALOG_ID = 'action.affinity'

const store = useActionDialogsStore()
const notifications = useNotificationStore()
const client = useScoutClient()

const state = computed(() => store.getCustomDialog<AffinityDialogContext>(DIALOG_ID))
const open = computed(() => state.value?.open ?? false)
const target = computed(() => state.value?.context?.resource)

const { nodes, state: nodesState } = useAffinityNodes(() => target.value?.clusterId ?? '', () => open.value)
const summary = computed(() => summarizeNodes(nodes.value))

const tab = ref('nodes')
const manifest = shallowRef<Obj | null>(null)
const loading = ref(false)
const loadError = ref<string | null>(null)
const form = shallowRef<AffinityForm>(formFromPodSpec(undefined))
const initial = ref('')
const applying = ref(false)
const applyError = ref<string | null>(null)
const showNodes = ref(false)

/**
 * One number per opening (and per workload while open). Every await checks it,
 * so a slow read or patch of a workload the dialog has left never fills the
 * form of, or resolves, the next one.
 */
let session = 0

const kind = computed(() => extractSimpleName(target.value?.resourceType ?? ''))
const podSpec = computed(() => (manifest.value && target.value ? podSpecOf(manifest.value, target.value.resourceType) : undefined))
/** The pod template: the pod spec path without its last 'spec'. */
const template = computed(() => objectAt(manifest.value, podSpecPath(target.value?.resourceType ?? '')?.slice(0, -1) ?? ['-']))
const podLabels = computed<Record<string, string>>(() => (objectAt(template.value, ['metadata', 'labels']) ?? {}) as Record<string, string>)
/** StatefulSet / DaemonSet with updateStrategy OnDelete: pods change only when recreated. */
const onDelete = computed(() => objectAt(manifest.value, ['spec', 'updateStrategy'])?.type === 'OnDelete')

watch(() => (open.value ? target.value : undefined), async (t) => {
  const my = ++session
  applyError.value = null
  applying.value = false
  showNodes.value = false
  tab.value = 'nodes'
  manifest.value = null
  loadError.value = null
  if (!t) return
  if (!client.getManifest) {
    loadError.value = 'Reading the workload is not supported here.'
    return
  }
  loading.value = true
  try {
    const response = await client.getManifest({ clusterId: t.clusterId, namespace: t.namespace ?? '', resourceType: t.resourceType, name: t.name, format: 'json' })
    if (my !== session) return
    manifest.value = JSON.parse(response.manifest) as Obj
    form.value = formFromPodSpec(podSpec.value)
    initial.value = JSON.stringify(podSpecFieldsFromForm(form.value))
  } catch (e) {
    if (my === session) loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (my === session) loading.value = false
  }
}, { immediate: true })

/** The form as Apply would write it: the count, the tab badges and "changed" go by it. */
const written = computed(() => normalizedForm(form.value))
const changed = computed(() => !!manifest.value && JSON.stringify(podSpecFieldsFromForm(form.value)) !== initial.value)
const patch = computed(() => (target.value && manifest.value ? affinityMergePatch(target.value.resourceType, podSpec.value, form.value) : null))
const notes = computed(() => keptNotes(form.value))

const extraTolerations = computed(() => (kind.value === 'daemonsets' ? daemonSetTolerations(podSpec.value?.hostNetwork === true) : []))
const verdicts = computed(() => nodes.value.map(node => ({ node: node.name, verdict: fitsNode(node, written.value, extraTolerations.value) })))
const fitting = computed(() => verdicts.value.filter(v => v.verdict.fits).length)
const noFitNote = computed(() => (kind.value === 'daemonsets'
  ? 'No node fits: the DaemonSet will run no pods.'
  : 'No node fits: new pods will stay Pending.'))

const commands = computed(() => (target.value && patch.value && changed.value
  ? [mergePatchCommand(kubectlTargetOf(target.value), patch.value, contextOfPlatform(isDesktopMode()))]
  : []))

const rolloutNote = computed(() => {
  if (kind.value === 'cronjobs') return 'Applies to the next runs; running jobs keep their pods.'
  if (onDelete.value) return 'With updateStrategy OnDelete, pods pick up the change only when they are recreated.'
  return 'Changing the pod template starts a rollout.'
})

const nodesNote = computed(() => {
  if (nodesState.value === 'no-access') return 'No permission to list nodes: no suggestions and no node count.'
  if (nodesState.value === 'unavailable') return 'The nodes could not be read: no suggestions and no node count.'
  return ''
})

function notify(type: 'success' | 'error', title: string, message: string): void {
  notifications.addNotification({ id: crypto.randomUUID(), type, title, message, createdAt: Date.now(), dismissed: false })
}

/**
 * Dry run, then the patch. A patch that finishes after the dialog moved on
 * (closed, another workload) tells its outcome as a notification only: the
 * dialog's entry now belongs to that other opening.
 */
async function apply(): Promise<void> {
  const t = target.value
  if (!t || !patch.value || !changed.value || applying.value || !client.patchResource) return
  const my = session
  applying.value = true
  applyError.value = null
  const request = {
    clusterId: t.clusterId, namespace: t.namespace ?? '', resourceType: t.resourceType, name: t.name,
    patchType: 'MERGE' as const, patch: JSON.stringify(patch.value),
  }
  try {
    await client.patchResource({ ...request, dryRun: true })
    await client.patchResource(request)
    notify('success', 'Affinity updated', t.name)
    if (my === session) store.resolveCustomDialog(DIALOG_ID, { applied: true })
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e)
    if (my === session) applyError.value = message
    else notify('error', 'Affinity not updated', `${t.name}: ${message}`)
  } finally {
    if (my === session) applying.value = false
  }
}

function cancel(): void {
  store.closeCustomDialog(DIALOG_ID)
}

const stackId = `affinity-${useId()}`
watch(open, (isOpen) => (isOpen ? store.pushDialog(stackId) : store.popDialog(stackId)), { immediate: true })
onUnmounted(() => store.popDialog(stackId))
// Enter on a focused button (Add group, a menu's trigger) presses it rather
// than applying a half-edited form; Enter in a field applies, as elsewhere.
const { dialogRef } = useDialogKeyboard({
  open,
  onCancel: cancel,
  onConfirm: () => { void apply() },
  depth: computed(() => store.getDialogDepth(stackId)),
  enterOnFocusedButton: 'click',
})
</script>

<template>
  <Dialog :open="open" @update:open="(value: boolean) => { if (!value) cancel() }">
    <DialogContent ref="dialogRef" class="max-w-2xl">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Affinity — {{ target?.name }}</DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        The nodes its pods may run on, the taints they tolerate, and the pods they run next to or away from.
      </DialogDescription>

      <p v-if="loading" class="py-6 text-sm text-muted-foreground">Reading the workload…</p>
      <p v-else-if="loadError" class="py-6 text-sm text-destructive">{{ loadError }}</p>
      <div v-else-if="manifest" class="max-h-[60vh] space-y-3 overflow-y-auto pr-1" data-testid="affinity-body">
        <Tabs v-model="tab">
          <TabsList>
            <TabsTrigger value="nodes" class="text-xs">Nodes</TabsTrigger>
            <TabsTrigger value="tolerations" class="text-xs">Tolerations ({{ written.tolerations.length }})</TabsTrigger>
            <TabsTrigger value="pods" class="text-xs">Pods ({{ written.podRules.length }})</TabsTrigger>
          </TabsList>
          <TabsContent value="nodes" class="pt-3">
            <AffinityNodesTab v-model="form" :labels="summary.labels" />
          </TabsContent>
          <TabsContent value="tolerations" class="pt-3">
            <AffinityTolerationsTab v-model="form" :taints="summary.taints" />
          </TabsContent>
          <TabsContent value="pods" class="pt-3">
            <AffinityPodsTab v-model="form" :topology-keys="summary.topologyKeys" :pod-labels="podLabels" />
          </TabsContent>
        </Tabs>

        <p v-if="notes.length" class="text-xs text-muted-foreground">Kept as is, edit in YAML: {{ notes.join(', ') }}.</p>

        <div v-if="nodesState === 'ready'" class="space-y-1 text-xs" data-testid="affinity-fit">
          <button type="button" class="underline-offset-2 hover:underline" :class="fitting === 0 ? 'text-destructive' : 'text-muted-foreground'" @click="showNodes = !showNodes">
            Pods can run on {{ fitting }} of {{ nodes.length }} {{ nodes.length === 1 ? 'node' : 'nodes' }}
          </button>
          <p v-if="fitting === 0" class="text-destructive">{{ noFitNote }}</p>
          <ul v-if="showNodes" class="max-h-40 overflow-y-auto rounded-md border p-2 font-mono">
            <li v-for="v in verdicts" :key="v.node" :class="v.verdict.fits ? '' : 'text-muted-foreground'">
              {{ v.node }}<span v-if="!v.verdict.fits"> — {{ v.verdict.reason }}</span>
            </li>
          </ul>
        </div>
        <p v-else-if="nodesState === 'loading'" class="text-xs text-muted-foreground">Reading nodes…</p>
        <p v-else-if="nodesNote" class="text-xs text-muted-foreground" data-testid="affinity-nodes-note">{{ nodesNote }}</p>

        <p v-if="changed" class="text-xs text-muted-foreground">{{ rolloutNote }}</p>
        <KubectlEquivalent :commands="commands" :with-context="isDesktopMode()" />
        <p v-if="applyError" class="text-xs text-destructive" data-testid="affinity-error">{{ applyError }}</p>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="cancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!changed || applying" data-testid="affinity-apply" @click="apply">
          Apply
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
