<script setup lang="ts">
/**
 * GitOpsWarningDialog — Warning dialog with GitOps disable options
 *
 * Shows warning when namespace workloads are managed by ArgoCD or Flux.
 * Allows user to disable GitOps before suspending.
 */
import { computed, watch, useId, onUnmounted, ref } from 'vue'
import type {
  GitOpsInfo,
  GitOpsChoice,
  GitOpsDetectionResult,
} from '@/composables/namespace'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { AlertTriangle, GitBranch, RefreshCw, ShieldAlert } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const props = defineProps<{
  open: boolean
  namespace: string
  gitops: GitOpsInfo
  /** RBAC/detection issues to show user */
  detectionIssues: GitOpsDetectionResult['detectionIssues']
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  close: [choice: GitOpsChoice]
}>()

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration (same pattern as SuspendConfirmDialog)
// ─────────────────────────────────────────────────────────────────────────────
const store = useActionDialogsStore()
const dialogId = `gitops-warning-${useId()}`

watch(
  () => props.open,
  (open) => {
    if (open) {
      store.pushDialog(dialogId)
    } else {
      store.popDialog(dialogId)
    }
  },
  { immediate: true }
)

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleCancel,
  onConfirm: handleContinue,
  depth: computed(() => store.getDialogDepth(dialogId)),
})

// Format interval for display
const formatInterval = (interval: string) => {
  // "10m" → "10 minutes"
  const match = interval.match(/^(\d+)([smh])$/)
  if (!match) return interval
  const [, num, unit] = match
  const units: Record<string, string> = { s: 'seconds', m: 'minutes', h: 'hours' }
  return `${num} ${units[unit] || unit}`
}

// ─────────────────────────────────────────────────────────────────────────────
// GitOps Disable Options
// ─────────────────────────────────────────────────────────────────────────────

// User selection (default: proceed without disable)
const selectedChoice = ref<GitOpsChoice>('proceed')

// Computed: what options to show
const showArgoCDOption = computed(() => props.gitops.argocdApps.some((a) => a.autoSyncEnabled))
const showFluxOption = computed(
  () =>
    props.gitops.fluxKustomizations.some((k) => !k.suspended) ||
    props.gitops.fluxHelmReleases.some((h) => !h.suspended)
)
// When both are active, show "Disable all" only (not individual options)
const showDisableAllOption = computed(() => showArgoCDOption.value && showFluxOption.value)

function handleCancel() {
  emit('close', 'cancel')
  emit('update:open', false)
}

// IMPORTANT: Must emit BOTH events for dialog to close properly
function handleContinue() {
  emit('close', selectedChoice.value)
  emit('update:open', false)
}

// Handle external close (click outside, etc.) + reset selection on open
function handleOpenChange(open: boolean) {
  if (open) {
    selectedChoice.value = 'proceed'
  } else {
    // Emit close signal (not via handleCancel to avoid double update:open)
    emit('close', 'cancel')
  }
  emit('update:open', open)
}
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="gitops-warning-dialog max-w-lg">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="dialog-title font-medium">
          <AlertTriangle class="size-5 text-status-warning shrink-0" />
          GitOps Managed Namespace
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Workloads in "{{ namespace }}" are managed by GitOps tools. Changes may be automatically
        reverted.
      </DialogDescription>

      <div class="gitops-details">
        <!-- ArgoCD section -->
        <div v-if="gitops.argocdApps.length > 0" class="gitops-section">
          <div class="section-header">
            <GitBranch class="icon" />
            <span>ArgoCD Applications</span>
          </div>
          <ul class="gitops-list">
            <li v-for="app in gitops.argocdApps" :key="app.name">
              <span class="app-name">{{ app.name }}</span>
              <span v-if="app.autoSyncEnabled" class="badge badge-active">
                <RefreshCw class="badge-icon" /> Auto-sync
              </span>
              <span v-else class="badge badge-manual">Manual sync</span>
            </li>
          </ul>
        </div>

        <!-- Flux Kustomizations section -->
        <div v-if="gitops.fluxKustomizations.length > 0" class="gitops-section">
          <div class="section-header">
            <GitBranch class="icon" />
            <span>Flux Kustomizations</span>
          </div>
          <ul class="gitops-list">
            <li v-for="k in gitops.fluxKustomizations" :key="k.name">
              <span class="app-name">{{ k.name }}</span>
              <span v-if="k.suspended" class="badge badge-suspended">Suspended</span>
              <span v-else class="badge badge-active"> Interval: {{ formatInterval(k.interval) }} </span>
            </li>
          </ul>
        </div>

        <!-- Flux HelmReleases section -->
        <div v-if="gitops.fluxHelmReleases.length > 0" class="gitops-section">
          <div class="section-header">
            <GitBranch class="icon" />
            <span>Flux HelmReleases</span>
          </div>
          <ul class="gitops-list">
            <li v-for="h in gitops.fluxHelmReleases" :key="h.name">
              <span class="app-name">{{ h.name }}</span>
              <span v-if="h.suspended" class="badge badge-suspended">Suspended</span>
              <span v-else class="badge badge-active">Active</span>
            </li>
          </ul>
        </div>
      </div>

      <!-- RBAC/Detection Issues Warning -->
      <div v-if="detectionIssues.length > 0" class="rbac-warning">
        <div class="rbac-header">
          <ShieldAlert class="icon-rbac" />
          <span>Detection Issues (RBAC)</span>
        </div>
        <p class="rbac-description">
          Some GitOps resources could not be verified. This may indicate missing permissions or
          resources that no longer exist.
        </p>
        <ul class="rbac-list">
          <li v-for="issue in detectionIssues" :key="issue.tool">
            <strong>{{ issue.tool }}:</strong>
            {{ issue.unverifiedApps.join(', ') }}
            <span class="rbac-error">({{ issue.error.split(':')[0] }})</span>
          </li>
        </ul>
      </div>

      <!-- Options -->
      <div class="options-section">
        <label class="option">
          <input type="radio" v-model="selectedChoice" value="proceed" />
          <span class="option-label">Suspend anyway</span>
          <span class="option-hint">Changes may be reverted automatically</span>
        </label>

        <label v-if="showArgoCDOption && !showFluxOption" class="option">
          <input type="radio" v-model="selectedChoice" value="disable_argocd" />
          <span class="option-label">Disable ArgoCD auto-sync, then suspend</span>
          <span class="option-hint">Original sync policy will be restored on resume</span>
        </label>

        <label v-if="showFluxOption && !showArgoCDOption" class="option">
          <input type="radio" v-model="selectedChoice" value="disable_flux" />
          <span class="option-label">Disable Flux reconciliation, then suspend</span>
          <span class="option-hint">Flux reconciliation will be restored on resume</span>
        </label>

        <label v-if="showDisableAllOption" class="option">
          <input type="radio" v-model="selectedChoice" value="disable_all" />
          <span class="option-label">Disable all GitOps, then suspend</span>
          <span class="option-hint">All GitOps tools will be restored on resume</span>
        </label>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" @click="handleContinue">
          Continue
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.gitops-warning-dialog {
  overflow: hidden;
}

.dialog-title {
  display: flex;
  align-items: center;
  gap: 8px;
}

.gitops-details {
  margin: 16px 0;
}

.gitops-section {
  margin-bottom: 12px;
}

.section-header {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
  margin-bottom: 6px;
}

.section-header .icon {
  width: 14px;
  height: 14px;
}

.gitops-list {
  list-style: none;
  padding: 0;
  margin: 0;
}

.gitops-list li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 0;
  padding-left: 20px;
}

.app-name {
  font-family: monospace;
  font-size: 0.9em;
  overflow-wrap: break-word;
  word-break: break-all;
  min-width: 0;
}

.badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 6px;
  border-radius: 4px;
  font-size: 0.75rem;
}

.badge-icon {
  width: 10px;
  height: 10px;
}

.badge-active {
  background: oklch(from var(--status-warning) l c h / 0.15);
  color: var(--status-warning);
}

.badge-manual {
  background: var(--muted);
  color: var(--muted-foreground);
}

.badge-suspended {
  background: var(--muted);
  color: var(--muted-foreground);
}

.rbac-warning {
  margin: 16px 0;
  padding: 12px;
  background: oklch(from var(--status-warning) l c h / 0.1);
  border: 1px solid oklch(from var(--status-warning) l c h / 0.3);
  border-radius: var(--radius);
}

.rbac-header {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 600;
  color: var(--status-warning);
  margin-bottom: 8px;
}

.icon-rbac {
  width: 16px;
  height: 16px;
}

.rbac-description {
  font-size: 0.875rem;
  color: var(--muted-foreground);
  margin-bottom: 8px;
}

.rbac-list {
  list-style: none;
  padding: 0;
  margin: 8px 0;
  font-size: 0.875rem;
}

.rbac-list li {
  padding: 4px 0;
}

.rbac-error {
  color: var(--muted-foreground);
  font-size: 0.75rem;
}

.options-section {
  border-top: 1px solid var(--border);
  padding-top: 16px;
  margin-top: 16px;
}

.option {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 8px;
  border-radius: var(--radius);
  cursor: pointer;
}

.option:hover {
  background: var(--muted);
}

.option input[type='radio'] {
  accent-color: var(--primary);
}

.option-label {
  font-weight: 500;
}

.option-hint {
  width: 100%;
  padding-left: 24px;
  font-size: 0.85rem;
  color: var(--muted-foreground);
}
</style>
