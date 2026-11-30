/**
 * CommandPaletteHeader.test.ts — parity coverage with ClusterSwitcher.
 *
 * Covers:
 *  - switchContext routes an UNHEALTHY cluster through probeAndSwitch.
 *  - post-await cluster-existence guard: a cluster removed mid-probe
 *    does NOT navigate after the probe resolves true.
 *  - A remote cluster switches without a probe, a typed
 *    `ctx <name>` resolves to its context, and ctx autocomplete labels it by
 *    display name while executing by context.
 *
 * Harness note: CommandPaletteHeader composes ~8 stores + several composables
 * + keyboard manager. We mock everything except the real clustersStore and
 * vue-router so switchContext (exposed via defineExpose) can be
 * exercised directly. switchContext reads clustersStore.{isUnverified,
 * isUnhealthy,probeAndSwitch,clusters} and router/route — those are real.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { shallowMount, type VueWrapper } from '@vue/test-utils'
import type { Component } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory, type Router } from 'vue-router'
import type { ClusterInfo } from '@/services/adapters/types'

// --- Scout client (clustersStore dependency) ---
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
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

// --- Stub every other store/composable CommandPaletteHeader pulls in ---
// storeToRefs() is used on several of these, so the consumed fields must be
// real refs (storeToRefs passes existing refs through unchanged).
vi.mock('@/stores/filterStore', async () => {
  const { ref } = await import('vue')
  return { useFilterStore: () => ({ text: '', isActive: ref(false), clear: vi.fn(), setText: vi.fn() }) }
})
vi.mock('@/stores/recentViewsStore', async () => {
  const { ref } = await import('vue')
  return { useRecentViewsStore: () => ({ views: ref([]), removeView: vi.fn() }) }
})
// The ctx-autocomplete tests mount in command mode; everything else
// keeps the default (inactive) state.
const commandInput = vi.hoisted(() => ({ commandMode: false }))
vi.mock('@/stores/commandInputStore', async () => {
  const { ref } = await import('vue')
  return { useCommandInputStore: () => ({
    isActive: ref(commandInput.commandMode), isCommandMode: ref(commandInput.commandMode),
    isFilterMode: ref(false), text: ref(''),
    setText: vi.fn(), deactivate: vi.fn(),
  }) }
})
vi.mock('@/stores/contextStore', async () => {
  const { ref } = await import('vue')
  return {
    useContextStore: () => ({ namespaces: ref([]), namespace: '', cluster: '' }),
    buildClusterPath: (ctx: string, rt?: string) => rt ? `/c/${ctx}/${rt}` : `/c/${ctx}`,
  }
})
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => ({ resolveResourceKey: (k: string) => k, getResource: () => undefined }) }))
vi.mock('@/stores/aliasStore', () => ({ useAliasStore: () => ({}) }))
vi.mock('@/composables/useNavigation', () => ({ useNavigation: () => ({ allItems: { value: [] } }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({ useKeyboardManager: () => ({ register: vi.fn(), unregister: vi.fn() }) }))
vi.mock('@/composables/usePinAction', () => ({ usePinAction: () => ({
  isPinnable: { value: false }, isCurrentViewPinned: { value: false }, isPinDisabled: { value: false },
  pinType: { value: null }, pinTooltip: { value: '' }, togglePin: vi.fn(),
}) }))
vi.mock('@/composables/useTimeout', () => ({ useTimeout: () => vi.fn() }))
vi.mock('@vueuse/core', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@vueuse/core')>()
  const vue = await import('vue')
  return {
    ...actual,
    watchDebounced: vi.fn(),
    useElementBounding: () => ({
      bottom: vue.ref(0), left: vue.ref(0), width: vue.ref(0),
      top: vue.ref(0), right: vue.ref(0), height: vue.ref(0),
      x: vue.ref(0), y: vue.ref(0), update: vi.fn(),
    }),
  }
})

import CommandPaletteHeader from '@/components/layout/CommandPaletteHeader.vue'
import { useClustersStore } from '@/stores/clustersStore'

function mk(context: string, status: ClusterInfo['status'], errorMessage = ''): ClusterInfo {
  return { name: context, server: `https://${context}:6443`, context, status, errorMessage }
}
const UNHEALTHY = mk('broken', 'CLUSTER_STATUS_UNHEALTHY', 'kubeconfig: connection refused')
const UNKNOWN = mk('fresh', 'CLUSTER_STATUS_UNKNOWN')
const HEALTHY = mk('prod', 'CLUSTER_STATUS_HEALTHY')

function makeRouter(): Router {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/c/:cluster/:resourceType?', component: { template: '<div />' } },
    ],
  })
}

interface ExposedHeader { switchContext: (ctx: string) => Promise<void> }

async function mountHeader(
  initial: ClusterInfo[],
  beforeMount?: (store: ReturnType<typeof useClustersStore>) => void,
  stubs: Record<string, Component> = {},
): Promise<{ wrapper: VueWrapper, store: ReturnType<typeof useClustersStore>, router: Router }> {
  setActivePinia(createPinia())
  const store = useClustersStore()
  store.clusters = [...initial]
  beforeMount?.(store)
  const router = makeRouter()
  await router.push('/')
  await router.isReady()
  // shallowMount stubs all child components — we only exercise the exposed
  // switchContext logic, not the rendered dropdown UI.
  const wrapper = shallowMount(CommandPaletteHeader, {
    global: { plugins: [router], stubs: { teleport: true, ...stubs } },
  })
  return { wrapper, store, router }
}

describe('CommandPaletteHeader — UNHEALTHY probe parity', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('parity: switchContext on UNHEALTHY cluster invokes probeAndSwitch', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper } = await mountHeader([UNHEALTHY], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })

    await (wrapper.vm as unknown as ExposedHeader).switchContext(UNHEALTHY.context)

    expect(probeSpy).toHaveBeenCalledWith(UNHEALTHY.context)
  })

  it('parity: post-await cluster-existence guard in switchContext', async () => {
    let resolveOnce: ((v: boolean) => void) | undefined
    const { wrapper, store, router } = await mountHeader([UNHEALTHY], (s) => {
      vi.spyOn(s, 'probeAndSwitch').mockImplementation(
        () => new Promise<boolean>(r => { resolveOnce = r }),
      )
    })
    const pushSpy = vi.spyOn(router, 'push')

    const navPromise = (wrapper.vm as unknown as ExposedHeader).switchContext(UNHEALTHY.context)

    // Mid-probe: remove the cluster from the store.
    store.clusters = []

    // Probe resolves true — guard MUST still prevent navigation.
    resolveOnce?.(true)
    await navPromise
    await Promise.resolve()

    expect(pushSpy).not.toHaveBeenCalled()
  })
})

describe('CommandPaletteHeader — invert parity', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('parity: switchContext on UNKNOWN cluster invokes probeAndSwitch', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper } = await mountHeader([UNKNOWN], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    await (wrapper.vm as unknown as ExposedHeader).switchContext(UNKNOWN.context)
    // Lockstep guard: switchContext must invert in step with
    // onClusterItemClick — UNKNOWN routes through probeAndSwitch, not a
    // direct router.push.
    expect(probeSpy).toHaveBeenCalledWith(UNKNOWN.context)
  })

  it('HEALTHY via switchContext pushes directly without probing', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper, router } = await mountHeader([HEALTHY], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    const pushSpy = vi.spyOn(router, 'push')
    await (wrapper.vm as unknown as ExposedHeader).switchContext(HEALTHY.context)
    expect(probeSpy).not.toHaveBeenCalled()
    expect(pushSpy).toHaveBeenCalled()
  })
})

describe('CommandPaletteHeader — remote cluster', () => {
  const REMOTE_CTX = 'remote-0b6c1f5e-8a3d-4a52-9d2e-6f1e2c3b4a5d'
  const REMOTE: ClusterInfo = {
    name: 'spoke-west', server: '', context: REMOTE_CTX, id: REMOTE_CTX,
    provider: 'CLUSTER_PROVIDER_REMOTE', phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_UNKNOWN',
  }

  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    commandInput.commandMode = false
  })

  it('switchContext on a remote cluster pushes by context without probing', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper, router } = await mountHeader([REMOTE], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    const pushSpy = vi.spyOn(router, 'push')
    await (wrapper.vm as unknown as ExposedHeader).switchContext(REMOTE_CTX)
    expect(probeSpy).not.toHaveBeenCalled()
    expect(pushSpy).toHaveBeenCalledWith(`/c/${REMOTE_CTX}`)
  })

  it('a typed `ctx <name>` resolves the display name to the context', async () => {
    let probeSpy: ReturnType<typeof vi.spyOn> | undefined
    const { wrapper, router } = await mountHeader([HEALTHY, REMOTE], (store) => {
      probeSpy = vi.spyOn(store, 'probeAndSwitch').mockResolvedValue(true)
    })
    const pushSpy = vi.spyOn(router, 'push')
    // The full typed path: parse (lowercases) → switchContext → findTypedCluster.
    const vm = wrapper.vm as unknown as { executeCommandString: (cmd: string) => void }
    vm.executeCommandString('ctx SPOKE-West')
    await Promise.resolve()
    expect(probeSpy).not.toHaveBeenCalled()
    expect(pushSpy).toHaveBeenCalledWith(`/c/${REMOTE_CTX}`)
  })

  it('a typed display name with spaces routes by context', async () => {
    const spaced = { ...REMOTE, name: 'Test Cluster' }
    const { wrapper, router } = await mountHeader([spaced])
    const pushSpy = vi.spyOn(router, 'push')
    const vm = wrapper.vm as unknown as { executeCommandString: (cmd: string) => void }
    vm.executeCommandString('ctx Test Cluster')
    await Promise.resolve()
    expect(pushSpy).toHaveBeenCalledWith(`/c/${REMOTE_CTX}`)
  })

  it('a direct context typed as is still switches to itself', async () => {
    const { wrapper, router } = await mountHeader([HEALTHY, REMOTE])
    const pushSpy = vi.spyOn(router, 'push')
    await (wrapper.vm as unknown as ExposedHeader).switchContext(HEALTHY.context)
    expect(pushSpy).toHaveBeenCalledWith(`/c/${HEALTHY.context}`)
  })

  it('ctx autocomplete offers the remote cluster by name, valued by context, searchable by name', async () => {
    commandInput.commandMode = true
    const { reactive, defineComponent, h } = await import('vue')
    const filterState = reactive({ search: 'ctx spoke' })
    // Command is the shadcn root that owns filterState; the header reads the
    // search text through its exposed filterState.
    const CommandStub = defineComponent({
      setup(_, { slots, expose }) {
        expose({ filterState })
        return () => h('div', slots.default?.())
      },
    })
    const { wrapper } = await mountHeader([HEALTHY, REMOTE], undefined, { Command: CommandStub })
    const vm = wrapper.vm as unknown as { suggestions: Array<{ label: string, value: string }> }

    expect(vm.suggestions.map(s => ({ label: s.label, value: s.value }))).toEqual([
      { label: 'ctx spoke-west', value: `ctx ${REMOTE_CTX}` },
    ])

    filterState.search = 'ctx '
    await wrapper.vm.$nextTick()
    expect(vm.suggestions.map(s => s.label)).toEqual(['ctx prod', 'ctx spoke-west'])
  })
})
