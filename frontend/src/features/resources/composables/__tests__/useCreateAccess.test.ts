/**
 * useCreateAccess.test.ts — the table's create button: shown only for
 * a kind the current cluster's discovery serves with "create" and "get",
 * never in embedded tables nor for kinds the cluster creates itself (nodes,
 * events), nor for kinds that are only ever created (TokenReview, bindings);
 * asks CheckCreateAccess for the filter's namespace only while
 * active, not for "all namespaces"; a denial disables it, an error or a missing
 * method does not; a superseded answer is dropped; answers are dropped on an
 * identity change.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, reactive, ref, type EffectScope } from 'vue'
import type { ApiResource } from '@/services/adapters/types'

const checkCreateAccess = vi.fn()
const client: { checkCreateAccess?: typeof checkCreateAccess } = { checkCreateAccess }
const discovery = reactive({
  currentClusterId: 'prod' as string | null,
  resources: new Map<string, ApiResource>(),
  getResource(type: string) { return this.resources.get(type) ?? null },
})
let identityChanged: (() => void) | null = null

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => discovery }))
vi.mock('@/composables/useIdentityChange', () => ({
  onIdentityChange: (fn: () => void) => { identityChanged = fn; return () => {} },
}))

import { useCreateButton } from '../useCreateAccess'

const deployments: ApiResource = {
  group: 'apps', version: 'v1', kind: 'Deployment', name: 'deployments', namespaced: true,
  verbs: ['get', 'list', 'create'],
}

function setup(overrides: Partial<{ resourceType: string; namespace: string | null; active: boolean; embedded: boolean }> = {}) {
  const options = {
    clusterId: ref('prod'),
    resourceType: ref(overrides.resourceType ?? 'apps.deployments'),
    namespace: ref<string | null>(overrides.namespace === undefined ? 'team-a' : overrides.namespace),
    active: ref(overrides.active ?? true),
    embedded: ref(overrides.embedded ?? false),
  }
  const scope = effectScope()
  scopes.push(scope)
  const button = scope.run(() => useCreateButton(options))!
  return { options, button, scope }
}

const scopes: EffectScope[] = []

const flush = async () => { await nextTick(); await Promise.resolve(); await nextTick() }

describe('useCreateButton', () => {
  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  beforeEach(() => {
    checkCreateAccess.mockReset()
    client.checkCreateAccess = checkCreateAccess
    discovery.currentClusterId = 'prod'
    discovery.resources = new Map([['apps.deployments', deployments]])
    discovery.resources.set('apps.readonly', { ...deployments, name: 'readonly', verbs: ['get', 'list'] })
  })

  it('is hidden without create or without get, in embedded tables and for another cluster', () => {
    expect(setup({ resourceType: 'apps.readonly' }).button.visible.value).toBe(false)
    discovery.resources.set('authentication.k8s.io.tokenreviews', {
      group: 'authentication.k8s.io', version: 'v1', kind: 'TokenReview', name: 'tokenreviews', namespaced: false, verbs: ['create'],
    })
    discovery.resources.set('bindings', { group: '', version: 'v1', kind: 'Binding', name: 'bindings', namespaced: true, verbs: ['create'] })
    expect(setup({ resourceType: 'authentication.k8s.io.tokenreviews' }).button.visible.value).toBe(false)
    expect(setup({ resourceType: 'bindings' }).button.visible.value).toBe(false)
    expect(setup({ embedded: true }).button.visible.value).toBe(false)
    discovery.currentClusterId = 'other'
    expect(setup().button.visible.value).toBe(false)
  })

  it('is hidden for kinds the cluster creates itself, and asks nothing for them', async () => {
    const node: ApiResource = { group: '', version: 'v1', kind: 'Node', name: 'nodes', namespaced: false, verbs: ['get', 'list', 'create'] }
    const coreEvent: ApiResource = { group: '', version: 'v1', kind: 'Event', name: 'events', namespaced: true, verbs: ['get', 'list', 'create'] }
    const slice: ApiResource = {
      group: 'discovery.k8s.io', version: 'v1', kind: 'EndpointSlice', name: 'endpointslices', namespaced: true, verbs: ['get', 'list', 'create'],
    }
    discovery.resources.set('nodes', node)
    discovery.resources.set('events', coreEvent)
    discovery.resources.set('events.k8s.io.events', { ...coreEvent, group: 'events.k8s.io' })
    discovery.resources.set('discovery.k8s.io.endpointslices', slice)
    expect(setup({ resourceType: 'nodes' }).button.visible.value).toBe(false)
    expect(setup({ resourceType: 'events' }).button.visible.value).toBe(false)
    expect(setup({ resourceType: 'events.k8s.io.events' }).button.visible.value).toBe(false)
    await flush()
    expect(checkCreateAccess).not.toHaveBeenCalled()
    // Written by people for a Service without a selector: kept.
    expect(setup({ resourceType: 'discovery.k8s.io.endpointslices' }).button.visible.value).toBe(true)
  })

  it('asks for the filter namespace and disables on a denial', async () => {
    checkCreateAccess.mockResolvedValue({ allowed: false, reason: 'no' })
    const { button } = setup()
    await flush()
    expect(checkCreateAccess).toHaveBeenCalledWith({ clusterId: 'prod', group: 'apps', resource: 'deployments', namespace: 'team-a' })
    expect(button.disabledReason.value).toBe("You don't have permission to create Deployment in team-a")
  })

  it('asks nothing for all namespaces or while inactive', async () => {
    setup({ namespace: null })
    setup({ active: false })
    await flush()
    expect(checkCreateAccess).not.toHaveBeenCalled()
  })

  it('stays enabled on an error and without the method', async () => {
    checkCreateAccess.mockRejectedValue(new Error('Unavailable'))
    const failed = setup()
    await flush()
    expect(failed.button.disabledReason.value).toBe('')
    client.checkCreateAccess = undefined
    const missing = setup({ namespace: 'team-b' })
    await flush()
    expect(missing.button.disabledReason.value).toBe('')
  })

  it('drops an answer to a superseded question', async () => {
    let resolveFirst: (value: { allowed: boolean; reason: string }) => void = () => {}
    checkCreateAccess
      .mockReturnValueOnce(new Promise(resolve => { resolveFirst = resolve }))
      .mockResolvedValueOnce({ allowed: true, reason: '' })
    const { options, button } = setup()
    await flush()
    options.namespace.value = 'team-b'
    await flush()
    resolveFirst({ allowed: false, reason: '' })
    await flush()
    expect(button.disabledReason.value).toBe('')
  })

  it('asks again after a denial, so a granted permission shows on the next look', async () => {
    checkCreateAccess.mockResolvedValueOnce({ allowed: false, reason: '' }).mockResolvedValueOnce({ allowed: true, reason: '' })
    const { options, button } = setup()
    await flush()
    expect(button.disabledReason.value).not.toBe('')
    options.namespace.value = 'team-b'
    await flush()
    options.namespace.value = 'team-a'
    await flush()
    expect(checkCreateAccess).toHaveBeenCalledTimes(3)
    expect(checkCreateAccess.mock.calls[2][0].namespace).toBe('team-a')
  })

  it('asks again after an identity change', async () => {
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
    const { options } = setup()
    await flush()
    options.active.value = false
    await flush()
    options.active.value = true
    await flush()
    expect(checkCreateAccess).toHaveBeenCalledTimes(1) // cached
    identityChanged?.()
    options.active.value = false
    await flush()
    options.active.value = true
    await flush()
    expect(checkCreateAccess).toHaveBeenCalledTimes(2)
  })
})
