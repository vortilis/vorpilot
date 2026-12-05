/**
 * ClusterSwitcher.test.ts — component coverage.
 *
 * Covers:
 *  - onClusterItemClick routes an UNHEALTHY cluster through
 *    probeAndSwitch (not a direct selectCluster).
 *  - Post-await cluster-existence guard — a cluster removed
 *    mid-probe does NOT navigate after the probe resolves true.
 *  - UNHEALTHY-retry tooltip copy renders, and probeError shadows it
 *    (ordering).
 *  - The "Recheck all clusters" footer button invokes forceRevalidate
 *    and is disabled while isForceRevalidating.
 *  - The skipped-clusters badge and its tooltip, whose copy
 *    differs by transport — cloud (no `window.go`) never mentions the
 *    Wails-only "Recheck all".
 *  - A remote cluster — display name, sort, neutral
 *    "Unknown" chip, kept by "Hide unavailable", selected without a probe.
 *  - Desktop, kubeconfig files that do not load: the reason in place of "No
 *    clusters found." with no cluster, above the list (its clusters from
 *    before) with some; nothing said while the files load.
 *
 * Harness note: ClusterSwitcher.vue composes shadcn Popover/Command/Tooltip
 * (Radix portals) + the sidebar provider, none of which mount cleanly under
 * jsdom. We stub those primitives to thin slot-rendering shells so the
 * cluster rows, tooltip content, and footer buttons render inline into the
 * wrapper. The clustersStore is the real Pinia store with spied methods —
 * the component-store contract is what we exercise.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { enableAutoUnmount, mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory, type Router } from 'vue-router'
import type { ClusterInfo } from '@/services/adapters/types'

// Each test's switcher goes with it: a shared composable (the kubeconfig
// problem) lives while any user is mounted, and would keep an earlier test's store.
enableAutoUnmount(afterEach)

// --- Mock the scout client so the store constructs without a real adapter ---
const mockClient = {
  probeCluster: vi.fn<(id: string) => Promise<void>>(),
  listClusters: vi.fn().mockResolvedValue([]),
  watchClusters: vi.fn(() => () => {}),
  forceRevalidateClusters: vi.fn().mockResolvedValue(undefined),
}
vi.mock('@/services/scoutClient', () => ({
  isWailsMode: true,
  useScoutClient: () => mockClient,
}))
// Desktop's answer to why the kubeconfig lists no cluster ('' = it loads).
const KubeconfigLoadProblem = vi.fn<() => Promise<string>>().mockResolvedValue('')
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  KubeconfigLoadProblem: () => KubeconfigLoadProblem(),
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

// --- Thin slot-rendering stubs for the shadcn primitives ---
// Defined via vi.hoisted so the factories below (hoisted to top) can see them.
const { makeSlotStub, makeCommandItemStub, makeButtonStub } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const vue = require('vue')
  const makeSlotStub = () => vue.defineComponent({
    name: 'SlotStub',
    setup(_: unknown, { slots }: { slots: Record<string, () => unknown> }) {
      return () => vue.h('div', slots.default ? slots.default() : [])
    },
  })
  // CommandItem must surface its @select handler — we trigger it by clicking.
  const makeCommandItemStub = () => vue.defineComponent({
    name: 'CommandItemStub',
    props: { value: { type: String, default: '' } },
    emits: ['select'],
    setup(props: { value: string }, { slots, emit }: { slots: Record<string, () => unknown>, emit: (e: string) => void }) {
      return () => vue.h(
        'div',
        { 'data-context': props.value, onClick: () => emit('select') },
        slots.default ? slots.default() : [],
      )
    },
  })
  const makeButtonStub = () => vue.defineComponent({
    name: 'ButtonStub',
    props: { disabled: { type: Boolean, default: false }, title: { type: String, default: '' } },
    emits: ['click'],
    setup(props: { disabled: boolean, title: string }, { slots, attrs, emit }: { slots: Record<string, () => unknown>, attrs: Record<string, unknown>, emit: (e: string, ...a: unknown[]) => void }) {
      return () => vue.h(
        'button',
        { ...attrs, title: props.title, disabled: props.disabled || undefined, onClick: (e: Event) => emit('click', e) },
        slots.default ? slots.default() : [],
      )
    },
  })
  return { makeSlotStub, makeCommandItemStub, makeButtonStub }
})

vi.mock('@/components/ui/popover', () => ({
  Popover: makeSlotStub(),
  PopoverContent: makeSlotStub(),
  PopoverTrigger: makeSlotStub(),
}))
vi.mock('@/components/ui/tooltip', () => ({
  Tooltip: makeSlotStub(),
  TooltipContent: makeSlotStub(),
  TooltipTrigger: makeSlotStub(),
}))
vi.mock('@/components/ui/command', () => ({
  Command: makeSlotStub(),
  CommandEmpty: makeSlotStub(),
  CommandGroup: makeSlotStub(),
  CommandInput: makeSlotStub(),
  CommandItem: makeCommandItemStub(),
  CommandList: makeSlotStub(),
}))
vi.mock('@/components/ui/sidebar', () => ({
  SidebarMenu: makeSlotStub(),
  SidebarMenuItem: makeSlotStub(),
  SidebarMenuButton: makeSlotStub(),
  useSidebar: () => ({ isMobile: { value: false } }),
}))
vi.mock('@/components/ui/button', () => ({ Button: makeButtonStub() }))

import { defineComponent, nextTick } from 'vue'
import ClusterSwitcher from '@/components/layout/ClusterSwitcher.vue'
import { installExtension, resetExtension } from '@/extensions/registry'
import { useExtension } from '@/test/extension'
import { useClustersStore } from '@/stores/clustersStore'
import { useSettingsStore } from '@/stores/settingsStore'

function mk(context: string, status: ClusterInfo['status'], errorMessage = ''): ClusterInfo {
  return { name: context, server: `https://${context}:6443`, context, status, errorMessage }
}

const HEALTHY = mk('prod', 'CLUSTER_STATUS_HEALTHY')
const UNHEALTHY = mk('broken', 'CLUSTER_STATUS_UNHEALTHY', 'kubeconfig: connection refused')
const UNKNOWN = mk('fresh', 'CLUSTER_STATUS_UNKNOWN')
const UNVERIFIED = mk('locked', 'CLUSTER_STATUS_UNVERIFIED')

function makeRouter(): Router {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/c/:cluster/:resourceType?', component: { template: '<div />' } },
    ],
  })
}

// The component destructures probeAndSwitch / retryNow from the store inside
// setup(), so any spy MUST be installed BEFORE mount to be captured by the
// local binding. `beforeMount` runs after the store exists but before mount.
async function mountSwitcher(
  initial: ClusterInfo[],
  beforeMount?: (store: ReturnType<typeof useClustersStore>) => void,
): Promise<{ wrapper: VueWrapper, store: ReturnType<typeof useClustersStore>, router: Router }> {
  setActivePinia(createPinia())
  const store = useClustersStore()
  store.clusters = [...initial]
  beforeMount?.(store)
  const router = makeRouter()
  await router.push('/')
  await router.isReady()
  const wrapper = mount(ClusterSwitcher, { global: { plugins: [router] } })
  return { wrapper, store, router }
}

describe('ClusterSwitcher — UNHEALTHY probe routing', () => {
  let probeSpy: ReturnType<typeof vi.fn>

  beforeEach(() => {
    vi.clearAllMocks()
    // Wails-mode gate for the Recheck-all button reads `'go' in window`.
    ;(window as unknown as { go?: object }).go = {}
  })

  it('onClusterItemClick on UNHEALTHY cluster invokes probeAndSwitch', async () => {
    const { wrapper } = await mountSwitcher([UNHEALTHY], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true) as unknown as ReturnType<typeof vi.fn>
    })

    const row = wrapper.find(`[data-context="${UNHEALTHY.context}"]`)
    expect(row.exists()).toBe(true)
    await row.trigger('click')
    await Promise.resolve()

    expect(probeSpy).toHaveBeenCalledWith(UNHEALTHY.context)
  })

  it('post-await cluster-existence guard', async () => {
    let resolveOnce: ((v: boolean) => void) | undefined
    const { wrapper, store, router } = await mountSwitcher([UNHEALTHY], (s) => {
      vi.spyOn(s, 'probeAndSwitch').mockImplementation(
        () => new Promise<boolean>(r => { resolveOnce = r }),
      )
    })
    const pushSpy = vi.spyOn(router, 'push')

    const row = wrapper.find(`[data-context="${UNHEALTHY.context}"]`)
    await row.trigger('click')

    // While the probe is in flight, remove the cluster from the store.
    store.clusters = []

    // Probe resolves true (succeeded) — the existence guard MUST still
    // prevent navigation because the cluster no longer exists.
    resolveOnce?.(true)
    await Promise.resolve()
    await Promise.resolve()

    expect(pushSpy).not.toHaveBeenCalled()
  })

  it('tooltip: UNHEALTHY-retry shows below probeError + unverified', async () => {
    // Sub-case 1: UNHEALTHY only, no probeError → new tooltip body shows.
    const { wrapper: w1 } = await mountSwitcher([UNHEALTHY])
    expect(w1.html()).toContain('Cluster unhealthy')

    // Sub-case 2: UNHEALTHY + probeError set → probeError tooltip wins.
    const { wrapper: w2, store: s2 } = await mountSwitcher([UNHEALTHY])
    s2.probeErrors = new Map([[UNHEALTHY.context, 'plugin: token refresh failed']])
    await w2.vm.$nextTick()
    expect(w2.html()).toContain('Sign-in failed')
    expect(w2.html()).toContain('plugin: token refresh failed')
    // UNHEALTHY copy MUST be shadowed when probeError wins.
    expect(w2.html()).not.toContain('Cluster unhealthy:')
  })
})

describe('ClusterSwitcher — Recheck-all button', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  it("'Recheck all' button invokes clustersStore.forceRevalidate", async () => {
    // The template calls clustersStore.forceRevalidate() directly (not a
    // destructured binding), so spying after mount is fine here.
    const { wrapper, store } = await mountSwitcher([HEALTHY])
    const fvSpy = vi.spyOn(store, 'forceRevalidate').mockImplementation(() => {})

    const recheck = wrapper.find('[title="Recheck all clusters"]')
    expect(recheck.exists()).toBe(true)
    await recheck.trigger('click')

    expect(fvSpy).toHaveBeenCalledTimes(1)

    // Disabled state respects isForceRevalidating.
    store.isForceRevalidating = true
    await wrapper.vm.$nextTick()
    const recheck2 = wrapper.find('[title="Recheck all clusters"]')
    expect(recheck2.attributes('disabled')).toBeDefined()
  })
})

describe('ClusterSwitcher — skipped-clusters badge', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  // Matched by the title attribute rather than by body text: the template's
  // explanatory comment also contains the phrase "not checked", and Vue keeps
  // template comments in the dev build these tests run against.
  const BADGE = '[title*="not checked in the last validation pass"]'

  it('stays silent while scout skips nothing', async () => {
    const { wrapper } = await mountSwitcher([HEALTHY])

    // The healthy state is the common one: no badge at all, and the cluster
    // counter reads exactly as it did before the badge existed.
    expect(wrapper.find(BADGE).exists()).toBe(false)
    expect(wrapper.html()).toContain('cluster(s)')
  })

  it('renders the count and its explanation once a pass skips clusters', async () => {
    const { wrapper, store } = await mountSwitcher([HEALTHY])

    store.lastPassSkipped = 9
    await wrapper.vm.$nextTick()

    const badge = wrapper.find(BADGE)
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('9')
    expect(badge.text()).toContain('not checked')
    // The tooltip has to say what to DO — the badge alone cannot. On Desktop
    // that is "Recheck all": a FORCED pass, which scout never skips.
    expect(badge.attributes('title')).toContain('9 clusters were')
    expect(badge.attributes('title')).toContain('Recheck all')
    // Pinned whole: the copy is split by transport, and the Desktop half
    // must come out of that byte-for-byte unchanged.
    expect(badge.attributes('title')).toBe(
      '9 clusters were not checked in the last validation pass. Sign in again, then hit "Recheck all".',
    )
  })

  it('says "cluster was" for a single skipped cluster', async () => {
    const { wrapper, store } = await mountSwitcher([HEALTHY])

    store.lastPassSkipped = 1
    await wrapper.vm.$nextTick()

    expect(wrapper.find(BADGE).attributes('title')).toContain('1 cluster was')
  })

  it('is independent of the progress row — it outlives the pass', async () => {
    const { wrapper, store } = await mountSwitcher([HEALTHY])

    // A finished pass leaves validationPassActive false; the badge must not be
    // wired to that flag, or it would vanish the moment the pass ends.
    store.lastPassSkipped = 9
    store.validationPassActive = false
    store.validationProgress = null
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).not.toContain('Checking clusters')
    expect(wrapper.find(BADGE).exists()).toBe(true)
  })
})

describe('ClusterSwitcher — skipped-clusters badge in cloud', () => {
  // gRPC-Web transport: no `window.go`. isWailsMode is read in setup(), so the
  // property must be gone BEFORE mount; restored afterwards so the Wails-mode
  // describes around this one keep the state their beforeEach assumes.
  let savedGo: unknown
  let hadGo = false

  beforeEach(() => {
    vi.clearAllMocks()
    const w = window as unknown as { go?: unknown }
    hadGo = 'go' in w
    savedGo = w.go
    delete w.go
  })

  afterEach(() => {
    const w = window as unknown as { go?: unknown }
    if (hadGo) w.go = savedGo
    else delete w.go
  })

  const BADGE = '[title*="not checked in the last validation pass"]'

  it('does not point at "Recheck all", which cloud hides', async () => {
    const { wrapper, store } = await mountSwitcher([HEALTHY])

    store.lastPassSkipped = 9
    await wrapper.vm.$nextTick()

    // Precondition: the button the Desktop copy refers to is really absent here.
    expect(wrapper.find('[title="Recheck all clusters"]').exists()).toBe(false)

    const title = wrapper.find(BADGE).attributes('title')
    expect(title).toContain('9 clusters were')
    expect(title).toContain('not checked in the last validation pass')
    expect(title).toContain('Click a cluster')
    expect(title).not.toContain('Recheck all')
    expect(title).toBe(
      '9 clusters were not checked in the last validation pass. Click a cluster to sign in again; the next pass will include it.',
    )
  })

  it('says "cluster was" for a single skipped cluster', async () => {
    const { wrapper, store } = await mountSwitcher([HEALTHY])

    store.lastPassSkipped = 1
    await wrapper.vm.$nextTick()

    const title = wrapper.find(BADGE).attributes('title')
    expect(title).toContain('1 cluster was')
    expect(title).not.toContain('Recheck all')
  })
})

describe('ClusterSwitcher — a kubeconfig that does not load (Desktop)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  it('says why the list is empty instead of "No clusters found."', async () => {
    KubeconfigLoadProblem.mockResolvedValueOnce('/u/.kube/a.yaml: user "dev" is defined more than once in this file')
    const { wrapper } = await mountSwitcher([], (store) => { store.status = 'live' })
    await flushPromises()
    const line = wrapper.find('[data-testid="cluster-switcher-kubeconfig-problem"]')
    expect(line.text()).toContain('The kubeconfig does not load.')
    expect(line.text()).toContain('user "dev" is defined more than once')
    expect(line.text()).not.toContain('from before the change')
    expect(wrapper.text()).not.toContain('No clusters found.')
  })

  it('says above the clusters listed that they are from before the files broke', async () => {
    KubeconfigLoadProblem.mockResolvedValueOnce('/u/.kube/a.yaml: not valid YAML at line 3')
    const { wrapper } = await mountSwitcher([HEALTHY], (store) => { store.status = 'live' })
    await flushPromises()
    const line = wrapper.find('[data-testid="cluster-switcher-kubeconfig-problem"]')
    expect(line.text()).toContain('The kubeconfig does not load.')
    expect(line.text()).toContain('not valid YAML at line 3')
    expect(line.text()).toContain('The clusters listed are from before the change.')
    expect(wrapper.find(`[data-context="${HEALTHY.context}"]`).exists()).toBe(true)
  })

  it('says nothing while the files load', async () => {
    const { wrapper } = await mountSwitcher([HEALTHY], (store) => { store.status = 'live' })
    await flushPromises()
    expect(wrapper.find('[data-testid="cluster-switcher-kubeconfig-problem"]').exists()).toBe(false)
  })
})

describe('ClusterSwitcher — invert routing', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // Wails-mode gate for the Recheck-all button reads `'go' in window`.
    ;(window as unknown as { go?: object }).go = {}
  })

  it('UNKNOWN-click routes through probeAndSwitch (not selectCluster)', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper } = await mountSwitcher([UNKNOWN], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    await wrapper.find(`[data-context="${UNKNOWN.context}"]`).trigger('click')
    await Promise.resolve()
    // The inverted gate falls UNKNOWN through to probeAndSwitch — the dead-end
    // is closed. A direct push happens only AFTER a successful probe.
    expect(probeSpy).toHaveBeenCalledWith(UNKNOWN.context)
  })

  it('HEALTHY-click switches directly without probing', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper } = await mountSwitcher([HEALTHY], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    await wrapper.find(`[data-context="${HEALTHY.context}"]`).trigger('click')
    await Promise.resolve()
    expect(probeSpy).not.toHaveBeenCalled()
  })

  it('UNHEALTHY and UNVERIFIED clicks still route through probeAndSwitch', async () => {
    for (const c of [UNHEALTHY, UNVERIFIED]) {
      let probeSpy: ReturnType<typeof vi.spyOn> | undefined
      const { wrapper } = await mountSwitcher([c], (store) => {
        probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
      })
      await wrapper.find(`[data-context="${c.context}"]`).trigger('click')
      await Promise.resolve()
      expect(probeSpy).toHaveBeenCalledWith(c.context)
    }
  })

  it('bare UNKNOWN chip renders the generic-non-HEALTHY tooltip copy', async () => {
    const { wrapper } = await mountSwitcher([UNKNOWN])
    expect(wrapper.html()).toContain('Not yet verified — click to connect')
  })

  // --- Augmented coverage ---

  it('UNKNOWN click → successful probe → navigates (post-await success tail)', async () => {
    // The two baseline routing tests only assert WHICH path fires (probe vs
    // direct). This closes the loop: after probeAndSwitch resolves true and the
    // cluster still exists with the route unchanged, the inverted gate must
    // complete the switch (selectCluster → router.push). Covers the post-await
    // success branch (onClusterItemClick :141-151) the spy-only tests skip.
    const { wrapper, router } = await mountSwitcher([UNKNOWN], (store) => {
      vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    const pushSpy = vi.spyOn(router, 'push')

    await wrapper.find(`[data-context="${UNKNOWN.context}"]`).trigger('click')
    // Two microtask flushes: one for the awaited probe, one for the post-await body.
    await Promise.resolve()
    await Promise.resolve()

    // selectCluster builds the path via buildClusterPath (carries the current
    // resourceType when present), so assert the cluster-prefix rather than an
    // exact literal — the load-bearing fact is that navigation fired at all.
    expect(pushSpy).toHaveBeenCalledTimes(1)
    expect(pushSpy.mock.calls[0][0]).toMatch(new RegExp(`^/c/${UNKNOWN.context}(/|$)`))
  })

  it('UNKNOWN click → failed probe → does NOT navigate (dead-end stays closed but no false switch)', async () => {
    // Inverse of the success tail: a probe that resolves false (auth failed /
    // superseded) must NOT push. Guards the `if (!shouldSwitch) return` branch
    // (onClusterItemClick :142) so a failed UNKNOWN probe doesn't silently
    // navigate to a cluster that never connected.
    const { wrapper, router } = await mountSwitcher([UNKNOWN], (store) => {
      vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(false)
    })
    const pushSpy = vi.spyOn(router, 'push')

    await wrapper.find(`[data-context="${UNKNOWN.context}"]`).trigger('click')
    await Promise.resolve()
    await Promise.resolve()

    expect(pushSpy).not.toHaveBeenCalled()
  })

  it('non-HEALTHY cluster WITH an errorMessage renders the detailed branch, NOT the generic UNKNOWN copy', async () => {
    // Branch-ordering guard: the new "Not yet verified" branch is gated
    // `!isHealthy && !getClusterError(errorMessage)`. A non-HEALTHY cluster that
    // DOES carry a recognised errorMessage must fall through to the detailed
    // errorMessage branch, not be swallowed by the new generic one.
    // UNHEALTHY carries 'connection refused', which getClusterError maps to a
    // detailed shortMessage/solution.
    const { wrapper } = await mountSwitcher([UNHEALTHY])
    // The UNHEALTHY-retry branch precedes the generic one, so its copy shows;
    // the generic UNKNOWN copy must NOT leak onto a cluster with a real error.
    expect(wrapper.html()).not.toContain('Not yet verified — click to connect')
    expect(wrapper.html()).toContain('Cluster unhealthy')
  })
})

describe('ClusterSwitcher — breathing indicator (scope cap)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  it('breathing class lands on a probeError red-dot', async () => {
    // The breathing class rides the existing probeError-gated dot
    // overlay. Class application — not visual
    // cadence (that is manual:visual) — is the unit-assertable condition.
    const { wrapper, store } = await mountSwitcher([UNKNOWN])
    store.probeErrors = new Map([[UNKNOWN.context, 'exec plugin timed out']])
    await wrapper.vm.$nextTick()

    const dot = wrapper.find('span.animate-cluster-breathe')
    expect(dot.exists()).toBe(true)
    // Scope guard: it is the destructive red-dot overlay, aria-hidden.
    expect(dot.classes()).toContain('bg-destructive')
    expect(dot.attributes('aria-hidden')).toBe('true')
  })

  it('a fresh UNKNOWN (no probeError) does NOT breathe (no garland of indicators)', async () => {
    // The dot span is `v-if="!isProbing && getProbeError"`, so a bare UNKNOWN
    // with no probeError must render no breathing dot at all — this is the
    // structural scope cap that keeps the indicator from becoming a garland.
    const { wrapper } = await mountSwitcher([UNKNOWN])
    expect(wrapper.find('span.animate-cluster-breathe').exists()).toBe(false)
  })
})

describe('ClusterSwitcher — remote cluster', () => {
  const REMOTE_CTX = 'remote-0b6c1f5e-8a3d-4a52-9d2e-6f1e2c3b4a5d'
  const REMOTE: ClusterInfo = {
    name: 'spoke', server: '', context: REMOTE_CTX, id: REMOTE_CTX,
    provider: 'CLUSTER_PROVIDER_REMOTE', phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_UNKNOWN',
  }

  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  // settingsStore persists "Hide unavailable" to localStorage; do not let the
  // filter test leak it into the next store instance.
  afterEach(() => {
    localStorage.removeItem('vorp-settings')
  })

  function remoteRow(wrapper: VueWrapper) {
    return wrapper.find(`[data-context="${REMOTE_CTX}"]`)
  }

  it('shows the display name; the item value stays the context', async () => {
    const { wrapper } = await mountSwitcher([REMOTE])
    const row = remoteRow(wrapper)
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('spoke')
    expect(row.text()).not.toContain(REMOTE_CTX)
  })

  it('sorts by display name, not by its key', async () => {
    const zed = mk('zed', 'CLUSTER_STATUS_HEALTHY')
    const alpha = mk('alpha', 'CLUSTER_STATUS_HEALTHY')
    const { wrapper } = await mountSwitcher([zed, REMOTE, alpha])
    const order = wrapper.findAll('[data-context]').map(r => r.attributes('data-context'))
    expect(order).toEqual(['alpha', REMOTE_CTX, 'zed'])
  })

  it('renders a neutral "Unknown" chip, not the destructive one', async () => {
    const { wrapper } = await mountSwitcher([REMOTE])
    const row = remoteRow(wrapper)
    const chip = row.find('[data-testid="cluster-status-unknown"]')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toBe('Unknown')
    // Matched on class attributes: the template comments (kept in the dev build)
    // mention "destructive" too.
    const classes = row.findAll('[class]').flatMap(e => e.classes())
    expect(classes.filter(c => c.includes('destructive'))).toEqual([])
    expect(classes).toContain('border-muted-foreground/40')
    expect(wrapper.html()).toContain('Status unknown')
    expect(wrapper.html()).not.toContain('Not yet verified — click to connect')
  })

  it('a direct UNKNOWN cluster keeps the destructive chip and no "Unknown" badge', async () => {
    const { wrapper } = await mountSwitcher([UNKNOWN])
    const row = wrapper.find(`[data-context="${UNKNOWN.context}"]`)
    expect(row.find('[data-testid="cluster-status-unknown"]').exists()).toBe(false)
    expect(row.html()).toContain('border-destructive/50')
  })

  it('is not hidden by "Hide unavailable" and not counted as unavailable', async () => {
    const { wrapper } = await mountSwitcher([REMOTE, UNHEALTHY], () => {
      useSettingsStore().hideUnavailableClusters = true
    })
    expect(remoteRow(wrapper).exists()).toBe(true)
    expect(wrapper.find(`[data-context="${UNHEALTHY.context}"]`).exists()).toBe(false)
    expect(wrapper.text()).toContain('Hide unavailable (1)')
  })

  // Tunnel health from the hub.
  it('a DEGRADED remote cluster: amber chip with its reason, still available, no retry copy', async () => {
    const degraded: ClusterInfo = {
      ...REMOTE, status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
      errorMessage: 'no tunnel is connected to the gateway',
    }
    const { wrapper } = await mountSwitcher([degraded, UNHEALTHY], () => {
      useSettingsStore().hideUnavailableClusters = true
    })
    const row = remoteRow(wrapper)
    expect(row.exists()).toBe(true)
    const line = row.find('[data-testid="cluster-status-remote-health"]')
    expect(line.text()).toBe('Degraded · connection unavailable')
    const classes = row.findAll('[class]').flatMap(e => e.classes())
    expect(classes).toContain('border-amber-500/50')
    expect(classes.filter(c => c.includes('destructive'))).toEqual([])
    expect(wrapper.html()).toContain('no tunnel is connected to the gateway')
    expect(wrapper.html()).not.toContain('Click to retry')
  })

  it('an UNHEALTHY remote cluster: destructive chip with its reason, hidden by "Hide unavailable"', async () => {
    const unhealthyRemote: ClusterInfo = {
      ...REMOTE, status: 'CLUSTER_STATUS_UNHEALTHY', reason: 'CLUSTER_STATUS_REASON_ACCESS_REVOKED',
    }
    const { wrapper } = await mountSwitcher([unhealthyRemote])
    const line = remoteRow(wrapper).find('[data-testid="cluster-status-remote-health"]')
    expect(line.text()).toBe('Unhealthy · access revoked')
    expect(remoteRow(wrapper).html()).toContain('border-destructive/50')
    expect(wrapper.html()).not.toContain('Click to retry')

    const filtered = await mountSwitcher([unhealthyRemote], () => {
      useSettingsStore().hideUnavailableClusters = true
    })
    expect(remoteRow(filtered.wrapper).exists()).toBe(false)
  })

  // A partial loss of gateway replicas still serves, so the row stays
  // green and the count replaces the version line.
  it('a HEALTHY remote cluster missing some gateway replicas: muted count, no warning tone', async () => {
    const partial: ClusterInfo = {
      ...REMOTE, status: 'CLUSTER_STATUS_HEALTHY', version: 'v1.31.2', tunnelReplicas: { expected: 3, connected: 2 },
    }
    const { wrapper } = await mountSwitcher([partial])
    const row = remoteRow(wrapper)
    const note = row.find('[data-testid="cluster-status-remote-replicas"]')
    expect(note.text()).toBe('2/3 replicas')
    expect(note.classes()).toContain('text-muted-foreground')
    expect(row.text()).not.toContain('v1.31.2')
    const classes = row.findAll('[class]').flatMap(e => e.classes())
    expect(classes.filter(c => c.includes('destructive') || c.includes('amber'))).toEqual([])
    expect(wrapper.html()).toContain('Healthy · 2/3 replicas')
    expect(wrapper.html()).toContain('The connection is missing on some server replicas')
  })

  it('a HEALTHY remote cluster on every replica keeps its version line', async () => {
    const whole: ClusterInfo = { ...REMOTE, status: 'CLUSTER_STATUS_HEALTHY', version: 'v1.31.2' }
    const { wrapper } = await mountSwitcher([whole])
    expect(remoteRow(wrapper).find('[data-testid="cluster-status-remote-replicas"]').exists()).toBe(false)
    expect(remoteRow(wrapper).text()).toContain('v1.31.2')
  })

  it('selecting it navigates by context straight away, without a probe', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper, router } = await mountSwitcher([REMOTE], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    const pushSpy = vi.spyOn(router, 'push')
    await remoteRow(wrapper).trigger('click')
    await Promise.resolve()
    expect(probeSpy).not.toHaveBeenCalled()
    expect(pushSpy).toHaveBeenCalledTimes(1)
    expect(pushSpy.mock.calls[0][0]).toMatch(new RegExp(`^/c/${REMOTE_CTX}(/|$)`))
  })

  it('the trigger shows the display name of the current remote cluster', async () => {
    const { wrapper, router } = await mountSwitcher([REMOTE])
    await router.push(`/c/${REMOTE_CTX}`)
    await router.isReady()
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.font-semibold').text()).toBe('spoke')
  })

  // Audit A1.1: scout reports no version for a remote cluster, and the version
  // fallback used to read "No cluster selected" under the selected cluster.
  const SUBTITLE = '[data-testid="cluster-switcher-subtitle"]'

  it('the trigger subtitles the current remote cluster neutrally', async () => {
    const { wrapper, router } = await mountSwitcher([REMOTE])
    await router.push(`/c/${REMOTE_CTX}`)
    await router.isReady()
    await wrapper.vm.$nextTick()
    expect(wrapper.find(SUBTITLE).text()).toBe('Remote cluster')
  })

  describe('with an extension\'s words', () => {
    useExtension({
      remoteClusters: {
        connectedLabel: 'Ext-connected',
        reasonLabels: { CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE: 'ext link down' },
        replicasNote: (connected, expected) => `${connected}/${expected} ext replicas`,
        replicasHint: 'Ext replicas hint.',
        degradedHint: 'Ext degraded hint.',
        phaseHints: { pending: 'Ext pending hint.' },
      },
    })

    it('shows the extension\'s DEGRADED and phase hints', async () => {
      const degraded: ClusterInfo = {
        ...REMOTE, status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
      }
      const { wrapper } = await mountSwitcher([degraded])
      expect(wrapper.html()).toContain('Ext degraded hint.')
      const pending: ClusterInfo = { ...REMOTE, phase: 'CLUSTER_PHASE_PENDING', status: 'CLUSTER_STATUS_UNKNOWN' }
      const pendingSwitcher = await mountSwitcher([pending])
      expect(pendingSwitcher.wrapper.html()).toContain('Ext pending hint.')
    })

    it('shows the extension\'s subtitle, reason, replicas note and hint', async () => {
      const degraded: ClusterInfo = {
        ...REMOTE, status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
      }
      const { wrapper, router } = await mountSwitcher([degraded])
      await router.push(`/c/${REMOTE_CTX}`)
      await router.isReady()
      await wrapper.vm.$nextTick()
      expect(wrapper.find(SUBTITLE).text()).toBe('Ext-connected')
      expect(remoteRow(wrapper).find('[data-testid="cluster-status-remote-health"]').text()).toBe('Degraded · ext link down')

      const partial: ClusterInfo = { ...REMOTE, status: 'CLUSTER_STATUS_HEALTHY', tunnelReplicas: { expected: 3, connected: 2 } }
      const healthy = await mountSwitcher([partial])
      expect(remoteRow(healthy.wrapper).find('[data-testid="cluster-status-remote-replicas"]').text()).toBe('2/3 ext replicas')
      expect(healthy.wrapper.html()).toContain('Ext replicas hint.')
    })
  })

  it('the trigger subtitle of a direct cluster is still its version', async () => {
    const direct: ClusterInfo = { ...HEALTHY, version: 'v1.31.2' }
    const { wrapper, router } = await mountSwitcher([direct, REMOTE])
    await router.push(`/c/${direct.context}`)
    await router.isReady()
    await wrapper.vm.$nextTick()
    expect(wrapper.find(SUBTITLE).text()).toBe('v1.31.2')
  })
})

describe('ClusterSwitcher — extension actions and phase chips', () => {
  const REMOTE_CTX = 'remote-7f1e2c3b-4a5d-4a52-9d2e-0b6c1f5e8a3d'
  const remote = (phase: ClusterInfo['phase']): ClusterInfo => ({
    name: 'spoke', server: '', context: REMOTE_CTX, id: REMOTE_CTX,
    provider: 'CLUSTER_PROVIDER_REMOTE', phase, status: 'CLUSTER_STATUS_UNKNOWN',
  })

  beforeEach(() => {
    vi.clearAllMocks()
    ;(window as unknown as { go?: object }).go = {}
  })

  it("renders an extension's footer actions with a close callback that closes the switcher, none without one", async () => {
    const plain = await mountSwitcher([remote('CLUSTER_PHASE_ACTIVE')])
    expect(plain.wrapper.find('[data-testid="extension-action"]').exists()).toBe(false)

    const closes: Array<() => void> = []
    installExtension({
      clusterSwitcherActions: [defineComponent({
        props: { close: { type: Function, required: true } },
        setup(props) { closes.push(props.close as () => void) },
        template: '<button data-testid="extension-action">Extra</button>',
      })],
    })
    try {
      const { wrapper } = await mountSwitcher([remote('CLUSTER_PHASE_ACTIVE')])
      expect(wrapper.find('[data-testid="extension-action"]').exists()).toBe(true)
      expect(closes).toHaveLength(1)
      // The Popover stub is the SlotStub that v-model:open lands on.
      const popover = wrapper.findAllComponents({ name: 'SlotStub' })
        .find(stub => 'onUpdate:open' in stub.vm.$attrs)!
      popover.vm.$emit('update:open', true)
      await nextTick()
      expect(popover.vm.$attrs.open).toBe(true)
      closes[0]()
      await nextTick()
      expect(popover.vm.$attrs.open).toBe(false)
    } finally {
      resetExtension()
    }
  })

  it('an ERROR registration keeps the danger tone; a Pending one stays neutral',async () => {
    const error = await mountSwitcher([remote('CLUSTER_PHASE_ERROR')])
    const errorChip = error.wrapper.find('[data-testid="cluster-status-unknown"]')
    expect(errorChip.text()).toBe('Error')
    expect(errorChip.classes()).toContain('text-destructive')

    const pending = await mountSwitcher([remote('CLUSTER_PHASE_PENDING')])
    const pendingChip = pending.wrapper.find('[data-testid="cluster-status-unknown"]')
    expect(pendingChip.text()).toBe('Pending')
    expect(pendingChip.classes()).toContain('text-muted-foreground')
    expect(pendingChip.classes()).not.toContain('text-destructive')
  })
})

describe('ClusterSwitcher — trigger connecting indicator', () => {
  // The trigger icon-chip is bg-sidebar-primary for a non-healthy cluster, so
  // `.bg-sidebar-primary .animate-spin` targets the TRIGGER spinner specifically
  // (the dropdown list-item spinner lives outside that chip).
  it('shows a spinner on the trigger chip while the current cluster is probing', async () => {
    const { wrapper, router } = await mountSwitcher([UNVERIFIED], (store) => {
      store.probing = new Set([UNVERIFIED.context])
    })
    await router.push(`/c/${UNVERIFIED.context}`)
    await router.isReady()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('.bg-sidebar-primary .animate-spin').exists()).toBe(true)
  })

  it('shows no trigger spinner for an UNVERIFIED cluster that is not probing', async () => {
    const { wrapper, router } = await mountSwitcher([UNVERIFIED])
    await router.push(`/c/${UNVERIFIED.context}`)
    await router.isReady()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('.bg-sidebar-primary .animate-spin').exists()).toBe(false)
  })
})
