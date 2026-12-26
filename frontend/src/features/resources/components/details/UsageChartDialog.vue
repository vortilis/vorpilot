<!--
  UsageChartDialog — one chart of a page over almost the whole window, with
  axes and a legend; the arrows go through the page's other charts. One per
  panel, mounted while a chart is open: it takes the panel's charts and the id of
  the open one, so it is refreshed with the page and shares its window (1h … 7d).

  While another window loads, or when it has no data, the dialog stays and says
  so: the user can go back to the window they came from.
-->
<template>
  <Dialog :open="true" @update:open="emit('close')">
    <DialogContent
      ref="dialogRef"
      class="h-[90vh] w-[94vw] max-w-none outline-hidden"
      @open-auto-focus="focusDialog"
    >
      <div ref="body" class="flex min-h-0 flex-col gap-3" data-testid="usage-chart-dialog">
        <DialogHeader class="border-b border-border pb-3 pr-8">
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
            <DialogTitle class="min-w-0 text-base font-medium" aria-live="polite">{{ title }}</DialogTitle>
            <span class="min-w-0 text-xs text-muted-foreground" data-testid="usage-chart-dialog-summary">{{ current?.summary }}</span>
            <span v-if="stale" class="ml-auto text-xs text-muted-foreground">Not refreshed — retrying</span>
            <!-- Picked with the pointer, a window leaves the arrows to the charts; on a focused tab they move over the windows. -->
            <UsageWindowSwitch v-model="window" :class="!stale && 'ml-auto'" @pointerup="focusDialog" />
          </div>
          <DialogDescription class="sr-only">Usage over the last {{ window }}. The left and right arrows show the other charts.</DialogDescription>
        </DialogHeader>

        <div class="flex min-h-0 flex-1 items-stretch gap-2">
          <Button
            variant="ghost" size="icon" class="self-center" aria-label="Previous chart" data-testid="usage-chart-previous"
            :disabled="!target('previous')" @click="go('previous')"
          ><ChevronLeft class="size-5" /></Button>
          <LargeChart
            v-if="current"
            class="min-w-0 flex-1"
            :chart="current.chart"
            :start-ms="startMs"
            :step-ms="stepMs"
            :shade-until-ms="shadeUntilMs"
            :shade-label="shadeLabel"
            :label="`${title} over the last ${window}`"
            :used-label="current.chart.barsLabel ?? 'Used'"
          />
          <p v-else class="flex flex-1 items-center justify-center text-sm text-muted-foreground" data-testid="usage-chart-dialog-message">
            {{ charts.length > 0 ? 'This chart has no data in this window.' : message }}
          </p>
          <Button
            variant="ghost" size="icon" class="self-center" aria-label="Next chart" data-testid="usage-chart-next"
            :disabled="!target('next')" @click="go('next')"
          ><ChevronRight class="size-5" /></Button>
        </div>
      </div>
    </DialogContent>
  </Dialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import LargeChart from '@/components/charts/LargeChart.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import type { UsageWindow } from '@/services/adapters/types-stats'
import type { EnlargedChart } from '../../lib/usageHistory'
import UsageWindowSwitch from './UsageWindowSwitch.vue'

const props = defineProps<{
  /** The page's charts in its order; empty while there are none to show. */
  charts: EnlargedChart[]
  /** Why there are none. */
  message: string
  /** The last refresh failed: what is shown is older than it should be. */
  stale: boolean
  startMs: number
  stepMs: number
  shadeUntilMs?: number
  shadeLabel?: string
}>()
const emit = defineEmits<{ close: [] }>()
const openId = defineModel<string>('openId', { required: true })
const window = defineModel<UsageWindow>('window', { required: true })

const index = computed(() => props.charts.findIndex(c => c.id === openId.value))
const current = computed(() => props.charts[index.value])

/** The open chart when it was last there: its title and place while it is not. */
const last = shallowRef({ title: '', index: 0 })
watch([current, index], ([chart, at]) => {
  if (chart) last.value = { title: `${chart.chart.title} · ${chart.subject}`, index: at }
}, { immediate: true })
const title = computed(() => last.value.title)

function target(direction: 'previous' | 'next'): EnlargedChart | undefined {
  // Where a chart is gone, the one after it has its place — if so many are left.
  const at = current.value ? index.value : Math.min(last.value.index, props.charts.length)
  if (direction === 'previous') return props.charts[at - 1]
  return props.charts[current.value ? at + 1 : at]
}

async function go(direction: 'previous' | 'next') {
  const chart = target(direction)
  if (!chart) return
  openId.value = chart.id
  await nextTick()
  // At the end its button is disabled, and a disabled button loses the focus to the page.
  if (!target(direction)) focusDialog()
}

const { dialogRef } = useDialogKeyboard({
  open: true,
  onCancel: () => emit('close'),
  onConfirm: () => {},
  onArrow: go,
  enterOnFocusedButton: 'click',
})

const body = ref<HTMLElement | null>(null)

/** The dialog itself, not one of its buttons: the arrows then go through the charts. */
function focusDialog(event?: Event) {
  event?.preventDefault()
  body.value?.closest<HTMLElement>('[role="dialog"]')?.focus()
}
</script>
