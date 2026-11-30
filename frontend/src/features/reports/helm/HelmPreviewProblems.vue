<!--
  HelmPreviewProblems — what an upgrade preview found standing in the way:
  the permissions applying it needs that the user lacks, what the API server
  refused in the per-object dry run, and a note when some permissions could
  not be checked. Shared by the values and the chart upgrade dialogs.
-->
<script setup lang="ts">
import type { HelmPermissionGap } from '@/services/adapters/types-helm'
import { permissionGapText as gapText } from './helmView'

defineProps<{
  denied: HelmPermissionGap[]
  applyErrors: string[]
  permissionsUnknown: boolean
  /** What is being applied, for the sentence ("these values", "this version"). */
  subject: string
}>()
</script>

<template>
  <div
    v-if="denied.length || applyErrors.length"
    class="rounded-sm bg-status-error/10 p-2 text-sm text-status-error"
    data-testid="helm-preview-blocked"
  >
    <p v-if="denied.length">You lack the permissions applying {{ subject }} needs:</p>
    <ul v-if="denied.length" class="mt-1 ml-5 list-disc text-xs max-h-24 overflow-y-auto">
      <li v-for="gap in denied" :key="gapText(gap)">{{ gapText(gap) }}</li>
    </ul>
    <p v-if="applyErrors.length" :class="{ 'mt-2': denied.length }">The API server refused:</p>
    <ul v-if="applyErrors.length" class="mt-1 ml-5 list-disc text-xs max-h-24 overflow-y-auto">
      <li v-for="refusal in applyErrors" :key="refusal">{{ refusal }}</li>
    </ul>
  </div>
  <p v-if="permissionsUnknown" class="text-sm text-status-warning">
    Some permissions could not be checked; applying may still fail on them.
  </p>
</template>
