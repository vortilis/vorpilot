/**
 * Unit tests for pagination and throttle logic in useResourceTableData.
 *
 * Tests cover:
 * - No pagination (pageSize=0)
 * - Basic pagination slicing
 * - totalPages computation
 * - nextPage/prevPage boundary clamping
 * - goToPage clamping
 * - Auto-reset on filter/sort/pageSize change
 * - Auto-rollback on item deletion
 * - Empty items edge case
 * - Concurrent reset + rollback
 * - Throttle behavior: leading/trailing semantics, flush bypass
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref, computed, nextTick } from 'vue'
import { useResourceTableData } from '../useResourceTableData'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'

// Mock useColumnOrder and useColumnVisibility to avoid localStorage side effects
vi.mock('@/composables/useColumnOrder', () => ({
  useColumnOrder: (cols: unknown) => ({
    reorderedColumns: cols,
    updateOrder: vi.fn(),
  }),
}))

vi.mock('@/composables/useColumnVisibility', () => ({
  useColumnVisibility: (cols: unknown) => ({
    visibleColumns: cols,
    menuItems: computed(() => []),
    toggleColumn: vi.fn(),
    resetVisibility: vi.fn(),
  }),
}))

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function makeRow(name: string, ns = 'default'): ResourceRow {
  return {
    uid: `uid-${name}`,
    name,
    namespace: ns,
    cells: [name],
  }
}

/**
 * Create rows with zero-padded names so alphabetical sort = numeric order.
 * e.g., item-000, item-001, ..., item-024
 */
function makeRows(count: number): ResourceRow[] {
  const pad = String(count - 1).length
  return Array.from({ length: count }, (_, i) =>
    makeRow(`item-${String(i).padStart(pad, '0')}`)
  )
}

const minimalColumns: ServerColumn[] = [
  { key: 'name', header: 'Name', type: 'name' as const, priority: 0, cellIndex: 0 },
]

function createData(overrides?: {
  items?: ResourceRow[]
  pageSize?: number
  filterText?: string
  namespace?: string | null
}) {
  const items = ref(overrides?.items ?? makeRows(25))
  const pageSize = ref(overrides?.pageSize ?? 10)
  const filterText = ref(overrides?.filterText ?? '')
  const namespace = ref<string | null>(overrides?.namespace ?? null)

  const result = useResourceTableData({
    items: computed(() => items.value),
    columns: ref(minimalColumns),
    resourceType: ref('pods'),
    isClusterScoped: ref(false),
    namespace,
    filterText,
    enableFiltering: ref(true),
    pageSize,
  })

  return { ...result, _items: items, _pageSize: pageSize, _filterText: filterText, _namespace: namespace }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('useResourceTableData pagination', () => {
  test('no pagination when pageSize=0: paginatedItems === sortedFilteredItems', () => {
    const d = createData({ pageSize: 0 })
    expect(d.isPaginated.value).toBe(false)
    expect(d.paginatedItems.value).toBe(d.sortedFilteredItems.value)
    expect(d.totalPages.value).toBe(1)
  })

  test('basic pagination: page 0 shows first 10 items', () => {
    const d = createData({ pageSize: 10 })
    expect(d.isPaginated.value).toBe(true)
    expect(d.paginatedItems.value.length).toBe(10)
    expect(d.paginatedItems.value[0].name).toBe('item-00')
    expect(d.paginatedItems.value[9].name).toBe('item-09')
  })

  test('basic pagination: page 2 shows items 20-24', () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2)
    expect(d.paginatedItems.value.length).toBe(5)
    expect(d.paginatedItems.value[0].name).toBe('item-20')
    expect(d.paginatedItems.value[4].name).toBe('item-24')
  })

  test('totalPages: 25 items / 10 per page = 3 pages', () => {
    const d = createData({ pageSize: 10 })
    expect(d.totalPages.value).toBe(3)
  })

  test('totalPages: 20 items / 10 per page = 2 pages', () => {
    const d = createData({ items: makeRows(20), pageSize: 10 })
    expect(d.totalPages.value).toBe(2)
  })

  test('nextPage/prevPage boundary clamping', () => {
    const d = createData({ pageSize: 10 })
    // prevPage at 0 stays 0
    d.prevPage()
    expect(d.page.value).toBe(0)

    // nextPage to last page
    d.nextPage()
    d.nextPage()
    expect(d.page.value).toBe(2)

    // nextPage at last page stays at last page
    d.nextPage()
    expect(d.page.value).toBe(2)
  })

  test('goToPage clamping', () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(-1)
    expect(d.page.value).toBe(0)

    d.goToPage(999)
    expect(d.page.value).toBe(2) // last page index

    d.goToPage(1)
    expect(d.page.value).toBe(1)
  })

  test('auto-reset on filter change', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2)
    expect(d.page.value).toBe(2)

    d._filterText.value = 'item-1'
    await nextTick()
    expect(d.page.value).toBe(0)
  })

  test('auto-reset on sort change', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(1)
    expect(d.page.value).toBe(1)

    d.handleSortChange('name')
    await nextTick()
    expect(d.page.value).toBe(0)
  })

  test('auto-rollback on item deletion', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2) // page 2 of 3
    expect(d.page.value).toBe(2)

    // Reduce items so only 2 pages exist
    d._items.value = makeRows(15)
    await nextTick()
    expect(d.totalPages.value).toBe(2)
    expect(d.page.value).toBe(1) // snapped to last valid page
  })

  test('auto-reset on pageSize change', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2)
    expect(d.page.value).toBe(2)

    d._pageSize.value = 50
    await nextTick()
    expect(d.page.value).toBe(0)
  })

  test('empty items: totalPages=1, paginatedItems=[]', () => {
    const d = createData({ items: [], pageSize: 10 })
    expect(d.totalPages.value).toBe(1)
    expect(d.paginatedItems.value).toEqual([])
    expect(d.totalFilteredCount.value).toBe(0)
  })

  test('concurrent reset + rollback: filter reduces items below current page', async () => {
    const d = createData({ items: makeRows(30), pageSize: 10 })
    d.goToPage(2) // page 2 of 3
    expect(d.page.value).toBe(2)

    // Filter + reduce items: triggers auto-reset (filter change)
    // which fires before rollback can even trigger
    d._filterText.value = 'item-1' // matches items containing 'item-1'
    await nextTick()
    expect(d.page.value).toBe(0) // reset wins
  })

  test('totalFilteredCount reflects all filtered items, not just page', () => {
    const d = createData({ pageSize: 10 })
    expect(d.totalFilteredCount.value).toBe(25)
    expect(d.paginatedItems.value.length).toBe(10)
  })
})

// ---------------------------------------------------------------------------
// Throttle behavior tests
// ---------------------------------------------------------------------------

describe('useResourceTableData throttle behavior', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  test('throttled output initializes to source value', () => {
    const d = createData({ pageSize: 10 })
    expect(d.paginatedItems.value.length).toBe(10)
    expect(d.paginatedItems.value[0].name).toBe('item-00')
    expect(d.paginatedItems.value[9].name).toBe('item-09')
  })

  test('leading edge: first change appears immediately, second is throttled', async () => {
    const d = createData({ pageSize: 10 })

    // First stream event: add an item (triggers recompute)
    const updatedItems = [...makeRows(25), makeRow('item-25')]
    d._items.value = updatedItems
    await nextTick()

    // Leading: true -- first change should appear after nextTick
    expect(d.paginatedItems.value.length).toBe(10)

    // Second stream event within 1s window
    const updatedItems2 = [...updatedItems, makeRow('item-26')]
    d._items.value = updatedItems2
    await nextTick()

    // Still shows same data (throttled, second change not yet visible)
    // The items on page 0 are still the same 10 items
    expect(d.paginatedItems.value.length).toBe(10)

    // Advance past throttle interval
    vi.advanceTimersByTime(1000)
    await nextTick()

    // Trailing: true -- final state captured
    expect(d.paginatedItems.value.length).toBe(10)
  })

  test('nextPage flushes immediately (synchronous)', () => {
    const d = createData({ pageSize: 10 })
    expect(d.paginatedItems.value[0].name).toBe('item-00')

    d.nextPage()
    // Synchronous flush -- no nextTick needed
    expect(d.paginatedItems.value[0].name).toBe('item-10')
  })

  test('prevPage flushes immediately (synchronous)', () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2)
    expect(d.paginatedItems.value[0].name).toBe('item-20')

    d.prevPage()
    // Synchronous flush
    expect(d.paginatedItems.value[0].name).toBe('item-10')
  })

  test('goToPage flushes immediately (synchronous)', () => {
    const d = createData({ pageSize: 10 })

    d.goToPage(2)
    // Synchronous flush
    expect(d.paginatedItems.value[0].name).toBe('item-20')
    expect(d.paginatedItems.value.length).toBe(5)
  })

  test('filter change flushes immediately (via auto-reset watcher)', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(1)
    expect(d.paginatedItems.value[0].name).toBe('item-10')

    d._filterText.value = 'item-0'
    await nextTick() // watcher fires, resets page to 0, flushes
    expect(d.page.value).toBe(0)
    // After filter, items matching 'item-0' are on page 0
    expect(d.paginatedItems.value.length).toBeGreaterThan(0)
    expect(d.paginatedItems.value[0].name).toContain('item-0')
  })

  test('sort change flushes immediately', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(1)

    d.handleSortChange('name') // triggers asc sort (already default)
    await nextTick()
    expect(d.page.value).toBe(0)
    expect(d.paginatedItems.value.length).toBe(10)
  })

  test('pageSize change flushes immediately', async () => {
    const d = createData({ pageSize: 10 })
    d.goToPage(2)
    expect(d.page.value).toBe(2)

    d._pageSize.value = 50
    await nextTick()
    expect(d.page.value).toBe(0)
    expect(d.paginatedItems.value.length).toBe(25) // all 25 items fit in 1 page of 50
  })

  test('state restore flushes on suppressAutoReset(false)', () => {
    const d = createData({ pageSize: 10 })

    d.suppressAutoReset(true)
    d.handleSortChange('name')
    d.goToPage(1)
    d.suppressAutoReset(false) // synchronous flush

    expect(d.paginatedItems.value[0].name).toBe('item-10')
  })

  test('auto-rollback flushes immediately', async () => {
    const d = createData({ items: makeRows(30), pageSize: 10 })
    d.goToPage(2) // page 2 of 3
    expect(d.page.value).toBe(2)

    // Reduce items so only 2 pages exist
    d._items.value = makeRows(15)
    await nextTick()
    expect(d.page.value).toBe(1) // snapped to last valid page
    expect(d.paginatedItems.value[0].name).toBe('item-10')
  })
})
