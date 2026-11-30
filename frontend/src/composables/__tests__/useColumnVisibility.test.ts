/**
 * useColumnVisibility.test.ts - Unit tests for column visibility composable
 *
 * Tests cover:
 * - Default visibility (all visible)
 * - Toggle hide/show
 * - Pinned columns cannot be hidden
 * - menuItems (excludes pinned, reflects visible state)
 * - localStorage persistence
 * - resetVisibility
 * - Storage key change reloads
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { computed, ref, nextTick } from 'vue'
import { useColumnVisibility } from '../useColumnVisibility'
import { col } from '@/test/fixtures/column'
import { setupLocalStorageMock, storage } from '@/test/localStorage-mock'

// Mock onMounted — tests run outside component lifecycle
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    onMounted: (fn: () => void) => fn(),
  }
})

// Mock localStorage
setupLocalStorageMock()

describe('useColumnVisibility', () => {
  beforeEach(() => {
    storage.clear()
  })

  test('all visible by default', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns } = useColumnVisibility(columns, ref('pods'), ['name'])

    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
  })

  test('toggle hide — column excluded from visibleColumns', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns, toggleColumn } = useColumnVisibility(columns, ref('pods'), ['name'])

    toggleColumn('status')
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'age'])
  })

  test('toggle show — column re-included after second toggle', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns, toggleColumn } = useColumnVisibility(columns, ref('pods'), ['name'])

    toggleColumn('status')
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'age'])

    toggleColumn('status')
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
  })

  test('pinned column cannot be hidden', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns, toggleColumn } = useColumnVisibility(columns, ref('pods'), ['name'])

    toggleColumn('name')
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
  })

  test('menuItems excludes pinned columns', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { menuItems } = useColumnVisibility(columns, ref('pods'), ['name'])

    const keys = menuItems.value.map(i => i.key)
    expect(keys).not.toContain('name')
    expect(keys).toEqual(['status', 'age'])
  })

  test('menuItems reflects hidden state', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { menuItems, toggleColumn } = useColumnVisibility(columns, ref('pods'), ['name'])

    toggleColumn('status')

    const statusItem = menuItems.value.find(i => i.key === 'status')
    const ageItem = menuItems.value.find(i => i.key === 'age')
    expect(statusItem?.visible).toBe(false)
    expect(ageItem?.visible).toBe(true)
  })

  test('persistence — toggle saves to localStorage', () => {
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { toggleColumn } = useColumnVisibility(columns, ref('pods'), ['name'])

    toggleColumn('status')
    expect(storage.get('vorp:columnHidden:pods')).toBe(JSON.stringify(['status']))

    // Toggle back — empty set removes from storage
    toggleColumn('status')
    expect(storage.has('vorp:columnHidden:pods')).toBe(false)
  })

  test('persistence — loads hidden keys from localStorage', () => {
    storage.set('vorp:columnHidden:pods', JSON.stringify(['status']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns } = useColumnVisibility(columns, ref('pods'), ['name'])

    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'age'])
  })

  test('resetVisibility — shows all and clears storage', () => {
    storage.set('vorp:columnHidden:pods', JSON.stringify(['status', 'age']))

    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns, resetVisibility } = useColumnVisibility(columns, ref('pods'), ['name'])

    // Initially hidden
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name'])

    resetVisibility()
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'status', 'age'])
    expect(storage.has('vorp:columnHidden:pods')).toBe(false)
  })

  test('storageKey change loads different hidden keys', async () => {
    storage.set('vorp:columnHidden:pods', JSON.stringify(['status']))
    storage.set('vorp:columnHidden:services', JSON.stringify(['age']))

    const storageKey = ref('pods')
    const columns = computed(() => [col('name', 0), col('status', 1), col('age', 2)])
    const { visibleColumns } = useColumnVisibility(columns, storageKey, ['name'])

    // pods: status hidden
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'age'])

    // Switch to services: age hidden
    storageKey.value = 'services'
    await nextTick()
    expect(visibleColumns.value.map(c => c.key)).toEqual(['name', 'status'])
  })
})
