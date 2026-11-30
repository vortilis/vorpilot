/**
 * useRelatedResources.test.ts — Unit tests for one-shot listResources composable.
 *
 * Tests: mount triggers fetch, items population, loading lifecycle,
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
// Mock adapter (listResources)
// ============================================================

let mockListResources: ReturnType<typeof vi.fn> | undefined

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    get listResources() { return mockListResources },
  }),
}))

// ============================================================
// Import SUT after mocks
// ============================================================

import { useRelatedResources } from '@/composables/useRelatedResources'

// ============================================================
// Tests
// ============================================================

describe('useRelatedResources', () => {
  const defaultOptions = {
    clusterId: 'cluster-1',
    namespace: 'default',
    resourceType: 'resourcequotas',
  }

  beforeEach(() => {
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0
    mockListResources = vi.fn()
  })

  test('calls listResources on mount with correct parameters', async () => {
    mockListResources = vi.fn().mockResolvedValue({ items: [] })
    const { items } = useRelatedResources(defaultOptions)

    // Trigger onMounted callback
    await mountedCallbacks[0]()

    expect(mockListResources).toHaveBeenCalledWith({
      clusterId: 'cluster-1',
      namespace: 'default',
      resourceType: 'resourcequotas',
    })
    expect(items.value).toEqual([])
  })

  test('sets items from response', async () => {
    const mockItems = [
      { metadata: { name: 'quota-1' }, status: { hard: { cpu: '4' } } },
      { metadata: { name: 'quota-2' }, status: { hard: { memory: '8Gi' } } },
    ]
    mockListResources = vi.fn().mockResolvedValue({ items: mockItems })

    const { items } = useRelatedResources(defaultOptions)
    await mountedCallbacks[0]()

    expect(items.value).toEqual(mockItems)
    expect(items.value).toHaveLength(2)
  })

  test('sets loading=true during fetch, false after', async () => {
    let resolvePromise: (value: { items: unknown[] }) => void
    mockListResources = vi.fn().mockReturnValue(
      new Promise(resolve => { resolvePromise = resolve })
    )

    const { loading } = useRelatedResources(defaultOptions)
    expect(loading.value).toBe(false)

    const fetchPromise = mountedCallbacks[0]()
    // Loading should be true while awaiting
    expect(loading.value).toBe(true)

    resolvePromise!({ items: [] })
    await fetchPromise

    expect(loading.value).toBe(false)
  })

  test('sets error on failure', async () => {
    mockListResources = vi.fn().mockRejectedValue(new Error('Network error'))

    const { error, loading } = useRelatedResources(defaultOptions)
    await mountedCallbacks[0]()

    expect(error.value).toBe('Network error')
    expect(loading.value).toBe(false)
  })

  test('sets error when listResources is not available', async () => {
    mockListResources = undefined

    const { error } = useRelatedResources(defaultOptions)
    await mountedCallbacks[0]()

    expect(error.value).toBe('listResources not available on current adapter')
  })

  test('clears items on unmount (memory cleanup)', async () => {
    mockListResources = vi.fn().mockResolvedValue({
      items: [{ metadata: { name: 'q1' } }],
    })

    const { items, error } = useRelatedResources(defaultOptions)
    await mountedCallbacks[0]()
    expect(items.value).toHaveLength(1)

    // Trigger onUnmounted
    unmountedCallbacks[0]()

    expect(items.value).toEqual([])
    expect(error.value).toBeNull()
  })

  test('does not update state after unmount (mounted guard)', async () => {
    let resolvePromise: (value: { items: unknown[] }) => void
    mockListResources = vi.fn().mockReturnValue(
      new Promise(resolve => { resolvePromise = resolve })
    )

    const { items, loading } = useRelatedResources(defaultOptions)
    const fetchPromise = mountedCallbacks[0]()

    // Unmount while fetch is in-flight
    unmountedCallbacks[0]()

    // Resolve after unmount
    resolvePromise!({ items: [{ metadata: { name: 'late' } }] })
    await fetchPromise

    // Items should NOT have been updated (mounted = false)
    // Loading stays true because finally block skips update when unmounted
    expect(items.value).toEqual([])
    expect(loading.value).toBe(true)
  })
})
