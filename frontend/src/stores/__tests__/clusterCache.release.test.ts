/**
 * clusterCache.release.test.ts — a consumer that closes its
 * stream hands the slot back with releaseSlotSubscription. Pins the contract:
 * only the registered handle releases (a newer subscription is left alone),
 * the handle is never called, the data stays for releasedSlotRetentionTTL (a
 * re-subscription cancels the drop), released slots become evictable by the
 * per-cluster LRU, active ones never are, a freshly created slot never evicts
 * itself, and a large slot is logged once.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useClusterCacheStore, DEFAULT_CONFIG, LARGE_SLOT_ITEMS } from '../clusterCache'

const CLUSTER = 'c1'
const PODS = 'core/v1/pods/ns:*'
const TTL = DEFAULT_CONFIG.releasedSlotRetentionTTL

describe('clusterCache — slot release', () => {
  let store: ReturnType<typeof useClusterCacheStore>

  beforeEach(() => {
    vi.useFakeTimers()
    setActivePinia(createPinia())
    store = useClusterCacheStore()
    store.getOrCreateCluster(CLUSTER, CLUSTER)
  })

  afterEach(() => {
    store.clearAll()
    vi.useRealTimers()
  })

  function subscribed(key = PODS, items: unknown[] = [{ uid: 'a' }]) {
    const handle = vi.fn()
    store.getResourceSlot(CLUSTER, key).data = [...items]
    store.setSlotSubscription(CLUSTER, key, handle)
    return handle
  }

  test('releasing with the registered handle marks the slot inactive and keeps its data', () => {
    const handle = subscribed()
    store.releaseSlotSubscription(CLUSTER, PODS, handle)

    const slot = store.getSlotIfExists(CLUSTER, PODS)!
    expect(slot.subscriptionStatus).toBe('none')
    expect(slot.unsubscribe).toBeNull()
    expect(slot.subscriptionClosedAt).toBeInstanceOf(Date)
    expect(slot.data).toHaveLength(1)
    expect(handle).not.toHaveBeenCalled()
  })

  test('a stale handle leaves a newer subscription of the same slot alone', () => {
    const older = subscribed()
    const newer = vi.fn()
    store.setSlotSubscription(CLUSTER, PODS, newer)

    store.releaseSlotSubscription(CLUSTER, PODS, older)

    const slot = store.getSlotIfExists(CLUSTER, PODS)!
    expect(slot.subscriptionStatus).toBe('active')
    expect(slot.unsubscribe).toBe(newer)
    vi.advanceTimersByTime(TTL + 1)
    expect(store.getSlotIfExists(CLUSTER, PODS)).toBeDefined()
  })

  test('a released slot is dropped after the retention window', () => {
    const handle = subscribed()
    store.releaseSlotSubscription(CLUSTER, PODS, handle)

    vi.advanceTimersByTime(TTL - 1)
    expect(store.getSlotIfExists(CLUSTER, PODS)?.data).toHaveLength(1)
    vi.advanceTimersByTime(1)
    expect(store.getSlotIfExists(CLUSTER, PODS)).toBeUndefined()
  })

  test('subscribing again within the window cancels the drop', () => {
    const handle = subscribed()
    store.releaseSlotSubscription(CLUSTER, PODS, handle)
    vi.advanceTimersByTime(TTL / 2)

    store.setSlotSubscription(CLUSTER, PODS, vi.fn())
    vi.advanceTimersByTime(TTL)

    const slot = store.getSlotIfExists(CLUSTER, PODS)!
    expect(slot.subscriptionStatus).toBe('active')
    expect(slot.data).toHaveLength(1)
  })

  test('released slots over the per-cluster limit are evicted oldest first; active ones never', () => {
    const max = DEFAULT_CONFIG.maxSlotsPerCluster
    const active = Array.from({ length: max }, (_, i) => `active/${i}`)
    for (const key of active) subscribed(key)
    const released = ['old', 'mid', 'new'].map(name => `released/${name}`)
    for (const key of released) {
      vi.advanceTimersByTime(1) // distinct lastAccessedAt
      store.releaseSlotSubscription(CLUSTER, key, subscribed(key))
    }

    // max active + 3 released: all three released are over the limit
    expect(store.getCluster(CLUSTER)!.resources.size).toBe(max)
    for (const key of active) expect(store.getSlotIfExists(CLUSTER, key)?.subscriptionStatus).toBe('active')
    for (const key of released) expect(store.getSlotIfExists(CLUSTER, key)).toBeUndefined()
  })

  test('the oldest released slot goes first when only some fit', () => {
    const max = DEFAULT_CONFIG.maxSlotsPerCluster
    for (let i = 0; i < max - 2; i++) subscribed(`active/${i}`)
    for (const name of ['old', 'mid', 'new']) {
      vi.advanceTimersByTime(1)
      store.releaseSlotSubscription(CLUSTER, `released/${name}`, subscribed(`released/${name}`))
    }

    expect(store.getSlotIfExists(CLUSTER, 'released/old')).toBeUndefined()
    expect(store.getSlotIfExists(CLUSTER, 'released/mid')).toBeDefined()
    expect(store.getSlotIfExists(CLUSTER, 'released/new')).toBeDefined()
  })

  test('a new slot never evicts itself when every other slot is active', () => {
    const max = DEFAULT_CONFIG.maxSlotsPerCluster
    for (let i = 0; i < max; i++) subscribed(`active/${i}`)

    // Used to evict the fresh 'none' slot and throw on the missing entry
    const slot = store.getResourceSlot(CLUSTER, 'new/slot')

    expect(slot).toBeDefined()
    expect(store.getSlotIfExists(CLUSTER, 'new/slot')).toBe(slot)
    expect(store.getCluster(CLUSTER)!.resources.size).toBe(max + 1) // soft limit: active slots stay
  })

  test('removing the cluster cancels pending drops', () => {
    store.releaseSlotSubscription(CLUSTER, PODS, subscribed())
    store.removeCluster(CLUSTER)
    expect(vi.getTimerCount()).toBe(0)
  })

  test('a slot larger than LARGE_SLOT_ITEMS is logged once', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    subscribed(PODS, [])
    const sync = (count: number) => {
      store.startBulkSync(CLUSTER, PODS, count, 'pods')
      for (let i = 0; i < count; i++) store.addBulkSyncItem(CLUSTER, PODS, `u${i}`, { uid: `u${i}` })
      store.markSlotSyncCompleted(CLUSTER, PODS)
    }

    sync(LARGE_SLOT_ITEMS + 1)
    sync(LARGE_SLOT_ITEMS + 1)

    const large = warn.mock.calls.filter(call => String(call[0]).includes(`> ${LARGE_SLOT_ITEMS}`))
    expect(large).toHaveLength(1)
    warn.mockRestore()
  })
})
