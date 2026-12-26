<script setup lang="ts">
/**
 * DebugContainerDialog — the "Debug" pod action (custom dialog 'action.debug'):
 * adds an ephemeral debug container to a running pod, waits for it to start and
 * opens a terminal in it in the bottom panel.
 *
 * The pod comes live (useResourceDetailLive) for as long as the dialog is
 * open: the same object gives the targets to choose from and, after the
 * container was added, its start. The dialog may be closed at any moment. The
 * container keeps starting without it; a request still in flight then tells
 * its outcome as a notification.
 *
 * ActionDialogs mounts it per opening (keyed by pod and container), so nothing
 * of an earlier pod is left in it. It resolves its own store entry.
 */
import { computed, onBeforeUnmount, onUnmounted, ref, shallowRef, useId, watch } from 'vue'
import { Loader2 } from 'lucide-vue-next'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { KeyboardHint } from '@/components/ui/kbd'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import KubectlEquivalent from '@/components/KubectlEquivalent.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import type { ResourceRef } from '@/composables/keyboard/types'
import { useResourceDetailLive } from '@/composables/useResourceDetailLive'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, debugCommand, kubectlTargetOf } from '@/lib/kubectlEquivalent'
import { useScoutClient } from '@/services/scoutClient'
import type { AddDebugContainerResponse, DebugProfile } from '@/services/adapters/types-actions'
import { helmErrorMessage } from '@/services/adapters/types-helm'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useNotificationStore } from '@/stores/notificationStore'
import {
  LIFETIMES, PROFILES, appliedProfileLabel, debugStart, debugTargets, defaultTarget, kubectlProfile, refusalHint,
  sharesNodeProcesses, type Lifetime, type PodObject,
} from './debugContainerModel'
import { useDebugImage } from './useDebugImage'

const props = defineProps<{
  resource: ResourceRef
  /** The container it was opened from; undefined when opened from the pod. */
  container?: string
}>()

const DIALOG_ID = 'action.debug'

const store = useActionDialogsStore()
const panelStore = useBottomPanelStore()
const notifications = useNotificationStore()
const client = useScoutClient()
const debugImage = useDebugImage()
const desktop = isDesktopMode()
const fieldId = useId()

const live = useResourceDetailLive({
  clusterId: () => props.resource.clusterId,
  namespace: () => props.resource.namespace,
  resourceType: 'pods',
  resourceName: () => props.resource.name,
})
const pod = computed(() => live.resource.value as unknown as PodObject | null)

// ── The form ──
const image = ref(debugImage.initialImage())
const target = ref('')
const profile = ref<DebugProfile>('automatic')
const lifetime = ref<Lifetime>('3600')

/** Set once, from the first look at the pod: a container that comes and goes must not move the choice under the user. */
const targetReady = ref(false)
watch(pod, (now) => {
  if (!now || targetReady.value) return
  target.value = defaultTarget(now, props.container)
  targetReady.value = true
}, { immediate: true })

const targets = computed(() => (pod.value ? debugTargets(pod.value) : []))
const targetOptions = computed(() => {
  const names = target.value && !targets.value.includes(target.value) ? [target.value, ...targets.value] : targets.value
  return [{ value: '', label: 'None' }, ...names.map(name => ({ value: name, label: name }))]
})
const targetStopped = computed(() => target.value !== '' && !targets.value.includes(target.value))
const targetNote = computed(() => {
  if (targetStopped.value) return `${target.value} is not running now. Choose another container or None.`
  if (target.value) return 'Shares its processes, and ends when it restarts.'
  if (props.container && !targets.value.includes(props.container)) {
    return `${props.container} is not running: the debug container cannot share its processes or open its files.`
  }
  return 'Shares no container\'s processes, and keeps running when they restart.'
})

const profileHint = computed(() => PROFILES.find(p => p.value === profile.value)?.hint ?? '')
const nodeWarning = computed(() => pod.value !== null && sharesNodeProcesses(pod.value) && profile.value !== 'restricted')

const commands = computed(() => {
  const kubectl = pod.value && image.value.trim() ? kubectlProfile(pod.value, profile.value) : null
  return kubectl
    ? [debugCommand(kubectlTargetOf(props.resource), image.value.trim(), target.value, kubectl, contextOfPlatform(desktop))]
    : []
})

// ── Adding the container and its start ──
const adding = ref(false)
const added = ref<AddDebugContainerResponse | null>(null)
/** What was sent: the form can still be changed while the request runs. */
const sent = shallowRef({ image: '', lifetimeLabel: '' })
const refusal = shallowRef<{ message: string; hint: string } | null>(null)

/** UIDs of the pods the stream has shown under this name (see debugStart). */
const seenUids = new Set<string>()
const seen = ref(false)
watch([pod, added], ([now, response]) => {
  const uid = (now?.metadata as { uid?: string } | undefined)?.uid
  if (uid) seenUids.add(uid)
  if (response && seenUids.has(response.podUid)) seen.value = true
}, { flush: 'sync', immediate: true })
const start = computed(() => (added.value ? debugStart(pod.value, added.value, seen.value) : null))

const canStart = computed(() => pod.value !== null && !live.error.value && !adding.value && !added.value
  && image.value.trim() !== '' && !targetStopped.value)

/** False once the dialog is gone: a late answer has only the notification left. */
let shown = true
onBeforeUnmount(() => { shown = false })

function notify(type: 'success' | 'error', title: string, message: string): void {
  notifications.addNotification({ id: crypto.randomUUID(), type, title, message, createdAt: Date.now(), dismissed: false })
}

async function add(): Promise<void> {
  if (!canStart.value || !client.addDebugContainer) return
  const { clusterId, namespace = '', name } = props.resource
  const asked = { image: image.value.trim(), profile: profile.value }
  sent.value = { image: asked.image, lifetimeLabel: LIFETIMES.find(l => l.value === lifetime.value)?.label ?? '' }
  adding.value = true
  refusal.value = null
  try {
    const response = await client.addDebugContainer({
      clusterId, namespace, podName: name, ...asked,
      targetContainer: target.value || undefined,
      lifetimeSeconds: Number(lifetime.value),
    })
    if (shown) added.value = response
    else notify('success', 'Debug container added', `${response.containerName} in ${name}. Exec on the pod lists it once it runs.`)
  } catch (e) {
    const message = helmErrorMessage(e)
    // The hint is about the profile that was refused, whatever is chosen next.
    if (shown) refusal.value = { message, hint: refusalHint(message, asked.profile, namespace) }
    else notify('error', 'Debug container not added', `${name}: ${message}`)
  } finally {
    adding.value = false
  }
}

watch(() => start.value?.state, (state) => {
  if (state !== 'running' || !added.value) return
  const { clusterId, namespace = '', name } = props.resource
  const { containerName, appliedProfile } = added.value
  debugImage.remember(sent.value.image)
  panelStore.openExecTab({ clusterId, namespace, name, kind: 'pods', container: containerName })
  notify('success', 'Debug container started',
    `${containerName} in ${name}. Profile: ${appliedProfileLabel(appliedProfile)}. Ends in ${sent.value.lifetimeLabel}.`)
  store.resolveCustomDialog(DIALOG_ID, { containerName })
})

/** Back to the form after a container that did not start: another one gets another name. */
function startOver(): void {
  added.value = null
  seen.value = false
}

function close(): void {
  store.closeCustomDialog(DIALOG_ID)
}

const stackId = `debug-${fieldId}`
store.pushDialog(stackId)
onUnmounted(() => store.popDialog(stackId))
const { dialogRef } = useDialogKeyboard({
  open: true,
  onCancel: close,
  onConfirm: () => { void add() },
  depth: computed(() => store.getDialogDepth(stackId)),
  // Enter on a menu's button opens the menu; in the image field it starts.
  enterOnFocusedButton: 'click',
})
</script>

<template>
  <Dialog :open="true" @update:open="(value: boolean) => { if (!value) close() }">
    <DialogContent ref="dialogRef" class="max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Debug — {{ resource.name }}</DialogTitle>
      </DialogHeader>
      <DialogDescription class="pt-1">
        Adds a container with your tools to the running pod and opens a terminal in it.
      </DialogDescription>

      <!-- The container was added: its start -->
      <div v-if="added && start" class="space-y-2 py-2 text-sm" data-testid="debug-start">
        <template v-if="start.state === 'failed'">
          <p class="text-destructive">{{ added.containerName }} did not start.</p>
          <p class="break-words text-xs text-destructive">{{ start.detail }}</p>
        </template>
        <template v-else>
          <p class="flex items-center gap-2">
            <Loader2 class="size-4 shrink-0 animate-spin" />
            Starting {{ added.containerName }} ({{ appliedProfileLabel(added.appliedProfile) }})…
          </p>
          <p v-if="live.error.value" class="break-words text-xs text-destructive" data-testid="debug-lost">
            Its start can no longer be followed: {{ live.error.value }}
          </p>
          <p v-else-if="start.state === 'starting' && start.detail" class="break-words text-xs text-status-warning" data-testid="debug-waiting">
            {{ start.detail }}. Kubernetes keeps trying.
          </p>
          <p class="text-xs text-muted-foreground">You can close this dialog: Exec on the pod lists the container once it runs.</p>
        </template>
      </div>

      <p v-else-if="live.error.value" class="py-4 text-sm text-destructive">{{ live.error.value }}</p>
      <p v-else-if="!pod" class="py-4 text-sm text-muted-foreground">
        {{ live.status.value === 'success' ? 'The pod is gone.' : 'Reading the pod…' }}
      </p>

      <!-- The form -->
      <div v-else class="max-h-[65vh] space-y-3 overflow-y-auto py-2 pr-1" data-testid="debug-form">
        <div class="space-y-1">
          <label :for="`${fieldId}-image`" class="text-sm text-muted-foreground">Image</label>
          <Input :id="`${fieldId}-image`" v-model="image" type="text" :disabled="adding" data-testid="debug-image" />
        </div>

        <div class="space-y-1">
          <label :for="`${fieldId}-target`" class="text-sm text-muted-foreground">Target container</label>
          <ChoiceMenu :id="`${fieldId}-target`" v-model="target" name="Target container" wide :invalid="targetStopped" :options="targetOptions" />
          <p class="text-xs" :class="targetStopped ? 'text-destructive' : 'text-muted-foreground'" data-testid="debug-target-note">{{ targetNote }}</p>
        </div>

        <div class="space-y-1">
          <label :for="`${fieldId}-profile`" class="text-sm text-muted-foreground">Profile</label>
          <ChoiceMenu :id="`${fieldId}-profile`" v-model="profile" name="Profile" wide :options="PROFILES" />
          <p class="text-xs text-muted-foreground">{{ profileHint }}</p>
          <p v-if="nodeWarning" class="text-xs text-status-warning" data-testid="debug-node-warning">
            This pod shares the processes of its node. The debug container can reach every process on the node and, through them, the node's files.
          </p>
        </div>

        <div class="space-y-1">
          <label :for="`${fieldId}-lifetime`" class="text-sm text-muted-foreground">Ends after</label>
          <ChoiceMenu :id="`${fieldId}-lifetime`" v-model="lifetime" name="Ends after" wide :options="LIFETIMES" />
          <p class="text-xs text-muted-foreground">
            It keeps running when you close the terminal. Kubernetes cannot remove it: it stays listed in the pod until the pod is deleted.
          </p>
        </div>

        <KubectlEquivalent :commands="commands" :with-context="desktop" />

        <div v-if="refusal" class="space-y-1 text-xs text-destructive" data-testid="debug-refusal">
          <p v-if="refusal.hint">{{ refusal.hint }}</p>
          <p class="break-words" :class="{ 'opacity-80': refusal.hint }">{{ refusal.message }}</p>
        </div>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="close">
          {{ added ? 'Close' : 'Cancel' }}
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button v-if="start?.state === 'failed'" tabindex="-1" data-testid="debug-start-over" @click="startOver">Add another</Button>
        <Button v-else-if="!added" tabindex="-1" :disabled="!canStart" data-testid="debug-add" @click="add">
          <Loader2 v-if="adding" class="size-4 animate-spin" />
          Start
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
