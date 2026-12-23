/**
 * ReportPageHeader.test.ts - Unit tests for the shared report header component.
 *
 * Covers: title rendering, #icon / #actions slot rendering, empty-slot
 * tolerance, accessible back-button name, click → router.back when history
 * exists, click → router.replace(fallback) on direct-URL load, and the
 * late-binding contract for fallbackRoute (parent swaps the prop arrow
 * between renders → the newest arrow wins on the next click).
 *
 * Back-button selector is `button.back-btn` — the visible "Back" text inside
 * the shared <BackButton> primitive (components/ui/back-button/) serves as
 * the accessible name; no aria-label is set (would cause double-announcement).
 */
import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { h } from 'vue'
import ReportPageHeader from '../ReportPageHeader.vue'

const back = vi.fn()
const replace = vi.fn()

vi.mock('vue-router', () => ({
  useRouter: () => ({ back, replace }),
}))

type SlotsArg = Parameters<typeof mount<typeof ReportPageHeader>>[1] extends infer P
  ? P extends { slots?: infer S }
    ? S
    : never
  : never

function makeWrapper(opts: { slots?: SlotsArg } = {}) {
  return mount(ReportPageHeader, {
    props: {
      title: 'Port Forwards',
      fallbackRoute: () => '/c/prod',
    },
    slots: opts.slots,
  })
}

describe('ReportPageHeader', () => {
  it('renders the title prop', () => {
    const wrapper = makeWrapper()
    expect(wrapper.find('h1').text()).toBe('Port Forwards')
  })

  it('renders the optional subtitle (e.g. cluster context) after the title', () => {
    const wrapper = mount(ReportPageHeader, {
      props: { title: 'Cluster Dashboard', subtitle: 'prod-cluster', fallbackRoute: () => '/c/prod' },
    })
    expect(wrapper.text()).toContain('prod-cluster')
  })

  it('omits the subtitle element when the prop is absent', () => {
    const wrapper = makeWrapper()
    expect(wrapper.find('span.text-muted-foreground').exists()).toBe(false)
  })

  it('re-reads fallbackRoute on every click (late-binding contract)', async () => {
    // Locks in the design decision documented in the prop JSDoc:
    // the component wraps `props.fallbackRoute` in `() => props.fallbackRoute()`
    // so if the parent passes a different arrow on re-render, the latest
    // value is used. Pin this contract here so a future refactor that
    // captures the prop at setup-time doesn't silently regress direct-URL nav.
    Object.defineProperty(window.history, 'length', { configurable: true, value: 1 })
    replace.mockClear()
    const first = vi.fn(() => '/c/old')
    const wrapper = mount(ReportPageHeader, {
      props: { title: 'X', fallbackRoute: first },
    })
    await wrapper.find('button.back-btn').trigger('click')
    expect(replace).toHaveBeenLastCalledWith('/c/old')

    // Swap the prop reference; expect the NEW arrow to win.
    const second = vi.fn(() => '/c/new')
    await wrapper.setProps({ fallbackRoute: second })
    await wrapper.find('button.back-btn').trigger('click')
    expect(replace).toHaveBeenLastCalledWith('/c/new')
  })

  it('renders the #icon slot when provided', () => {
    const wrapper = makeWrapper({
      slots: {
        icon: () => h('span', { class: 'test-icon' }, 'I'),
      },
    })
    expect(wrapper.find('.test-icon').exists()).toBe(true)
  })

  it('renders the #actions slot when provided', () => {
    const wrapper = makeWrapper({
      slots: {
        actions: () => h('button', { class: 'test-action' }, 'Refresh'),
      },
    })
    expect(wrapper.find('.test-action').exists()).toBe(true)
  })

  it('renders without crashing when slots are omitted', () => {
    const wrapper = makeWrapper()
    expect(wrapper.find('h1').exists()).toBe(true)
  })

  it('renders the BackButton with visible "Back" text and [Esc] hint', () => {
    // Locks in the agreed-on visual contract: ← Back [Esc].
    // Counter-precedent: pre-fix the component used an icon-only <Button>,
    // which was rejected during manual smoke as "just one arrow and nothing else" — too
    // sparse for routed-view affordance discoverability.
    const wrapper = makeWrapper()
    const button = wrapper.find('button.back-btn')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('Back')
    expect(button.find('kbd.kbd').text()).toBe('Esc')
  })

  it('back button click invokes router.back() when history exists', async () => {
    Object.defineProperty(window.history, 'length', { configurable: true, value: 3 })
    back.mockClear()
    const wrapper = makeWrapper()
    await wrapper.find('button.back-btn').trigger('click')
    expect(back).toHaveBeenCalledOnce()
  })

  it('back button click invokes router.replace(fallback) when no history', async () => {
    Object.defineProperty(window.history, 'length', { configurable: true, value: 1 })
    replace.mockClear()
    const wrapper = makeWrapper()
    await wrapper.find('button.back-btn').trigger('click')
    expect(replace).toHaveBeenCalledWith('/c/prod')
  })
})
