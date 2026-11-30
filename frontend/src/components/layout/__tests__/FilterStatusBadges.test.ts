/**
 * FilterStatusBadges.test.ts — Unit coverage for the filter status badges.
 *
 * Covers per-badge presence/active/tooltip behaviour. Critical regression:
 *   - FLD ignores tracker-managed keys (mirrors FilterBar.visibleFieldFilters)
 *
 * Mock style mirrors StatusBar.test.ts: factory-with-getters over module-scope
 * refs. Vitest hoists vi.mock factories; the refs are evaluated lazily on
 * first store-method call.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import FilterStatusBadges from '@/components/layout/FilterStatusBadges.vue'

// --------------------------------------------------------------------------
// Mock state — mutate before each `mount()` to drive scenarios
// --------------------------------------------------------------------------
const mockRouteQuery = ref<Record<string, string>>({})
const mockFilterText = ref('')
const mockHasFilter = ref(false)
const mockNamespace = ref<string | null>(null)
const mockLabelFilters = ref<Array<{ key: string; value?: string; type: string }>>([])
const mockLabelSelector = ref('')
const mockFieldFilters = ref<Array<{ key: string; value: string; type: string }>>([])
const mockManagedKeys = ref(new Set<string>())
const mockFieldSelector = ref('')

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: mockRouteQuery.value }),
}))

vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({
    get text() { return mockFilterText.value },
    get hasFilter() { return mockHasFilter.value },
  }),
}))

vi.mock('@/stores/labelFilterStore', () => ({
  useLabelFilterStore: () => ({
    get filters() { return mockLabelFilters.value },
    get hasFilters() { return mockLabelFilters.value.length > 0 },
    get labelSelector() { return mockLabelSelector.value },
  }),
}))

vi.mock('@/stores/fieldFilterStore', () => ({
  useFieldFilterStore: () => ({
    get filters() { return mockFieldFilters.value },
    get managedKeys() { return mockManagedKeys.value },
    get fieldSelector() { return mockFieldSelector.value },
  }),
}))

vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({
    get namespace() { return mockNamespace.value },
    get isAllNamespaces() { return mockNamespace.value === null },
  }),
}))

const stubs = {
  Tooltip: { template: '<div class="tt"><slot /></div>' },
  TooltipTrigger: { template: '<div class="tt-trigger"><slot /></div>', props: ['asChild'] },
  TooltipContent: { template: '<div class="tt-content"><slot /></div>', props: ['side', 'sideOffset'] },
}

function reset(): void {
  mockRouteQuery.value = {}
  mockFilterText.value = ''
  mockHasFilter.value = false
  mockNamespace.value = null
  mockLabelFilters.value = []
  mockLabelSelector.value = ''
  mockFieldFilters.value = []
  mockManagedKeys.value = new Set()
  mockFieldSelector.value = ''
}

beforeEach(reset)

// --------------------------------------------------------------------------
// DD
// --------------------------------------------------------------------------
describe('FilterStatusBadges — DD (drilldown)', () => {
  test('dim when no drilldownFrom in URL', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    // Dim slot rendered (not removed); not wrapped in Tooltip.
    expect(wrapper.text()).toContain('DD')
    expect(wrapper.find('[data-testid="filter-status-badges"] .tt').exists()).toBe(false)
  })

  test('active with capitalized type/name tooltip', () => {
    mockRouteQuery.value = { drilldownFrom: 'deployments/api' }
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const tt = wrapper.find('.tt-content')
    expect(tt.exists()).toBe(true)
    expect(tt.text()).toBe('Deployments/api')
  })
})

// --------------------------------------------------------------------------
// G
// --------------------------------------------------------------------------
describe('FilterStatusBadges — G (global text filter)', () => {
  test('dim slot when filterStore.hasFilter is false', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const letters = wrapper.findAll('span').map(s => s.text().trim()).filter(Boolean)
    expect(letters).toContain('G')
    expect(letters).toContain('DD')
    expect(letters).toContain('NS')
  })

  test('shows G with filterStore.text tooltip when active', () => {
    mockHasFilter.value = true
    mockFilterText.value = 'nginx'
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    expect(wrapper.text()).toContain('G')
    const tooltipContents = wrapper.findAll('.tt-content')
    expect(tooltipContents.some(c => c.text() === 'nginx')).toBe(true)
  })
})

// --------------------------------------------------------------------------
// NS
// --------------------------------------------------------------------------
describe('FilterStatusBadges — NS (namespace)', () => {
  test('dim when isAllNamespaces (namespace === null)', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    expect(wrapper.text()).toContain('NS')
    // No tooltip wrapper around NS in dim state.
  })

  test('active with namespace name tooltip when namespace selected', () => {
    mockNamespace.value = 'kube-system'
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const tts = wrapper.findAll('.tt-content')
    expect(tts.some(c => c.text() === 'kube-system')).toBe(true)
  })
})

// --------------------------------------------------------------------------
// LB
// --------------------------------------------------------------------------
describe('FilterStatusBadges — LB (label filter)', () => {
  test('dim when no label filters', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    expect(wrapper.text()).toContain('LB')
  })

  test('active with labelSelector tooltip when filters present', () => {
    mockLabelFilters.value = [{ key: 'app', value: 'nginx', type: 'equals' }]
    mockLabelSelector.value = 'app=nginx'
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const tts = wrapper.findAll('.tt-content')
    expect(tts.some(c => c.text() === 'app=nginx')).toBe(true)
  })
})

// --------------------------------------------------------------------------
// FLD — the headline regression case is the managed-keys-only edge
// --------------------------------------------------------------------------
describe('FilterStatusBadges — FLD (field filter)', () => {
  test('dim when no field filters', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    expect(wrapper.text()).toContain('FLD')
  })

  test('active with fieldSelector tooltip when visible field filters present', () => {
    mockFieldFilters.value = [{ key: 'status.phase', value: 'Running', type: 'equals' }]
    mockFieldSelector.value = 'status.phase=Running'
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const tts = wrapper.findAll('.tt-content')
    expect(tts.some(c => c.text() === 'status.phase=Running')).toBe(true)
  })

  test('FLD ignores tracker-managed keys (managed-keys-only state shows dim FLD)', () => {
    // Simulate <DeploymentRsTracker> registering owner-reference keys.
    mockManagedKeys.value = new Set([
      'metadata.ownerReferences[].name',
      'metadata.ownerReferences[].kind',
    ])
    mockFieldFilters.value = [
      { key: 'metadata.ownerReferences[].name', value: 'api-abc123', type: 'equals' },
      { key: 'metadata.ownerReferences[].kind', value: 'ReplicaSet', type: 'equals' },
    ]
    // Even though filters.length > 0, visibleFieldFilters is empty -> FLD must be dim.
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    // The FLD slot is in dim form (no tooltip wrapper around its span).
    // With no DD/G/NS/LB active either, total active = 0.
    expect(wrapper.findAll('.tt').length).toBe(0)
    expect(wrapper.text()).toContain('FLD')
  })
})

// --------------------------------------------------------------------------
// Composite
// --------------------------------------------------------------------------
describe('FilterStatusBadges — composite', () => {
  test('all-inactive baseline: 5 dim slots, no tooltips', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    expect(wrapper.findAll('.tt').length).toBe(0)
    const letters = wrapper.findAll('span').map(s => s.text().trim()).filter(Boolean)
    expect(letters).toEqual(['DD', 'G', 'NS', 'LB', 'FLD']) // exactly 5, in order
  })
})

// --------------------------------------------------------------------------
// Accessibility
// --------------------------------------------------------------------------
describe('FilterStatusBadges — accessibility', () => {
  test('container has role=status + aria-live=polite + aria-label', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const container = wrapper.find('[data-testid="filter-status-badges"]')
    expect(container.attributes('role')).toBe('status')
    expect(container.attributes('aria-live')).toBe('polite')
    expect(container.attributes('aria-label')).toBe('Active filters')
  })

  test('inactive badges are aria-hidden', () => {
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    // All-inactive baseline: 5 dim spans, all aria-hidden=true.
    const dimSpans = wrapper.findAll('span[aria-hidden="true"]')
    expect(dimSpans.length).toBe(5)
    const letters = dimSpans.map(s => s.text().trim())
    expect(letters).toEqual(['DD', 'G', 'NS', 'LB', 'FLD'])
  })

  test('active DD badge has aria-label with drilldown payload', () => {
    mockRouteQuery.value = { drilldownFrom: 'deployments/api' }
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    // DD active span lives inside the trigger; it should carry an aria-label.
    const labelled = wrapper.findAll('span[aria-label]')
    expect(labelled.some(s => s.attributes('aria-label') === 'Drilldown: Deployments/api')).toBe(true)
  })

  test('active G badge has aria-label with filter text', () => {
    mockHasFilter.value = true
    mockFilterText.value = 'nginx'
    const wrapper = mount(FilterStatusBadges, { global: { stubs } })
    const labelled = wrapper.findAll('span[aria-label]')
    expect(labelled.some(s => s.attributes('aria-label') === 'Text filter: nginx')).toBe(true)
  })
})
