/**
 * Tests for useTableKeyboard composable.
 *
 * Covers all keyboard handlers:
 *   - Navigation: moveDown, moveUp, pageDown, pageUp, first, last
 *   - Actions: open, toggleSelect, selectAll
 *   - ESC cascade: filter -> selection -> drilldown exit -> advanced -> propagate
 *   - Drilldown (Shift+Enter)
 *   - Horizontal scroll
 *   - Copy
 *
 * Uses the same useKeyboardLayer mock pattern as useGlobalKeyboard.test.ts:
 * capture handlers from useKeyboardLayer, then invoke hotkey IDs directly.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, computed } from 'vue'

// ─────────────────────────────────────────────────────────────────────────
// Mocks - set up before importing the composable
// ─────────────────────────────────────────────────────────────────────────

// Captured handlers from useKeyboardLayer (same pattern as useGlobalKeyboard.test.ts)
let capturedHandlers: Record<string, () => boolean | void> = {}

vi.mock('@/composables/keyboard/useKeyboardLayer', () => ({
  useKeyboardLayer: (options: { handlers: Record<string, () => boolean | void> }) => {
    capturedHandlers = options.handlers
    return { enable: vi.fn(), disable: vi.fn(), isRegistered: () => true }
  },
}))

// Import after mocks
import { useTableKeyboard } from '../useTableKeyboard'

// ─────────────────────────────────────────────────────────────────────────
// Test helpers
// ─────────────────────────────────────────────────────────────────────────

function createMockTable(selectedCountValue = 0, focusedUidValue: string | null = null) {
  return {
    focusedUid: ref(focusedUidValue),
    moveFocus: vi.fn(),
    goToFirst: vi.fn(),
    goToLast: vi.fn(),
    toggleFocusedSelection: vi.fn(),
    openFocusedItem: vi.fn(),
    selectAll: vi.fn(),
    clearSelection: vi.fn(),
    selectedCount: computed(() => selectedCountValue),
    scrollHorizontal: vi.fn(),
    nextPage: vi.fn(),
    prevPage: vi.fn(),
  }
}

// ─────────────────────────────────────────────────────────────────────────
// Tests: Navigation handlers
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard navigation', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('moveDown calls goToFirst when no focus', () => {
    const table = createMockTable(0, null)
    useTableKeyboard({ table })

    const result = capturedHandlers['table.moveDown']()
    expect(table.goToFirst).toHaveBeenCalledOnce()
    expect(table.moveFocus).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('moveDown calls moveFocus(1) when focused', () => {
    const table = createMockTable(0, 'uid-5')
    useTableKeyboard({ table })

    const result = capturedHandlers['table.moveDown']()
    expect(table.moveFocus).toHaveBeenCalledWith(1)
    expect(table.goToFirst).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('moveUp calls goToLast when no focus', () => {
    const table = createMockTable(0, null)
    useTableKeyboard({ table })

    const result = capturedHandlers['table.moveUp']()
    expect(table.goToLast).toHaveBeenCalledOnce()
    expect(table.moveFocus).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('moveUp calls moveFocus(-1) when focused', () => {
    const table = createMockTable(0, 'uid-3')
    useTableKeyboard({ table })

    const result = capturedHandlers['table.moveUp']()
    expect(table.moveFocus).toHaveBeenCalledWith(-1)
    expect(table.goToLast).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('pageDown calls moveFocus(10)', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.pageDown']()
    expect(table.moveFocus).toHaveBeenCalledWith(10)
    expect(result).toBe(true)
  })

  test('pageUp calls moveFocus(-10)', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.pageUp']()
    expect(table.moveFocus).toHaveBeenCalledWith(-10)
    expect(result).toBe(true)
  })

  test('first calls goToFirst', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.first']()
    expect(table.goToFirst).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('last calls goToLast', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.last']()
    expect(table.goToLast).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: Action handlers
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard actions', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('open calls openFocusedItem', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.open']()
    expect(table.openFocusedItem).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('toggleSelect calls toggleFocusedSelection', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.toggleSelect']()
    expect(table.toggleFocusedSelection).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('selectAll calls selectAll', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.selectAll']()
    expect(table.selectAll).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: table.escape cascade
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard ESC cascade', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('calls onExitDrilldown when no filter and no selection active', () => {
    const onClearFilter = vi.fn(() => false)
    const onExitDrilldown = vi.fn(() => true)
    const onClearAdvancedFilters = vi.fn(() => true)

    useTableKeyboard({
      table: createMockTable(0),
      onClearFilter,
      onExitDrilldown,
      onClearAdvancedFilters,
    })

    const result = capturedHandlers['table.escape']()
    expect(onClearFilter).toHaveBeenCalledOnce()
    expect(onExitDrilldown).toHaveBeenCalledOnce()
    expect(onClearAdvancedFilters).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('clears selection before calling onExitDrilldown', () => {
    const table = createMockTable(3) // 3 selected
    const onExitDrilldown = vi.fn(() => true)

    useTableKeyboard({
      table,
      onExitDrilldown,
    })

    const result = capturedHandlers['table.escape']()
    expect(table.clearSelection).toHaveBeenCalledOnce()
    expect(onExitDrilldown).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('falls through to onClearAdvancedFilters when onExitDrilldown returns false', () => {
    const onExitDrilldown = vi.fn(() => false)
    const onClearAdvancedFilters = vi.fn(() => true)

    useTableKeyboard({
      table: createMockTable(0),
      onExitDrilldown,
      onClearAdvancedFilters,
    })

    const result = capturedHandlers['table.escape']()
    expect(onExitDrilldown).toHaveBeenCalledOnce()
    expect(onClearAdvancedFilters).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('propagates (returns false) when all callbacks return false or absent', () => {
    const onClearFilter = vi.fn(() => false)
    const onExitDrilldown = vi.fn(() => false)
    const onClearAdvancedFilters = vi.fn(() => false)

    useTableKeyboard({
      table: createMockTable(0),
      onClearFilter,
      onExitDrilldown,
      onClearAdvancedFilters,
    })

    const result = capturedHandlers['table.escape']()
    expect(result).toBe(false)
  })

  test('skips onExitDrilldown when not provided (backward compat)', () => {
    const onClearAdvancedFilters = vi.fn(() => true)

    useTableKeyboard({
      table: createMockTable(0),
      onClearAdvancedFilters,
    })

    const result = capturedHandlers['table.escape']()
    expect(onClearAdvancedFilters).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('stops at onClearFilter when it returns true', () => {
    const onClearFilter = vi.fn(() => true)
    const onExitDrilldown = vi.fn(() => true)

    useTableKeyboard({
      table: createMockTable(0),
      onClearFilter,
      onExitDrilldown,
    })

    const result = capturedHandlers['table.escape']()
    expect(onClearFilter).toHaveBeenCalledOnce()
    expect(onExitDrilldown).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: Drilldown (Shift+Enter)
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard drilldown', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('calls onDrilldown when row is focused', () => {
    const table = createMockTable(0, 'uid-2')
    const onDrilldown = vi.fn()
    useTableKeyboard({ table, onDrilldown })

    const result = capturedHandlers['table.drilldown']()
    expect(onDrilldown).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('returns false when no row is focused', () => {
    const table = createMockTable(0, null)
    const onDrilldown = vi.fn()
    useTableKeyboard({ table, onDrilldown })

    const result = capturedHandlers['table.drilldown']()
    expect(onDrilldown).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: Horizontal scroll
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard scroll', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('scrollLeft calls scrollHorizontal(-100)', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.scrollLeft']()
    expect(table.scrollHorizontal).toHaveBeenCalledWith(-100)
    expect(result).toBe(true)
  })

  test('scrollRight calls scrollHorizontal(100)', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.scrollRight']()
    expect(table.scrollHorizontal).toHaveBeenCalledWith(100)
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: Pagination
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard pagination', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('table.nextPage calls nextPage', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.nextPage']()
    expect(table.nextPage).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('table.prevPage calls prevPage', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.prevPage']()
    expect(table.prevPage).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: Copy
// ─────────────────────────────────────────────────────────────────────────

describe('useTableKeyboard copy', () => {
  beforeEach(() => {
    capturedHandlers = {}
  })

  test('calls onCopy and returns its result', () => {
    const table = createMockTable()
    const onCopy = vi.fn(() => true)
    useTableKeyboard({ table, onCopy })

    const result = capturedHandlers['table.copy']()
    expect(onCopy).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('returns false when onCopy not provided', () => {
    const table = createMockTable()
    useTableKeyboard({ table })

    const result = capturedHandlers['table.copy']()
    expect(result).toBe(false)
  })
})
