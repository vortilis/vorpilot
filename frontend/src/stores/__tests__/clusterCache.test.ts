/**
 * clusterCache store tests - Per-slot debounce for live data events
 *
 * Tests the debounce + maxWait mechanism for cacheVersion updates.
 * Uses vi.useFakeTimers() to control setTimeout behavior.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { useClusterCacheStore } from '../clusterCache'

describe('clusterCache — live update debounce', () => {
  let store: ReturnType<typeof useClusterCacheStore>

  const CLUSTER_ID = 'test-cluster'
  const SLOT_KEY = 'core/v1/pods/ns:*'
  const DEBOUNCE_MS = 250
  const MAX_WAIT_MS = 3_000

  beforeEach(() => {
    vi.useFakeTimers()
    store = useClusterCacheStore()

    // Create cluster and slot (these bump cacheVersion synchronously)
    store.getOrCreateCluster(CLUSTER_ID, 'test')
    store.getResourceSlot(CLUSTER_ID, SLOT_KEY)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  /** Helper: get current cacheVersion */
  function version(): number {
    return store.cacheVersion
  }

  /** Helper: call updateSlotData with a no-op updater */
  function emitEvent(): void {
    store.updateSlotData(CLUSTER_ID, SLOT_KEY, () => {})
  }

  test('single event flushes after debounce period', () => {
    const before = version()

    emitEvent()

    // Not flushed yet
    expect(version()).toBe(before)

    // Advance past debounce
    vi.advanceTimersByTime(DEBOUNCE_MS)

    expect(version()).toBe(before + 1)
  })

  test('rapid events produce single flush', () => {
    const before = version()

    // Fire 100 events rapidly
    for (let i = 0; i < 100; i++) {
      emitEvent()
    }

    // No flush yet
    expect(version()).toBe(before)

    // Advance past debounce
    vi.advanceTimersByTime(DEBOUNCE_MS)

    // Only one bump
    expect(version()).toBe(before + 1)
  })

  test('max wait forces flush under sustained load', () => {
    const before = version()

    // Send events every 100ms — debounce never triggers (resets each time)
    for (let i = 0; i < 50; i++) {
      emitEvent()
      vi.advanceTimersByTime(100)

      // At 3s mark (i=29, time=3000ms) max wait fires
      if ((i + 1) * 100 === MAX_WAIT_MS) {
        expect(version()).toBe(before + 1)
      }
    }

    // After 5s total: max wait already fired once at 3s
    // Debounce hasn't fired yet (events still coming)
    // Let remaining timers flush
    vi.advanceTimersByTime(DEBOUNCE_MS)

    // Max wait at 3s + debounce after last event = 2 bumps total
    expect(version()).toBe(before + 2)
  })

  test('per-slot isolation: storm on slot A does not delay slot B', () => {
    const SLOT_B = 'core/v1/services/ns:*'
    store.getResourceSlot(CLUSTER_ID, SLOT_B)
    const before = version()

    // Event on slot B
    store.updateSlotData(CLUSTER_ID, SLOT_B, () => {})

    // Storm on slot A (resets slot A's debounce, but NOT slot B's)
    for (let i = 0; i < 10; i++) {
      emitEvent() // slot A
      vi.advanceTimersByTime(50) // 50ms < 250ms debounce
    }

    // At this point: 500ms elapsed since slot B's event.
    // Slot B debounce (250ms) should have fired already.
    // Slot A debounce keeps resetting.
    // cacheVersion should have been bumped by slot B's flush.
    expect(version()).toBeGreaterThanOrEqual(before + 1)

    // Now let slot A's debounce flush too
    vi.advanceTimersByTime(DEBOUNCE_MS)

    expect(version()).toBeGreaterThanOrEqual(before + 2)
  })

  test('bulk sync bypass: no debounce timers during isBulkSyncing', () => {
    const slot = store.getSlotIfExists(CLUSTER_ID, SLOT_KEY)!

    // Start bulk sync
    store.startBulkSync(CLUSTER_ID, SLOT_KEY, 100, 'pods')
    expect(slot.isBulkSyncing).toBe(true)

    const before = version()

    // Events during bulk sync — updateSlotData should NOT schedule timers
    for (let i = 0; i < 10; i++) {
      store.updateSlotData(CLUSTER_ID, SLOT_KEY, () => {})
    }

    // No debounce timer should fire
    vi.advanceTimersByTime(MAX_WAIT_MS + DEBOUNCE_MS)

    // cacheVersion unchanged (no timers were scheduled)
    expect(version()).toBe(before)

    // Verify no timers are set
    expect(slot.versionDebounceTimer).toBeNull()
    expect(slot.versionMaxWaitTimer).toBeNull()
  })

  test('forceRefreshSlot clears pending timers', () => {
    const before = version()

    // Schedule debounce
    emitEvent()
    expect(version()).toBe(before) // not flushed yet

    // Force refresh clears slot + timers, does synchronous cacheVersion++
    store.forceRefreshSlot(CLUSTER_ID, SLOT_KEY)

    const afterRefresh = version()
    expect(afterRefresh).toBe(before + 1) // synchronous bump from forceRefresh

    // Advance time — pending debounce should NOT fire (was cleared)
    vi.advanceTimersByTime(MAX_WAIT_MS)

    expect(version()).toBe(afterRefresh) // no extra bump
  })
})
