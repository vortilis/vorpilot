/**
 * LargeChart.test.ts — the axes and the legend agree with what the Sparkline
 * draws; the readout and the reference lines of both sizes.
 */
import { afterEach, describe, expect, test } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { coreTicks } from '@/features/resources/lib/usageHistory'
import LargeChart from '../LargeChart.vue'
import Sparkline from '../Sparkline.vue'
import type { SparklineMarker, SparklineReference } from '../sparklineGeometry'

const START = new Date(2027, 0, 5, 10, 0).getTime()
const STEP = 30_000

let wrapper: VueWrapper
afterEach(() => wrapper.unmount())

function show(values: (number | null)[], references: SparklineReference[] = [], markers: SparklineMarker[] = []) {
  wrapper = mount(LargeChart, {
    props: {
      chart: { values, format: String, ticks: coreTicks, color: 'red', references, markers },
      startMs: START, stepMs: STEP, label: 'CPU', usedLabel: 'Used',
    },
  })
}
const style = (selector: string, property: 'bottom' | 'left') =>
  wrapper.findAll<HTMLElement>(selector).map(e => parseFloat(e.element.style[property]))
const legend = () => wrapper.findAll('[data-testid="chart-legend"] li').map(li => li.text())

describe('LargeChart', () => {
  test('a value\'s grid line is where its bar ends', () => {
    show([1, 2])
    const viewBox = wrapper.find('svg.sparkline-svg').attributes('viewBox')!.split(' ').map(Number)
    const bars = [...wrapper.find('.sparkline-bars').attributes('d')!.matchAll(/M[\d.]+ ([\d.]+)/g)].map(m => Number(m[1]))
    const heights = bars.map(y => 100 * (1 - y / viewBox[3]))
    const lines = style('[data-testid="chart-grid"]', 'bottom') // 0, 0.5, 1, 1.5, 2 cores
    expect(lines[2]).toBeCloseTo(heights[0], 1)
    expect(lines[4]).toBeCloseTo(heights[1], 1)
    expect(lines[0]).toBe(0)
  })

  test('a time is under the middle of its point', () => {
    show(Array(120).fill(1))
    // 10:00 is the first point, 10:30 the 61st.
    const at = style('[data-testid="chart-times"] span', 'left')
    expect(at[0]).toBeCloseTo(100 * 0.5 / 120, 1)
    expect(at).toContainEqual(expect.closeTo(100 * 60.5 / 120, 1))
  })

  test('nothing used is still an axis', () => {
    show([0, 0])
    expect(wrapper.find('[data-testid="chart-values"]').text()).toContain('0')
  })

  test('the legend names only what is drawn', () => {
    const requests: SparklineReference = { label: 'Requests', tone: 'request', value: 2 }
    show([null, null], [requests], [{ atMs: START - 3_600_000, label: 'old', oom: true }])
    expect(legend()).toEqual(['Requests'])
    wrapper.unmount()
    show([1, 1], [requests], [{ atMs: START, label: 'now', oom: true }])
    expect(legend()).toEqual(['Used', 'Requests', 'OOM kill and restart'])
  })

  test('points that are not whole are paler, and the legend says what they are', () => {
    const chart = { values: [1, 1], format: String, ticks: coreTicks, color: 'red', references: [], markers: [], paleLabel: 'Not whole' }
    const mountWith = (paleAt: number[]) => {
      wrapper = mount(LargeChart, {
        props: { chart: { ...chart, paleAt }, startMs: START, stepMs: STEP, label: 'Cost', usedLabel: 'Cost' },
      })
    }
    mountWith([1])
    expect(wrapper.find('[data-testid="sparkline-pale"]').exists()).toBe(true)
    expect(legend()).toEqual(['Cost', 'Not whole'])
    wrapper.unmount()
    mountWith([])
    expect(wrapper.find('[data-testid="sparkline-pale"]').exists()).toBe(false)
    expect(legend()).toEqual(['Cost'])
  })
})

describe('Sparkline', () => {
  async function readout(readoutAtCursor: boolean, clientX: number) {
    wrapper = mount(Sparkline, {
      props: {
        values: [1, 1, 1, 1], startMs: START, stepMs: STEP, format: String, label: 'CPU', readoutAtCursor,
        references: [{ label: 'Limits', tone: 'limit', value: 2 }],
      },
    })
    const svg = wrapper.find('svg')
    svg.element.getBoundingClientRect = () => ({ left: 0, width: 400 }) as DOMRect
    svg.element.dispatchEvent(Object.assign(new Event('pointermove'), { clientX }))
    await wrapper.vm.$nextTick()
    return wrapper.find<HTMLElement>('.sparkline-readout').element.style
  }

  test('a small one has the readout in the far corner', async () => {
    expect((await readout(false, 50)).right).toBe('4px')
    wrapper.unmount()
    expect((await readout(false, 350)).left).toBe('4px')
  })

  test('a large one beside the pointer, on the side with room', async () => {
    expect((await readout(true, 50)).left).toContain('12.5%')
    wrapper.unmount()
    expect((await readout(true, 350)).right).toContain('12.5%')
  })

  test('a limit is a dashed line in the error color', async () => {
    await readout(false, 50)
    const line = wrapper.find<SVGElement>('.sparkline-ref').attributes('style')
    expect(line).toContain('var(--color-status-error)')
    expect(line).toContain('4 3')
  })
})
