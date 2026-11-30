/**
 * useRelatedResource.test.ts — Unit tests for one-shot getResource composable.
 *
 * Tests: mount triggers fetch, resource population, loading lifecycle,
 * error handling, unmount cleanup, mounted guard.
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'

// ============================================================
// Capture Vue lifecycle hooks before import
// ============================================================

const mountedCallbacks: (() => void)[] = []
const unmountedCallbacks: (() => void)[] = []

vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    onMounted: (cb: () => void) => { mountedCallbacks.push(cb) },
    onUnmounted: (cb: () => void) => { unmountedCallbacks.push(cb) },
  }
})

// ============================================================
// Mock adapter (getResource)
// ============================================================

let mockGetResource: ReturnType<typeof vi.fn> | undefined

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    get getResource() { return mockGetResource },
  }),
}))

// ============================================================
// Import SUT after mocks
// ============================================================

import { useRelatedResource } from '@/composables/useRelatedResource'

// ============================================================
// Tests
// ============================================================

describe('useRelatedResource', () => {
  const defaultOptions = {
    clusterId: 'cluster-1',
    namespace: 'kube-node-lease',
    resourceType: 'leases',
    name: 'node-1',
  }

  beforeEach(() => {
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0
    mockGetResource = vi.fn()
  })

  test('calls getResource on mount with correct parameters', async () => {
    mockGetResource = vi.fn().mockResolvedValue({
      object: { spec: { holderIdentity: 'node-1' } },
    })

    useRelatedResource(defaultOptions)
    await mountedCallbacks[0]()

    expect(mockGetResource).toHaveBeenCalledWith({
      clusterId: 'cluster-1',
      namespace: 'kube-node-lease',
      resourceType: 'leases',
      name: 'node-1',
    })
  })

  test('sets resource from response.object', async () => {
    const mockObject = { spec: { holderIdentity: 'node-1', leaseDurationSeconds: 40 } }
    mockGetResource = vi.fn().mockResolvedValue({ object: mockObject })

    const { resource } = useRelatedResource(defaultOptions)
    await mountedCallbacks[0]()

    expect(resource.value).toEqual(mockObject)
  })

  test('sets loading correctly during fetch', async () => {
    let resolvePromise: (value: { object: unknown }) => void
    mockGetResource = vi.fn().mockReturnValue(
      new Promise(resolve => { resolvePromise = resolve })
    )

    const { loading } = useRelatedResource(defaultOptions)
    expect(loading.value).toBe(false)

    const fetchPromise = mountedCallbacks[0]()
    expect(loading.value).toBe(true)

    resolvePromise!({ object: {} })
    await fetchPromise

    expect(loading.value).toBe(false)
  })

  test('sets error on failure', async () => {
    mockGetResource = vi.fn().mockRejectedValue(new Error('Not found'))

    const { error, loading } = useRelatedResource(defaultOptions)
    await mountedCallbacks[0]()

    expect(error.value).toBe('Not found')
    expect(loading.value).toBe(false)
  })

  test('sets error when getResource is not available', async () => {
    mockGetResource = undefined

    const { error } = useRelatedResource(defaultOptions)
    await mountedCallbacks[0]()

    expect(error.value).toBe('getResource not available on current adapter')
  })

  test('clears resource on unmount', async () => {
    mockGetResource = vi.fn().mockResolvedValue({
      object: { spec: { holderIdentity: 'x' } },
    })

    const { resource, error } = useRelatedResource(defaultOptions)
    await mountedCallbacks[0]()
    expect(resource.value).not.toBeNull()

    unmountedCallbacks[0]()

    expect(resource.value).toBeNull()
    expect(error.value).toBeNull()
  })

  test('does not update state after unmount (mounted guard)', async () => {
    let resolvePromise: (value: { object: unknown }) => void
    mockGetResource = vi.fn().mockReturnValue(
      new Promise(resolve => { resolvePromise = resolve })
    )

    const { resource, loading } = useRelatedResource(defaultOptions)
    const fetchPromise = mountedCallbacks[0]()

    // Unmount while fetch is in-flight
    unmountedCallbacks[0]()

    resolvePromise!({ object: { spec: { holderIdentity: 'late' } } })
    await fetchPromise

    // Resource should NOT have been updated (mounted = false)
    // Loading stays true because finally block skips update when unmounted
    expect(resource.value).toBeNull()
    expect(loading.value).toBe(true)
  })
})
