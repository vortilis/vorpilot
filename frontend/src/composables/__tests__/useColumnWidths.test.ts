/**
 * useColumnWidths.test.ts - Unit tests for column width management composable
 *
 * Tests cover:
 * - totalWidth without reservedWidth (default = 0)
 * - totalWidth includes reservedWidth when provided
 * - reservedWidth = 0 when selectable=false
 * - reservedWidth = CHECKBOX_COL_WIDTH when selectable=true
 * - totalWidth reactivity: recalculates when reservedWidth ref changes
 * - totalWidth reactivity: recalculates when columns array changes
 * - CHECKBOX_COL_WIDTH constant sanity check
 *
 * Extension guide:
 *   When adding ROW_ACTIONS_COL_WIDTH or EXPAND_COL_WIDTH:
 *   1. Export the new constant from useColumnWidths.ts
 *   2. Add a describe block: 'with row-actions column'
 *   3. Test: reservedWidth = CHECKBOX + ROW_ACTIONS = expected sum
 *   4. Test: totalWidth includes both reserved widths
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { computed, ref, nextTick } from 'vue'
import { useColumnWidths, CHECKBOX_COL_WIDTH } from '../useColumnWidths'
import type { ServerColumn } from '@/config/columnTypes'

// Mock onMounted — tests run outside component lifecycle
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return { ...actual, onMounted: (fn: () => void) => fn() }
})

// Mock document.documentElement CSS variables (needed for getCssVar)
vi.spyOn(window, 'getComputedStyle').mockReturnValue({
  getPropertyValue: (name: string) => {
    if (name === '--char-width') return '7.5'
    if (name === '--char-width-mono') return '7.8'
    return ''
  },
} as unknown as CSSStyleDeclaration)

// Mock localStorage
import { setupLocalStorageMock, clearStorage } from '@/test/localStorage-mock'
setupLocalStorageMock()

// Mock useDensityStore
vi.mock('@/stores/densityStore', () => ({
  useDensityStore: () => ({ densityVersion: ref(0) }),
}))

function makeCol(key: string): ServerColumn {
  return { key, header: key.toUpperCase(), type: 'text', priority: 0, cellIndex: 0 }
}

function makeItems(count: number): { cells: string[]; namespace?: string }[] {
  return Array.from({ length: count }, (_, i) => ({ cells: [`value-${i}`] }))
}

describe('useColumnWidths', () => {
  beforeEach(() => clearStorage())

  // ------------------------------------------------------------------
  // Core: totalWidth without reservedWidth
  // ------------------------------------------------------------------

  test('totalWidth is sum of column currentWidths when no reservedWidth given', () => {
    const columns = computed(() => [makeCol('name'), makeCol('status'), makeCol('age')])
    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
    })

    const expected = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(expected)
  })

  // ------------------------------------------------------------------
  // Core: totalWidth includes reservedWidth
  // ------------------------------------------------------------------

  test('totalWidth adds reservedWidth to column sum', () => {
    const columns = computed(() => [makeCol('name'), makeCol('age')])
    const reservedWidth = ref(48)

    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
      reservedWidth,
    })

    const dataWidth = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(dataWidth + 48)
  })

  // ------------------------------------------------------------------
  // Integration: selectable=false → reservedWidth=0
  // ------------------------------------------------------------------

  test('reservedWidth=0 when selectable is false → totalWidth equals data columns only', () => {
    const columns = computed(() => [makeCol('name'), makeCol('age')])
    const selectable = ref(false)
    const reservedWidth = computed(() => (selectable.value ? CHECKBOX_COL_WIDTH : 0))

    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
      reservedWidth,
    })

    const dataWidth = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(dataWidth)
    expect(reservedWidth.value).toBe(0)
  })

  // ------------------------------------------------------------------
  // Integration: selectable=true → reservedWidth=CHECKBOX_COL_WIDTH
  // ------------------------------------------------------------------

  test('reservedWidth=CHECKBOX_COL_WIDTH when selectable is true', () => {
    const columns = computed(() => [makeCol('name'), makeCol('age')])
    const selectable = ref(true)
    const reservedWidth = computed(() => (selectable.value ? CHECKBOX_COL_WIDTH : 0))

    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
      reservedWidth,
    })

    const dataWidth = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(dataWidth + CHECKBOX_COL_WIDTH)
    expect(CHECKBOX_COL_WIDTH).toBe(48)
  })

  // ------------------------------------------------------------------
  // Reactivity: totalWidth updates when reservedWidth ref changes
  // ------------------------------------------------------------------

  test('totalWidth recalculates reactively when reservedWidth ref changes', async () => {
    const columns = computed(() => [makeCol('name')])
    const reservedWidth = ref(0)

    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
      reservedWidth,
    })

    const dataWidth = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(dataWidth)

    reservedWidth.value = CHECKBOX_COL_WIDTH
    await nextTick()
    expect(totalWidth.value).toBe(dataWidth + CHECKBOX_COL_WIDTH)
  })

  // ------------------------------------------------------------------
  // Reactivity: totalWidth updates when column count changes
  // ------------------------------------------------------------------

  test('totalWidth recalculates when columns array changes', async () => {
    const rawCols = ref([makeCol('name')])
    const columns = computed(() => rawCols.value)
    const reservedWidth = ref(CHECKBOX_COL_WIDTH)

    const { totalWidth, columnWidths } = useColumnWidths({
      columns,
      items: computed(() => makeItems(0)),
      containerRef: ref(null),
      reservedWidth,
    })

    const widthBefore = totalWidth.value

    rawCols.value = [makeCol('name'), makeCol('age')]
    await nextTick()

    // Extra column → totalWidth should be larger
    expect(totalWidth.value).toBeGreaterThan(widthBefore)
    // Still includes reservedWidth
    const dataWidth = columnWidths.value.reduce((s, cw) => s + cw.currentWidth, 0)
    expect(totalWidth.value).toBe(dataWidth + CHECKBOX_COL_WIDTH)
  })

  // ------------------------------------------------------------------
  // CHECKBOX_COL_WIDTH constant sanity
  // ------------------------------------------------------------------

  test('CHECKBOX_COL_WIDTH exported constant equals 48', () => {
    expect(CHECKBOX_COL_WIDTH).toBe(48)
  })
})
