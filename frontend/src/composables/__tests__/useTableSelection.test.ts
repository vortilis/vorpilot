/**
 * Unit tests for cross-page selection computeds in useTableSelection.
 *
 * Tests cover:
 * - selectedOnCurrentPage and selectedOnOtherPages computeds
 * - Relationship: selectedCount = selectedOnCurrentPage + selectedOnOtherPages
 * - Page change updates counts correctly
 * - items parameter accepts Ref (not just ComputedRef)
 * - restore focus/selection by namespace-qualified key
 */
import { describe, test, expect } from 'vitest'
import { ref, computed } from 'vue'
import { useTableSelection } from '../useTableSelection'
import { serializeRowRef, FOCUS_RESET_SENTINEL } from '@/stores/tableStateStore'

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

interface TestItem {
  uid: string
  name: string
}

function makeItem(id: number): TestItem {
  return { uid: `uid-${id}`, name: `item-${id}` }
}

/** Create 15 items total, page slice of 5 items starting at startIndex */
function createSelection(startIndex = 0) {
  const allItemsList = Array.from({ length: 15 }, (_, i) => makeItem(i))

  // items is a ref (not computed) to exercise the widened type
  const items = ref(allItemsList.slice(startIndex, startIndex + 5))
  const allItems = computed(() => allItemsList)

  const selection = useTableSelection({
    items,
    allItems,
    getRowKey: (item) => item.uid,
  })

  return { selection, items, allItems, allItemsList }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('useTableSelection cross-page selection', () => {
  test('no selections: both counts are 0', () => {
    const { selection } = createSelection()
    expect(selection.selectedOnCurrentPage.value).toBe(0)
    expect(selection.selectedOnOtherPages.value).toBe(0)
    expect(selection.selectedCount.value).toBe(0)
  })

  test('all selections on current page', () => {
    const { selection } = createSelection()

    // Select 3 items from current page (items 0-4)
    selection.toggleRowSelection('uid-0')
    selection.toggleRowSelection('uid-2')
    selection.toggleRowSelection('uid-4')

    expect(selection.selectedOnCurrentPage.value).toBe(3)
    expect(selection.selectedOnOtherPages.value).toBe(0)
    expect(selection.selectedCount.value).toBe(3)
  })

  test('all selections on other pages', () => {
    const { selection } = createSelection()

    // Select 3 items NOT on current page (items 5-14 are on other pages)
    selection.selectedIds.value.add('uid-7')
    selection.selectedIds.value.add('uid-10')
    selection.selectedIds.value.add('uid-13')

    expect(selection.selectedOnCurrentPage.value).toBe(0)
    expect(selection.selectedOnOtherPages.value).toBe(3)
    expect(selection.selectedCount.value).toBe(3)
  })

  test('mixed selections: current page + other pages', () => {
    const { selection } = createSelection()

    // 2 from current page
    selection.toggleRowSelection('uid-1')
    selection.toggleRowSelection('uid-3')

    // 3 from other pages (directly add to selectedIds)
    selection.selectedIds.value.add('uid-6')
    selection.selectedIds.value.add('uid-9')
    selection.selectedIds.value.add('uid-12')

    expect(selection.selectedOnCurrentPage.value).toBe(2)
    expect(selection.selectedOnOtherPages.value).toBe(3)
    expect(selection.selectedCount.value).toBe(5)
  })

  test('page change updates counts', () => {
    const { selection, items, allItemsList } = createSelection()

    // Select items uid-0, uid-1 (on page 0) and uid-7 (on page 1)
    selection.toggleRowSelection('uid-0')
    selection.toggleRowSelection('uid-1')
    selection.selectedIds.value.add('uid-7')

    expect(selection.selectedOnCurrentPage.value).toBe(2)
    expect(selection.selectedOnOtherPages.value).toBe(1)

    // Switch to page 1 (items 5-9)
    items.value = allItemsList.slice(5, 10)

    expect(selection.selectedOnCurrentPage.value).toBe(1) // uid-7
    expect(selection.selectedOnOtherPages.value).toBe(2) // uid-0, uid-1
  })

  test('selectedCount always equals selectedOnCurrentPage + selectedOnOtherPages', () => {
    const { selection, items, allItemsList } = createSelection()

    // Scenario 1: no selections
    expect(selection.selectedCount.value).toBe(
      selection.selectedOnCurrentPage.value + selection.selectedOnOtherPages.value,
    )

    // Scenario 2: mixed selections
    selection.toggleRowSelection('uid-0')
    selection.toggleRowSelection('uid-3')
    selection.selectedIds.value.add('uid-8')
    selection.selectedIds.value.add('uid-11')

    expect(selection.selectedCount.value).toBe(
      selection.selectedOnCurrentPage.value + selection.selectedOnOtherPages.value,
    )

    // Scenario 3: after page change
    items.value = allItemsList.slice(5, 10)

    expect(selection.selectedCount.value).toBe(
      selection.selectedOnCurrentPage.value + selection.selectedOnOtherPages.value,
    )
  })
})

// ---------------------------------------------------------------------------
// Regression: restore by namespace-qualified key
// ---------------------------------------------------------------------------

describe('useTableSelection restore by namespace-qualified key', () => {
  interface NsItem {
    uid: string
    name: string
    namespace?: string
  }

  // Same deployment name in two namespaces; shop-prod sorted first, as in the
  // issue repro. Matching by bare name would always resolve to 'a' (first hit).
  const rows: NsItem[] = [
    { uid: 'a', name: 'catalog-api', namespace: 'shop-prod' },
    { uid: 'b', name: 'catalog-api', namespace: 'shop-staging' },
  ]

  const key = (i: NsItem) => serializeRowRef(i.namespace, i.name)

  function make() {
    const items = ref<NsItem[]>([...rows])
    return useTableSelection<NsItem>({ items, getRowKey: (i) => i.uid })
  }

  test('restoreFocus resolves the exact namespace, not first-by-sort', () => {
    const s = make()
    s.restoreFocus(serializeRowRef('shop-staging', 'catalog-api'), key)
    expect(s.focusedUid.value).toBe('b')

    s.restoreFocus(serializeRowRef('shop-prod', 'catalog-api'), key)
    expect(s.focusedUid.value).toBe('a')
  })

  test('restoreFocus falls back to first row when key is absent', () => {
    const s = make()
    s.restoreFocus(serializeRowRef('no-such-ns', 'catalog-api'), key)
    expect(s.focusedUid.value).toBe('a')
  })

  test('FOCUS_RESET_SENTINEL and null both focus the first row', () => {
    const s = make()
    s.restoreFocus(FOCUS_RESET_SENTINEL, key)
    expect(s.focusedUid.value).toBe('a')

    s.focusedUid.value = 'b'
    s.restoreFocus(null, key)
    expect(s.focusedUid.value).toBe('a')
  })

  test('restoreSelection selects the exact rows across namespaces', () => {
    const s = make()
    s.restoreSelection([serializeRowRef('shop-staging', 'catalog-api')], key)
    expect([...s.selectedIds.value]).toEqual(['b'])

    s.clearSelection()
    s.restoreSelection(
      [
        serializeRowRef('shop-prod', 'catalog-api'),
        serializeRowRef('shop-staging', 'catalog-api'),
      ],
      key,
    )
    expect([...s.selectedIds.value].sort()).toEqual(['a', 'b'])
  })
})

describe('useTableSelection focusRow (link cells)', () => {
  test('focuses the row like a plain click and keeps the selection', () => {
    const { selection } = createSelection()
    selection.toggleRowSelection('uid-1')

    selection.focusRow('uid-3')

    expect(selection.focusedUid.value).toBe('uid-3')
    expect([...selection.selectedIds.value]).toEqual(['uid-1'])
  })

  test('anchors a later Shift+Click range at the focused row', () => {
    const { selection } = createSelection()
    selection.focusRow('uid-1')

    selection.handleRowClick('uid-3', new MouseEvent('click', { shiftKey: true }))

    expect([...selection.selectedIds.value].sort()).toEqual(['uid-1', 'uid-2', 'uid-3'])
  })
})
