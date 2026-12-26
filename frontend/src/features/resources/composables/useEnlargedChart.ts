/**
 * useEnlargedChart — which of a panel's charts is open in UsageChartDialog.
 *
 * It closes with what the charts belong to (gone) and when the page leaves the
 * screen, so it never comes back by itself. Closed by the user, it leaves the
 * focus on the chart that was open last: the arrows may have gone far from the
 * one it was opened from, and another window has made the page's charts anew.
 */
import { nextTick, onDeactivated, ref, watch, type Ref } from 'vue'

export function useEnlargedChart(page: Ref<HTMLElement | null>, gone: () => boolean) {
  /** The id of the open chart (UsageChart's chartId), null when there is none. */
  const enlarged = ref<string | null>(null)

  watch(gone, (isGone) => { if (isGone) enlarged.value = null })
  onDeactivated(() => { enlarged.value = null })

  async function close() {
    const id = enlarged.value
    enlarged.value = null
    await nextTick()
    // After the dialog's own return of the focus, which it puts off as well.
    setTimeout(() => {
      const charts = page.value?.querySelectorAll<HTMLElement>('[data-chart-id]') ?? []
      Array.from(charts).find(chart => chart.dataset.chartId === id)?.focus()
    })
  }

  return { enlarged, close }
}
