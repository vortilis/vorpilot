/**
 * NamespaceAllResourcesView.integration.test.ts — click → detail → back flow.
 *
 * Exercises the preserved-state contract:
 *  - Click row → router.push (NOT replace) → history stack has the click-nav step.
 *  - router.back() → lands back on resource-all-resources (mirrors the Esc
 *    keyboard layer in the view, which calls router.back()).
 *  - View re-mounts on back; useNamespaceAllResources reconciles blocks.
 *
 * Does NOT test DOM-level scroll/expansion preservation — out of scope
 * (true preservation across unmount/remount requires a parent-level
 * keep-alive cache or Pinia-backed UI state).
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises, config } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import { setActivePinia, createPinia } from 'pinia'

// Stub scoutClient: listResources returns one seeded item per request.
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    listResources: vi.fn(async () => ({
      items: [
        { metadata: { name: 'nginx', creationTimestamp: '2026-04-19T00:00:00Z' } },
      ],
    })),
  }),
}))

// Stub discoveryStore: seed two namespaced listable kinds (one core, one CRD).
// The master-detail rail regroups by kindMeta.FAMILY_ORDER, so:
//  - 'Service' → network family (index 1) → first rail item / default selection;
//  - 'Certificate' (cert-manager.io CRD) → unmapped → Other family (index 6) → last.
// The click case targets the Certificate rail item explicitly.
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    isReady: true,
    resourceList: [
      { group: '', kind: 'Service', name: 'services', namespaced: true, verbs: ['list', 'watch'] },
      { group: 'cert-manager.io', kind: 'Certificate', name: 'certificates', namespaced: true, verbs: ['list', 'watch'] },
    ],
  }),
  buildResourceKey: (g: string, n: string) => g ? `${g}.${n}` : n,
}))

// Stub usePinAction: the real composable pulls in pinnedViewsStore / contextStore /
// filterStore / resourceViewConfig — far more than this test cares about.
// We supply the minimum shape the view template reads.
vi.mock('@/composables/usePinAction', () => ({
  usePinAction: () => ({
    isPinnable: { value: false },
    isCurrentViewPinned: { value: false },
    isPinDisabled: { value: false },
    pinTooltip: { value: '' },
    togglePin: () => {},
  }),
}))

// Stub keyboard manager: the view calls registerLayer/unregisterLayer; no-ops
// are fine for this integration test (we drive navigation via router directly,
// not via the Esc keyboard shortcut).
vi.mock('@/composables/keyboard', () => ({
  useKeyboardManager: () => ({
    registerLayer: () => {},
    unregisterLayer: () => {},
  }),
}))

// Import after mocks.
import NamespaceAllResourcesView from '@/features/resources/views/NamespaceAllResourcesView.vue'

// Stub for resource-detail route component — minimal placeholder.
const ResourceDetailStub = { template: '<div class="resource-detail-stub">detail</div>' }

/**
 * Shared test harness: creates a fresh router + mounts the view at
 * /c/test-cluster/namespaces/default/all-resources. Returned router is
 * exclusive to each test invocation (no cross-test state leakage).
 */
async function mountWithRouter(query: Record<string, string> = {}) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/c/:cluster/:resourceType/:name/all-resources',
        name: 'resource-all-resources',
        component: NamespaceAllResourcesView,
      },
      {
        path: '/c/:cluster/:resourceType/:name',
        name: 'resource-detail',
        component: ResourceDetailStub,
      },
    ],
  })

  await router.push({
    name: 'resource-all-resources',
    params: { cluster: 'test-cluster', resourceType: 'namespaces', name: 'default' },
    query,
  })
  await router.isReady()

  const wrapper = mount(NamespaceAllResourcesView, {
    global: { plugins: [router] },
  })
  await flushPromises()

  return { router, wrapper }
}

describe('NamespaceAllResourcesView — click → back integration', () => {
  const PRIOR_STUBS = { ...config.global.stubs }

  beforeEach(() => {
    setActivePinia(createPinia())
    // Ensure no cross-file stub leak.
    config.global.stubs = PRIOR_STUBS
  })

  test('select kind in rail → row routes to resource-detail with kindKey + ?ns=', async () => {
    const { router, wrapper } = await mountWithRouter()

    // Select the Certificate kind in the rail (replaces the old kind-toggle expand).
    // The regression pins the CRD's dotted kindKey, so target Certificate
    // explicitly by name — it is NOT first in FAMILY_ORDER (Service/network is).
    const items = wrapper.findAll('.rail-item')
    expect(items.length).toBeGreaterThan(0)
    const certItem = items.find(i => i.find('.rail-item-name').text() === 'Certificate')
    expect(certItem).toBeTruthy()
    await certItem!.trigger('click')
    await flushPromises()

    const link = wrapper.find('a') // <router-link> renders <a>
    expect(link.exists()).toBe(true)
    await link.trigger('click')
    await flushPromises()

    expect(router.currentRoute.value.name).toBe('resource-detail')
    // Kept verbatim:
    expect(router.currentRoute.value.params.resourceType).toBe('cert-manager.io.certificates')
    expect(router.currentRoute.value.params.name).toBe('nginx')
    expect(router.currentRoute.value.query.ns).toBe('default')
  })

  test('after click, router.back() returns to resource-all-resources', async () => {
    const { router, wrapper } = await mountWithRouter()
    await wrapper.findAll('.rail-item')[0].trigger('click')
    await flushPromises()
    await wrapper.find('a').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('resource-detail')

    router.back()
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('resource-all-resources')
    expect(router.currentRoute.value.params.name).toBe('default')
  })

  test('?kind= deep-link selects the matching kind on mount', async () => {
    // Deep-link a non-default kind (Certificate is last in FAMILY_ORDER, so this
    // proves the query override beats the first-in-family default). The query is
    // already correct, so resolveSelectedKind must NOT rewrite it (no-write-when-
    // equal).
    const { router, wrapper } = await mountWithRouter({ kind: 'cert-manager.io.certificates' })

    // The Certificate kind's row table renders the seeded 'nginx' item.
    const link = wrapper.find('a')
    expect(link.exists()).toBe(true)
    await link.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.params.resourceType).toBe('cert-manager.io.certificates')
  })

  test('invalid/absent ?kind= defaults to first kind in family order', async () => {
    // No ?kind= → selection falls back to the first family-ordered kind (Service,
    // network) and the URL is replaced once to that key.
    const { router, wrapper } = await mountWithRouter()
    await flushPromises()
    expect(router.currentRoute.value.query.kind).toBe('services')

    const certItem = wrapper.findAll('.rail-item').find(
      i => i.find('.rail-item-name').text() === 'Certificate',
    )
    expect(certItem).toBeTruthy()
  })

  // Augmented (coverage): totals-pill derivation + the header action buttons that
  // exercise the view's goToDetail() and refreshContent() handlers.
  test('totals pill derives "<items> resources · <kinds> kinds" from groups', async () => {
    const { wrapper } = await mountWithRouter()
    await flushPromises()
    const pill = wrapper.find('.totals-pill')
    expect(pill.exists()).toBe(true)
    // Two seeded kinds (Service, Certificate); each lists one 'nginx' item → 2 items.
    expect(pill.text()).toBe('2 resources · 2 kinds')
  })

  test('Details button navigates to the namespace resource-detail page', async () => {
    const { router, wrapper } = await mountWithRouter()
    await flushPromises()
    const detailsBtn = wrapper.find('button[title="Details"]')
    expect(detailsBtn.exists()).toBe(true)
    await detailsBtn.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('resource-detail')
    // Namespace is cluster-scoped: name IS the namespace, no ?ns= query.
    expect(router.currentRoute.value.params.name).toBe('default')
    expect(router.currentRoute.value.params.resourceType).toBe('namespaces')
    expect(router.currentRoute.value.query.ns).toBeUndefined()
  })

  test('selecting a kind mirrors it into ?kind= without leaving the view', async () => {
    const { router, wrapper } = await mountWithRouter()
    await flushPromises()
    // Default selection is services; pick the Certificate rail item.
    const certItem = wrapper.findAll('.rail-item').find(
      i => i.find('.rail-item-name').text() === 'Certificate',
    )
    await certItem!.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('resource-all-resources')
    expect(router.currentRoute.value.query.kind).toBe('cert-manager.io.certificates')
  })

  test('Refresh button stays on the view (no navigation)', async () => {
    const { router, wrapper } = await mountWithRouter()
    await flushPromises()
    const refreshBtn = wrapper.find('button[title="Refresh"]')
    expect(refreshBtn.exists()).toBe(true)
    await refreshBtn.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('resource-all-resources')
  })
})
