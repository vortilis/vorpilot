<!--
  AlertsPanel - Grouped Warning events + pending/crashloop pods.

  Shows event groups sorted: Critical first, then Warning, by lastTimestamp.
  Each group expandable to show affected resources.
  Pending pods section at bottom (from podSummary, not events).
  Empty state: "All clear" in green.
  Time filter dropdown: 15m / 30m / 45m / No limit (default: 30m).
-->
<script setup lang="ts">
import { ref, computed } from 'vue'
import { CheckCircle, AlertCircle, AlertTriangle, ChevronDown, ChevronRight } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from '@/components/ui/dropdown-menu'
import { Checkbox } from '@/components/ui/checkbox'
import { countAlertSeverity } from '../../lib/ringMath'
import type { EventGroup, PodInfo } from '../../lib/healthTypes'

interface Props {
  eventGroups: EventGroup[]
  pendingPods: PodInfo[]
  crashLoopingPods: PodInfo[]
  sinceMinutes: number | null
  hideStale: boolean
}

const props = defineProps<Props>()
const emit = defineEmits<{
  'update:sinceMinutes': [value: number | null]
  'update:hideStale': [value: boolean]
}>()

const TIME_OPTIONS = [
  { value: '15', label: '15m' },
  { value: '30', label: '30m' },
  { value: '45', label: '45m' },
  { value: '', label: 'All time' },
] as const

const selectedLabel = computed(() =>
  TIME_OPTIONS.find(o => o.value === (props.sinceMinutes?.toString() ?? ''))?.label ?? '30m'
)

function selectTime(value: string) {
  emit('update:sinceMinutes', value ? Number(value) : null)
}

const expandedGroups = ref(new Set<string>())

function toggleGroup(reason: string) {
  if (expandedGroups.value.has(reason)) {
    expandedGroups.value.delete(reason)
  } else {
    expandedGroups.value.add(reason)
  }
  expandedGroups.value = new Set(expandedGroups.value)
}

const hasIssues = computed(() =>
  props.eventGroups.length > 0 || props.pendingPods.length > 0 || props.crashLoopingPods.length > 0
)

// Two-segment severity bar (resources+extras). Counting logic lives in ringMath.
const severity = computed(() =>
  countAlertSeverity(props.eventGroups, props.crashLoopingPods, props.pendingPods),
)
const critFrac = computed(() => {
  const t = severity.value.crit + severity.value.warn
  return t > 0 ? (severity.value.crit / t) * 100 : 0
})
</script>

<template>
  <div class="bg-card border border-border rounded-sm flex flex-col h-full overflow-hidden">
    <!-- Header -->
    <div class="flex items-center gap-2 px-4 py-3 border-b border-border shrink-0">
      <span class="text-sm font-medium">Alerts</span>

      <!-- Two-segment severity bar (crit / warn) + caption -->
      <template v-if="severity.crit + severity.warn > 0">
        <div class="flex h-[7px] w-[120px] overflow-hidden rounded-full bg-muted">
          <div class="h-full" :style="{ width: `${critFrac}%`, backgroundColor: 'var(--status-error)' }" />
          <div class="h-full flex-1" :style="{ backgroundColor: 'var(--status-warning)' }" />
        </div>
        <span class="text-xs text-muted-foreground">
          {{ severity.crit }} crit · {{ severity.warn }} warn
        </span>
      </template>

      <label class="flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer select-none">
        <Checkbox
          :model-value="hideStale"
          class="size-3.5"
          @update:model-value="emit('update:hideStale', !!$event)"
        />
        Recent
      </label>
      <span class="flex-1" />
      <span class="text-xs text-muted-foreground">Last</span>
      <DropdownMenu>
        <DropdownMenuTrigger
          class="text-xs text-muted-foreground hover:text-foreground px-1.5 py-0.5 rounded-xs hover:bg-muted transition-colors"
        >
          {{ selectedLabel }} ▾
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" class="min-w-[80px]">
          <DropdownMenuItem
            v-for="opt in TIME_OPTIONS"
            :key="opt.value"
            class="text-xs py-1"
            :class="(props.sinceMinutes?.toString() ?? '') === opt.value ? 'bg-accent text-accent-foreground' : ''"
            @click="selectTime(opt.value)"
          >
            {{ opt.label }}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>

    <!-- Empty state -->
    <div v-if="!hasIssues" class="flex items-center gap-2 px-4 py-6 text-status-success">
      <CheckCircle class="size-4 shrink-0" />
      <span class="text-sm">All clear</span>
    </div>

    <!-- Content -->
    <div v-else class="flex-1 overflow-y-auto p-4 flex flex-col gap-2">
      <!-- Event groups -->
      <div
        v-for="group in eventGroups"
        :key="group.reason"
        class="border border-border rounded-xs overflow-hidden shrink-0"
      >
        <button
          class="w-full flex items-center gap-2 px-3 py-2 hover:bg-muted/50 text-left"
          @click="toggleGroup(group.reason)"
        >
          <AlertCircle
            v-if="group.severity === 'critical'"
            class="size-3.5 text-status-error shrink-0"
          />
          <AlertTriangle v-else class="size-3.5 text-status-warning shrink-0" />
          <span class="text-sm font-medium flex-1">{{ group.reason }}</span>
          <span class="text-xs text-primary">{{ group.affectedResources.length }} {{ group.affectedResources.length === 1 ? 'resource' : 'resources' }}</span>
          <ChevronDown v-if="expandedGroups.has(group.reason)" class="size-3.5 text-muted-foreground" />
          <ChevronRight v-else class="size-3.5 text-muted-foreground" />
        </button>

        <div v-if="expandedGroups.has(group.reason)" class="border-t border-border bg-muted/20">
          <div
            v-for="resRef in group.affectedResources"
            :key="`${resRef.namespace}/${resRef.name}`"
            class="px-4 py-1.5 text-xs"
          >
            <span class="text-foreground">{{ resRef.namespace ? `${resRef.namespace}/` : '' }}{{ resRef.name }}</span>
            <span class="text-status-warning"> ×{{ resRef.count }}</span>
          </div>
        </div>
      </div>

      <!-- CrashLooping pods section -->
      <div v-if="crashLoopingPods.length > 0" class="mt-2 shrink-0">
        <span class="text-xs text-muted-foreground uppercase tracking-wide">CrashLooping Pods</span>
        <div
          v-for="pod in crashLoopingPods"
          :key="`crash-${pod.namespace}/${pod.name}`"
          class="text-xs text-foreground py-1"
        >
          {{ pod.namespace }}/{{ pod.name }}
          <span class="text-status-error"> — {{ pod.restartCount }} restarts</span>
        </div>
      </div>

      <!-- Pending pods section -->
      <div v-if="pendingPods.length > 0" class="mt-2 shrink-0">
        <span class="text-xs text-muted-foreground uppercase tracking-wide">Pending Pods</span>
        <div
          v-for="pod in pendingPods"
          :key="`${pod.namespace}/${pod.name}`"
          class="text-xs text-foreground py-1"
        >
          {{ pod.namespace }}/{{ pod.name }}
          <span v-if="pod.reason" class="text-muted-foreground"> — {{ pod.reason }}</span>
        </div>
      </div>
    </div>
  </div>
</template>
