<!--
  HelmOperationStatus — the part both operation dialogs share: why the
  operation is refused (the release this server runs from, missing
  permissions), what may still go wrong (unchecked permissions, a GitOps
  controller that will undo it), and once it runs, its progress and result.
-->
<script setup lang="ts">
import { AlertTriangle, CheckCircle2, GitBranch, Loader2, ShieldOff, XCircle } from 'lucide-vue-next'
import type { HelmOperationPlan, HelmOperationResult } from '@/services/adapters/types-helm'
import { permissionGapText as gapText } from './helmView'

defineProps<{
  plan: HelmOperationPlan | null
  planLoading: boolean
  planError: string
  running: boolean
  progress: string[]
  result: HelmOperationResult | null
  runError: string
  /** What success means, e.g. "Rolled back to revision 3." */
  successText: string
}>()
</script>

<template>
  <div class="flex flex-col gap-2 text-sm">
    <p v-if="planLoading" class="flex items-center gap-2 text-muted-foreground">
      <Loader2 class="size-4 animate-spin" /> Checking permissions…
    </p>
    <p v-else-if="planError" class="text-status-error">Could not check the operation: {{ planError }}</p>

    <template v-if="plan">
      <div v-if="plan.blockedReason" class="flex items-start gap-2 rounded-sm bg-status-error/10 p-2 text-status-error">
        <ShieldOff class="size-4 mt-0.5 shrink-0" />
        <span>{{ plan.blockedReason }}</span>
      </div>
      <div v-if="plan.denied.length" class="rounded-sm bg-status-error/10 p-2">
        <p class="flex items-center gap-2 text-status-error"><ShieldOff class="size-4 shrink-0" /> You lack the permissions this needs:</p>
        <ul class="mt-1 ml-6 list-disc text-xs max-h-28 overflow-y-auto">
          <li v-for="gap in plan.denied" :key="gapText(gap)">{{ gapText(gap) }}</li>
        </ul>
      </div>
      <p v-if="plan.permissionsUnknown" class="flex items-start gap-2 text-status-warning">
        <AlertTriangle class="size-4 mt-0.5 shrink-0" />
        <span>Some permissions could not be checked; the operation may still fail on them.</span>
      </p>
      <p v-if="plan.gitopsOwner" class="flex items-start gap-2 text-status-warning">
        <GitBranch class="size-4 mt-0.5 shrink-0" />
        <span>{{ plan.gitopsOwner }} manages this release and will undo the change on its next sync. Suspend it first.</span>
      </p>
    </template>

    <div v-if="running || progress.length" class="rounded-sm border border-border bg-muted/40 p-2 font-mono text-xs">
      <p v-if="running" class="mb-1 flex items-center gap-2 font-sans text-muted-foreground">
        <Loader2 class="size-3.5 animate-spin" /> Running… it goes on even if you close this dialog.
      </p>
      <p v-for="(line, i) in progress" :key="i" class="truncate" :title="line">{{ line }}</p>
    </div>
    <p v-if="result?.success" class="flex items-center gap-2 text-status-success" data-testid="helm-op-success">
      <CheckCircle2 class="size-4" /> {{ successText }}
    </p>
    <p v-else-if="result" class="flex items-start gap-2 text-status-error" data-testid="helm-op-failed">
      <XCircle class="size-4 mt-0.5 shrink-0" /> <span>Helm says: {{ result.error }}</span>
    </p>
    <p v-if="result?.kept.length" class="text-xs text-muted-foreground">
      Left in place by their resource policy: {{ result.kept.join(', ') }}
    </p>
    <p v-if="runError" class="text-status-error" data-testid="helm-op-error">{{ runError }}</p>
  </div>
</template>
