/**
 * useColumnOrder.test.ts - Unit tests for column reorder composable
 *
 * Tests cover:
 * - Default order (no user preference)
 * - User-defined reorder with pinned columns
 * - New/deleted columns handling
 * - updateOrder / resetOrder
 * - Storage key changes
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { computed, ref, nextTick } from 'vue'
import { useColumnOrder } from '../useColumnOrder'
import { col } from '@/test/fixtures/column'
import { setupLocalStorageMock, storage } from '@/test/localStorage-mock'

// Mock onMounted — tests run outside component lifecycle
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    onMounted: (fn: () => void) => fn(), // execute immediately
  }
})

// Mock localStorage
setupLocalStorageMock()

describe('useColumnOrder', () => {
  beforeEach(() => {
    storage.clear()
  })

  test('without saved order — columns unchanged', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns } = useColumnOrder(columns, ref('pods'), ['name'])

    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
  })

  test('with user order — reorderable columns reordered, pinned stay first', () => {
    // Pre-set storage
    storage.set('vorp:columnOrder:pods', JSON.stringify(['age', 'status']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns } = useColumnOrder(columns, ref('pods'), ['name'])

    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])
  })

  test('new column not in userOrder — inserted after pinned, before user-ordered', () => {
    storage.set('vorp:columnOrder:pods', JSON.stringify(['status', 'age']))

    const columns = computed(() => [
      col('name', 0),
      col('status', 1),
      col('age', 2),
      col('restarts', 3), // new column
    ])
    const { reorderedColumns } = useColumnOrder(columns, ref('pods'), ['name'])

    expect(reorderedColumns.value.map(c => c.key)).toEqual([
      'name',
      'restarts', // new column after pinned, before user-ordered
      'status',
      'age',
    ])
  })

  test('deleted column in userOrder — skipped', () => {
    storage.set('vorp:columnOrder:pods', JSON.stringify(['age', 'deleted_col', 'status']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns } = useColumnOrder(columns, ref('pods'), ['name'])

    // 'deleted_col' silently skipped
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])
  })

  test('pinned columns always first, not affected by userOrder', () => {
    // Even if userOrder mentions 'name', it should not appear twice or move
    storage.set('vorp:columnOrder:pods', JSON.stringify(['age', 'name', 'status']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns } = useColumnOrder(columns, ref('pods'), ['name'])

    // 'name' is pinned, so the userOrder entry for 'name' is ignored (not in reorderableMap)
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])
  })

  test('updateOrder applies new order and persists', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns, updateOrder } = useColumnOrder(columns, ref('pods'), ['name'])

    // Initially default
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])

    // Apply reorder
    updateOrder(['age', 'status'])
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])

    // Verify persisted
    expect(storage.get('vorp:columnOrder:pods')).toBe(JSON.stringify(['age', 'status']))
  })

  test('resetOrder reverts to default and removes from storage', () => {
    storage.set('vorp:columnOrder:pods', JSON.stringify(['age', 'status']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns, resetOrder } = useColumnOrder(columns, ref('pods'), ['name'])

    // Initially reordered
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])

    // Reset
    resetOrder()
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])

    // Verify removed from storage
    expect(storage.has('vorp:columnOrder:pods')).toBe(false)
  })

  test('storageKey change loads different order', async () => {
    storage.set('vorp:columnOrder:pods', JSON.stringify(['age', 'status']))
    storage.set('vorp:columnOrder:services', JSON.stringify(['status', 'age']))

    const storageKey = ref('pods')
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { reorderedColumns } = useColumnOrder(columns, storageKey, ['name'])

    // pods order
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'age', 'status'])

    // Switch to services
    storageKey.value = 'services'
    await nextTick()
    expect(reorderedColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
  })
})
