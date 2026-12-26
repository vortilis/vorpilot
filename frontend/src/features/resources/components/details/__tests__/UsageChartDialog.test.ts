/**
 * UsageChartDialog.test.ts — a chart of the usage panel shown large: opened by
 * a click and by Enter, the arrows and their ends, the window shared with the
 * page, what is said while there is no chart, and Escape closing it only.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import type { UsageHistoryRequest, UsageHistoryResponse } from '@/services/adapters/types-stats'
import { provideKeyboardManager } from '@/composables/keyboard/useKeyboardManager'
import type { UsageHistoryTarget } from '../../../composables/useUsageHistory'
import UsageHistoryPanel from '../UsageHistoryPanel.vue'

const getUsageHistory = vi.fn<(req: UsageHistoryRequest) => Promise<UsageHistoryResponse>>()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getUsageHistory }) }))

function answer(overrides: Partial<UsageHistoryResponse> = {}): UsageHistoryResponse {
  return {
    source: 'store', reason: '', startMs: Date.now() - 45_000, stepSeconds: 15, points: 3,
    series: [{ metric: 'cpu', values: [0.1, 0.2, 0.3] }, { metric: 'memory', values: [1e6, 2e6, 3e6] }],
    restartsAvailable: true, restarts: [{ atMs: Date.now() - 20_000, pod: 'web-0', container: 'app', oom: true }],
    requestsSource: 'current', current: { pods: 1, cpuRequests: 0.25, memoryRequests: 0 },
    partial: false, tooLarge: false, podsUnknown: false, ...overrides,
  }
}

const target = ref<UsageHistoryTarget>({ clusterId: 'c1', kind: 'Pod', namespace: 'prod', name: 'web-0' })
/** What the page under the dialog gets of the keys. */
const pageKeys = vi.fn()
const Page = defineComponent({
  setup() {
    provideKeyboardManager().registerLayer({
      id: 'page', priority: 10, enabled: true, handlers: new Map([['*', (event: KeyboardEvent) => { pageKeys(event.key); return false }]]),
    } as never)
    return () => h(UsageHistoryPanel, { target: target.value, kindLabel: 'pod' })
  },
})

let wrapper: VueWrapper
const dialog = () => document.querySelector<HTMLElement>('[data-testid="usage-chart-dialog"]')
const within = (id: string) => dialog()?.querySelector<HTMLElement>(`[data-testid="${id}"]`) ?? null
const title = () => dialog()?.querySelector('h2')?.textContent
async function open(key: string, event: 'click' | 'keydown' = 'click') {
  await wrapper.find(`[data-testid="usage-chart-${key}"] [data-testid="usage-chart-enlarge"]`).trigger(event, { key: 'Enter' })
  await flushPromises() // the dialog is moved to the body
}
async function press(key: string) {
  ;(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key, code: key, bubbles: true, cancelable: true }))
  await nextTick()
}

beforeEach(async () => {
  target.value = { clusterId: 'c1', kind: 'Pod', namespace: 'prod', name: 'web-0' }
  pageKeys.mockClear()
  getUsageHistory.mockReset().mockResolvedValue(answer())
  wrapper = mount(Page, { attachTo: document.body })
  await flushPromises()
})
afterEach(() => wrapper.unmount())

describe('UsageChartDialog', () => {
  test('a click shows the chart large, with whose it is, axes and a legend', async () => {
    expect(dialog()).toBeNull()
    await open('cpu')
    expect(title()).toBe('CPU · Pod web-0')
    expect(within('usage-chart-dialog-summary')?.textContent).toBe('now 300m · peak 300m')
    expect(within('chart-values')?.textContent).toContain('200m')
    expect(within('chart-legend')?.textContent).toMatch(/Used\s*Requests now\s*OOM kill and restart/)
  })

  test('Enter on a chart opens it', async () => {
    await open('memory', 'keydown')
    expect(title()).toBe('Memory · Pod web-0')
  })

  test('the arrows go through the charts and stop at the ends', async () => {
    await open('cpu')
    expect(within('usage-chart-previous')?.hasAttribute('disabled')).toBe(true)
    await press('ArrowLeft')
    expect(title()).toContain('CPU')
    await press('ArrowRight')
    expect(title()).toContain('Memory')
    expect(within('usage-chart-next')?.hasAttribute('disabled')).toBe(true)
    await press('ArrowRight')
    expect(title()).toContain('Memory')
    within('usage-chart-previous')?.click()
    await nextTick()
    expect(title()).toContain('CPU')
  })

  test('Escape closes the dialog and is not the page\'s', async () => {
    await open('cpu')
    expect(dialog()).not.toBeNull()
    await press('Escape')
    expect(dialog()).toBeNull()
    expect(pageKeys).not.toHaveBeenCalledWith('Escape')
  })

  test('another window: the page\'s too; the dialog waits, then says there is nothing', async () => {
    await open('memory')
    let resolve: (resp: UsageHistoryResponse) => void = () => {}
    getUsageHistory.mockReturnValue(new Promise(r => { resolve = r }))
    within('usage-window-7d')?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    await flushPromises()
    expect(getUsageHistory).toHaveBeenLastCalledWith(expect.objectContaining({ window: '7d' }), expect.anything())
    expect(within('usage-chart-dialog-message')?.textContent).toContain('Loading…')
    expect(title()).toBe('Memory · Pod web-0')

    resolve(answer({ series: [{ metric: 'cpu', values: [1, 1, 1] }] }))
    await flushPromises()
    expect(within('usage-chart-dialog-message')?.textContent).toContain('This chart has no data in this window.')
    await press('ArrowLeft') // the chart before the one that is gone
    expect(title()).toBe('CPU · Pod web-0')
  })

  test('a refused window is explained in the dialog as on the page', async () => {
    await open('cpu')
    getUsageHistory.mockResolvedValue(answer({ tooLarge: true, series: [] }))
    within('usage-window-24h')?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    await flushPromises()
    const said = within('usage-chart-dialog-message')?.textContent?.trim()
    expect(said).toContain('too heavy. Try a shorter window.')
    expect(wrapper.find('[data-testid="usage-history-too-large"]').text()).toBe(said)
  })

  test('the focus: on the dialog, back on the last chart after another window', async () => {
    await open('cpu')
    expect(document.activeElement?.getAttribute('role')).toBe('dialog')
    within('usage-chart-next')?.focus()
    await press('ArrowRight') // the last one: its button is disabled now
    expect(document.activeElement?.getAttribute('role')).toBe('dialog')
    within('usage-window-7d')?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    await flushPromises()
    await press('Escape')
    await new Promise(resolve => setTimeout(resolve, 5))
    expect(document.activeElement?.getAttribute('data-chart-id')).toBe('memory')
  })

  test('on a window\'s tab the arrows are the tabs\'; after a click they are the charts\'', async () => {
    await open('cpu')
    within('usage-window-1h')?.focus()
    await press('ArrowRight')
    await flushPromises()
    expect(getUsageHistory).toHaveBeenLastCalledWith(expect.objectContaining({ window: '6h' }), expect.anything())
    expect(title()).toContain('CPU')
    within('usage-window-6h')?.dispatchEvent(new Event('pointerup', { bubbles: true }))
    await press('ArrowRight')
    expect(title()).toContain('Memory')
    expect(pageKeys).not.toHaveBeenCalled()
  })

  test('a click on the cross closes it', async () => {
    await open('cpu')
    Array.from(dialog()!.parentElement!.querySelectorAll('button')).find(b => b.textContent?.includes('Close'))!.click()
    await flushPromises()
    expect(dialog()).toBeNull()
  })

  test('another object closes it', async () => {
    await open('cpu')
    expect(dialog()).not.toBeNull()
    target.value = { ...target.value, name: 'web-1' }
    await flushPromises()
    expect(dialog()).toBeNull()
  })
})
