/**
 * KindItemsTable.test.ts — render-state matrix for the detail pane.
 *
 * Migrated from KindGroupBlock.test.ts (the toggle/legend cases do NOT re-home —
 * the rail owns the error dot and there is no expand toggle in master-detail).
 * Re-homed cases: loading / initial-error+Retry / table+static-age / inline-error
 * banner / row router-link, PLUS the NEW empty-state case (the rail can select a
 * Kind that resolves to zero items, which KindGroupBlock's parent filtered out).
 */
import { describe, it, expect, beforeAll, afterAll, beforeEach, afterEach, vi } from 'vitest'
import { mount, config } from '@vue/test-utils'

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return { ...actual, useRoute: () => ({ params: { cluster: 'test-cluster', name: 'default' } }) }
})

import KindItemsTable from '../KindItemsTable.vue'
import type { KindGroup } from '@/composables/useNamespaceAllResources'

const RouterLinkStub = {
  name: 'RouterLink',
  props: ['to'],
  template: '<a :href="\'#\'" class="router-link-stub"><slot /></a>',
}
const PRIOR_STUBS = { ...config.global.stubs }
beforeAll(() => {
  config.global.stubs = { ...PRIOR_STUBS, RouterLink: RouterLinkStub }
})
afterAll(() => {
  config.global.stubs = PRIOR_STUBS
})

const FIXED_NOW = new Date('2026-04-20T00:01:00Z').getTime()
beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(FIXED_NOW)
})
afterEach(() => {
  vi.useRealTimers()
})

function sel(over: Partial<KindGroup> & Pick<KindGroup, 'kindKey' | 'kind'>): KindGroup {
  return { group: '', items: [], loading: false, error: null, ...over }
}

describe('KindItemsTable', () => {
  it('renders loading state for selected kind', () => {
    const w = mount(KindItemsTable, {
      props: { selected: sel({ kindKey: 's', kind: 'Service', loading: true }) },
    })
    expect(w.text()).toContain('Loading')
  })

  it('renders error state with red error indicator + Retry, emits refresh on Retry', async () => {
    const w = mount(KindItemsTable, {
      props: { selected: sel({ kindKey: 's', kind: 'Service', error: 'boom' }) },
    })
    expect(w.find('.text-status-error').exists()).toBe(true)
    await w.find('button').trigger('click')
    expect(w.emitted('refresh')).toBeTruthy()
  })

  it('renders items table with static age via formatAge', () => {
    const selected = sel({
      kindKey: 's',
      kind: 'Service',
      items: [{ name: 'nginx', creationTimestamp: '2026-04-19T00:00:00Z' }],
    })
    const w = mount(KindItemsTable, { props: { selected } })
    expect(w.find('table.detail-table').exists()).toBe(true)
    expect(w.text()).toContain('1d') // FIXED_NOW − creation = ~1 day, static
  })

  it('renders empty state when selected group has zero items', () => {
    const w = mount(KindItemsTable, {
      props: { selected: sel({ kindKey: 's', kind: 'Service' }) },
    })
    expect(w.text()).toMatch(/No Service resources/i)
  })

  // Augmented (coverage): null selection → placeholder; inline-error banner over
  // still-visible prior items (distinct from the no-items error branch above).
  it('renders the placeholder when nothing is selected', () => {
    const w = mount(KindItemsTable, { props: { selected: null } })
    expect(w.text()).toMatch(/select a kind/i)
    expect(w.find('table.detail-table').exists()).toBe(false)
  })

  it('renders an inline error banner above prior items and emits refresh on Retry', async () => {
    const w = mount(KindItemsTable, {
      props: {
        selected: sel({
          kindKey: 's',
          kind: 'Service',
          error: 'transient list error',
          items: [{ name: 'nginx', creationTimestamp: '2026-04-19T00:00:00Z' }],
        }),
      },
    })
    // The table (prior content) stays visible while the inline banner shows.
    expect(w.find('table.detail-table').exists()).toBe(true)
    expect(w.text()).toContain('transient list error')
    await w.find('button').trigger('click')
    expect(w.emitted('refresh')).toBeTruthy()
  })

  it('row router-link targets resource-detail with kindKey + ?ns=', () => {
    const selected = sel({
      kindKey: 'cert-manager.io.certificates',
      kind: 'Certificate',
      items: [{ name: 'tls', creationTimestamp: undefined }],
    })
    const w = mount(KindItemsTable, { props: { selected } })
    const link = w.findComponent(RouterLinkStub)
    expect(link.props('to')).toMatchObject({
      name: 'resource-detail',
      params: { resourceType: 'cert-manager.io.certificates', name: 'tls' },
      query: { ns: 'default' },
    })
  })
})
