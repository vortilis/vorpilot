<!--
  KubeconfigRow — one row of a kubeconfig page column: a context, cluster or
  user (or a placeholder for a name no file defines), placed where the layout
  put it (top, height), so the links drawn from the layout meet it. Shows the
  name, one line of detail, the worst problem's icon, the file's number when
  several files are merged, and for a context the app's state as a dot.
-->
<script setup lang="ts">
import { AlertCircle, AlertTriangle, Star } from 'lucide-vue-next'
import type { LayoutRow } from './kubeconfigLayout'
import type { ContextState, RowTone, Severity } from './kubeconfigLabels'

defineProps<{
  row: LayoutRow
  subtitle: string
  /** File number badge ("" hides it) and the file's label for its tooltip */
  fileBadge: string
  fileLabel: string
  severity?: Severity
  state?: ContextState
  current?: boolean
  /** The row's part in the selection and the hover */
  tone: RowTone
}>()

defineEmits<{
  /** additive: Cmd/Ctrl was held — the row joins or leaves the selection */
  select: [id: string, additive: boolean]
  /** The row hovered or focused; '' when focus leaves it */
  hover: [id: string]
}>()

const TONE_CLASSES: Record<ContextState['tone'], string> = {
  success: 'bg-status-success',
  danger: 'bg-status-error',
  neutral: 'bg-muted-foreground/40',
}

// Light touches only: a border for what the selection links, a fainter one
// for the hover's, half opacity for the rest.
const ROW_TONE_CLASSES: Record<RowTone, string> = {
  selected: 'border-primary bg-accent',
  related: 'border-primary/60',
  hovered: 'border-primary/30',
  dimmed: 'opacity-50',
  none: '',
}
</script>

<template>
  <div
    class="absolute inset-x-0 flex items-center py-1"
    :style="{ top: `${row.top}px`, height: `${row.height}px` }"
    :data-row-id="row.id"
  >
    <button
      type="button"
      class="flex h-full w-full min-w-0 items-center gap-2 rounded-md border px-2 text-left text-sm transition-opacity"
      :class="[
        row.missing ? 'border-dashed border-status-error/60 text-status-error' : 'bg-card hover:bg-muted/50',
        ROW_TONE_CLASSES[tone],
        row.shadowed && tone !== 'dimmed' ? 'opacity-60' : '',
      ]"
      :title="row.name"
      :data-testid="`kubeconfig-row-${row.id}`"
      @click="$emit('select', row.id, $event.metaKey || $event.ctrlKey)"
      @mouseenter="$emit('hover', row.id)"
      @focus="$emit('hover', row.id)"
      @blur="$emit('hover', '')"
    >
      <span
        v-if="state"
        class="size-2 shrink-0 rounded-full"
        :class="TONE_CLASSES[state.tone]"
        :title="state.label"
      />
      <span class="flex min-w-0 flex-1 flex-col">
        <span class="flex min-w-0 items-center gap-1">
          <Star v-if="current" class="size-3 shrink-0 fill-current text-status-warning" aria-label="Current context" />
          <span class="truncate font-medium" :class="{ 'line-through': row.shadowed }">{{ row.name }}</span>
        </span>
        <span class="truncate text-xs text-muted-foreground">{{ subtitle }}</span>
      </span>
      <AlertCircle v-if="severity === 'error'" class="size-4 shrink-0 text-status-error" aria-label="Error" />
      <AlertTriangle v-else-if="severity === 'warning'" class="size-4 shrink-0 text-status-warning" aria-label="Warning" />
      <span
        v-if="fileBadge"
        class="shrink-0 rounded bg-muted px-1 text-xs text-muted-foreground"
        :title="fileLabel"
      >{{ fileBadge }}</span>
    </button>
  </div>
</template>
