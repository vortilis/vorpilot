/**
 * Unit tests for useTableCopy composable.
 *
 * Covers copyCellValue, copyRowAsJson, copyFocusedOrSelected
 * including namespace column offset, resolveColumnValue branches, and edge cases.
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, computed } from 'vue'
import { useTableCopy } from '../useTableCopy'

vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
}))

import { copyToClipboard } from '@/utils/clipboard'

const mockedCopy = vi.mocked(copyToClipboard)

function createOptions(overrides?: Partial<Parameters<typeof useTableCopy>[0]>) {
  return {
    columns: ref([
      { key: 'name', header: 'Name', type: 'name' as const, priority: 0, cellIndex: 0 },
      { key: 'status', header: 'Status', type: 'text' as const, priority: 0, cellIndex: 1 },
      { key: 'age', header: 'Age', type: 'date' as const, priority: 0, cellIndex: 2 },
    ]),
    items: ref([
      { uid: 'uid-1', name: 'pod-1', namespace: 'default', cells: ['pod-1', 'Running', '5d'] },
      { uid: 'uid-2', name: 'pod-2', namespace: 'kube-system', cells: ['pod-2', 'Pending', '1h'] },
    ]),
    selectedIds: ref(new Set<string>()),
    focusedUid: ref<string | null>(null),
    showNamespaceColumn: computed(() => false),
    ...overrides,
  }
}

describe('useTableCopy', () => {
  beforeEach(() => {
    mockedCopy.mockClear()
  })

  // ---------------------------------------------------------------------------
  // copyCellValue
  // ---------------------------------------------------------------------------

  describe('copyCellValue', () => {
    test('copies correct cell value by row UID + column index', async () => {
      const { copyCellValue } = useTableCopy(createOptions())

      await copyCellValue('uid-1', 1) // Status column
      expect(mockedCopy).toHaveBeenCalledWith('Running')
    })

    test('returns false for unknown row UID', async () => {
      const { copyCellValue } = useTableCopy(createOptions())

      const result = await copyCellValue('unknown-uid', 0)
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })

    test('handles namespace column (index 0) when showNamespaceColumn=true', async () => {
      const { copyCellValue } = useTableCopy(createOptions({
        showNamespaceColumn: computed(() => true),
      }))

      await copyCellValue('uid-1', 0) // Namespace column
      expect(mockedCopy).toHaveBeenCalledWith('default')
    })

    test('respects cellIndex when columns are reordered', async () => {
      // Columns reordered: Status(cellIndex=1) first, then Age(cellIndex=2)
      const { copyCellValue } = useTableCopy(createOptions({
        columns: ref([
          { key: 'status', header: 'Status', type: 'text' as const, priority: 0, cellIndex: 1 },
          { key: 'age', header: 'Age', type: 'date' as const, priority: 0, cellIndex: 2 },
        ]),
      }))

      await copyCellValue('uid-1', 1) // Age column (visual index 1)
      expect(mockedCopy).toHaveBeenCalledWith('5d') // cells[2], not cells[1]
    })

    test('handles offset when showNamespaceColumn=true (index 1 maps to cells[0])', async () => {
      const { copyCellValue } = useTableCopy(createOptions({
        showNamespaceColumn: computed(() => true),
      }))

      await copyCellValue('uid-1', 1) // Name column (first data column)
      expect(mockedCopy).toHaveBeenCalledWith('pod-1')
    })

    test('returns false when column index is out of bounds', async () => {
      const { copyCellValue } = useTableCopy(createOptions())

      const result = await copyCellValue('uid-1', 99)
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })
  })

  // ---------------------------------------------------------------------------
  // resolveColumnValue branches (tested via copyRowAsJson)
  // ---------------------------------------------------------------------------

  describe('resolveColumnValue', () => {
    test('uses column.getValue when defined', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        columns: ref([
          {
            key: 'custom', header: 'Custom', type: 'text' as const,
            priority: 0, cellIndex: 0,
            getValue: () => 'from-getValue',
          },
        ]),
      }))

      await copyRowAsJson('uid-1')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed).toEqual({ Custom: 'from-getValue' })
    })

    test('uses column.compute when getValue is absent', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        columns: ref([
          {
            key: 'computed', header: 'Computed', type: 'text' as const,
            priority: 0, cellIndex: 0,
            compute: () => 'from-compute',
          },
        ]),
      }))

      await copyRowAsJson('uid-1')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed).toEqual({ Computed: 'from-compute' })
    })

    test('returns empty string when cellIndex is negative', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        columns: ref([
          {
            key: 'virtual', header: 'Virtual', type: 'text' as const,
            priority: 0, cellIndex: -1,
          },
        ]),
      }))

      await copyRowAsJson('uid-1')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed).toEqual({ Virtual: '' })
    })

    test('applies formatCell when defined', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        columns: ref([
          {
            key: 'name', header: 'Name', type: 'name' as const,
            priority: 0, cellIndex: 0,
            formatCell: (v: string) => v.toUpperCase(),
          },
        ]),
      }))

      await copyRowAsJson('uid-1')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed).toEqual({ Name: 'POD-1' })
    })

    test('getValue takes priority over compute', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        columns: ref([
          {
            key: 'both', header: 'Both', type: 'text' as const,
            priority: 0, cellIndex: 0,
            getValue: () => 'from-getValue',
            compute: () => 'from-compute',
          },
        ]),
      }))

      await copyRowAsJson('uid-1')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed).toEqual({ Both: 'from-getValue' })
    })
  })

  // ---------------------------------------------------------------------------
  // copyRowAsJson
  // ---------------------------------------------------------------------------

  describe('copyRowAsJson', () => {
    test('produces correct JSON with column headers as keys', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions())

      await copyRowAsJson('uid-1')
      const expected = JSON.stringify({ Name: 'pod-1', Status: 'Running', Age: '5d' }, null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('includes namespace when showNamespaceColumn=true', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        showNamespaceColumn: computed(() => true),
      }))

      await copyRowAsJson('uid-1')
      const expected = JSON.stringify({
        Namespace: 'default', Name: 'pod-1', Status: 'Running', Age: '5d',
      }, null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('returns false for unknown row UID', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions())

      const result = await copyRowAsJson('unknown-uid')
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })

    test('handles row with missing namespace gracefully', async () => {
      const { copyRowAsJson } = useTableCopy(createOptions({
        items: ref([
          { uid: 'uid-no-ns', name: 'cm-1', cells: ['cm-1', 'Active', '2d'] },
        ]),
        showNamespaceColumn: computed(() => true),
      }))

      await copyRowAsJson('uid-no-ns')
      const parsed = JSON.parse(mockedCopy.mock.calls[0][0] as string)
      expect(parsed.Namespace).toBe('')
    })
  })

  // ---------------------------------------------------------------------------
  // copyFocusedOrSelected
  // ---------------------------------------------------------------------------

  describe('copyFocusedOrSelected', () => {
    test('copies focused row when no selection', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        focusedUid: ref<string | null>('uid-1'),
      }))

      await copyFocusedOrSelected()
      const expected = JSON.stringify({ Name: 'pod-1', Status: 'Running', Age: '5d' }, null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('copies selected rows as JSON array', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        selectedIds: ref(new Set(['uid-1', 'uid-2'])),
      }))

      await copyFocusedOrSelected()
      const expected = JSON.stringify([
        { Name: 'pod-1', Status: 'Running', Age: '5d' },
        { Name: 'pod-2', Status: 'Pending', Age: '1h' },
      ], null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('returns false when no focus and no selection', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions())

      const result = await copyFocusedOrSelected()
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })

    test('respects cellIndex when columns are reordered', async () => {
      // Columns reordered: Age(cellIndex=2) comes first, then Name(cellIndex=0)
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        columns: ref([
          { key: 'age', header: 'Age', type: 'date' as const, priority: 0, cellIndex: 2 },
          { key: 'name', header: 'Name', type: 'name' as const, priority: 0, cellIndex: 0 },
        ]),
        focusedUid: ref<string | null>('uid-1'),
      }))

      await copyFocusedOrSelected()
      // Age should get cells[2]='5d', Name should get cells[0]='pod-1'
      const expected = JSON.stringify({ Age: '5d', Name: 'pod-1' }, null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('prefers selection over focus when both exist', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        focusedUid: ref<string | null>('uid-1'),
        selectedIds: ref(new Set(['uid-2'])),
      }))

      await copyFocusedOrSelected()
      // Should copy uid-2 (selected), not uid-1 (focused)
      const expected = JSON.stringify([
        { Name: 'pod-2', Status: 'Pending', Age: '1h' },
      ], null, 2)
      expect(mockedCopy).toHaveBeenCalledWith(expected)
    })

    test('returns false when focusedUid does not match any item', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        focusedUid: ref<string | null>('nonexistent-uid'),
      }))

      const result = await copyFocusedOrSelected()
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })

    test('returns false when selected UIDs do not match any items', async () => {
      const { copyFocusedOrSelected } = useTableCopy(createOptions({
        selectedIds: ref(new Set(['nonexistent-uid'])),
      }))

      const result = await copyFocusedOrSelected()
      expect(result).toBe(false)
      expect(mockedCopy).not.toHaveBeenCalled()
    })
  })

  // ---------------------------------------------------------------------------
  // CSV: every filtered row (all pages), every column (hidden ones too)
  // ---------------------------------------------------------------------------

  describe('CSV', () => {
    const all = [
      { key: 'name', header: 'Name', type: 'name' as const, priority: 0, cellIndex: 0 },
      { key: 'status', header: 'Status', type: 'text' as const, priority: 0, cellIndex: 1 },
      { key: 'namespace', header: 'NAMESPACE', type: 'text' as const, priority: 0, cellIndex: 3 },
      { key: 'age', header: 'Age', type: 'date' as const, priority: 0, cellIndex: 2 }, // hidden in the table
      { key: 'spark', header: 'CPU', type: 'text' as const, priority: 0, cellIndex: -1, component: {} as never },
    ]
    const rows = [
      { uid: 'uid-1', name: 'pod-1', namespace: 'default', cells: ['pod-1', 'Running', '5d', 'default'] },
      { uid: 'uid-2', name: 'pod-2', namespace: 'kube-system', cells: ['pod-2', 'Pending, retrying', '1h', 'kube-system'] },
      { uid: 'uid-3', name: 'pod-3', namespace: 'default', cells: ['pod-3', 'Running', '2m', 'default'] },
    ]

    function csvOptions(selected: string[] = []) {
      return createOptions({
        // The page shows one row; CSV must not stop there.
        items: ref([rows[0]]),
        allItems: ref(rows),
        allColumns: ref(all),
        namespaced: ref(true),
        selectedIds: ref(new Set(selected)),
      })
    }

    test('takes every filtered row and every text column, hidden ones too, with Namespace first', () => {
      const { csvTable, csvRowCount } = useTableCopy(csvOptions())
      expect(csvRowCount()).toBe(3)
      // No creation time on these rows: the age cell as read.
      expect(csvTable()).toEqual([
        ['Namespace', 'Name', 'Status', 'Created'],
        ['default', 'pod-1', 'Running', '5d'],
        ['kube-system', 'pod-2', 'Pending, retrying', '1h'],
        ['default', 'pod-3', 'Running', '2m'],
      ])
    })

    test('writes the creation time for the age column, not the stale relative cell', () => {
      const created = new Date('2026-11-20T10:00:00Z')
      const { csvTable } = useTableCopy(createOptions({
        allItems: ref([{ ...rows[0], creationTimestamp: created }]), allColumns: ref(all), namespaced: ref(false),
      }))
      expect(csvTable()[1]).toEqual(['pod-1', 'Running', 'default', '2026-11-20T10:00:00.000Z'])
    })

    test('takes only the selected rows when there is a selection, on any page', () => {
      const { csvTable, csvRowCount } = useTableCopy(csvOptions(['uid-3', 'uid-2']))
      expect(csvRowCount()).toBe(2)
      expect(csvTable().slice(1).map(r => r[1])).toEqual(['pod-2', 'pod-3'])
    })

    test('copies RFC 4180 text without a BOM', async () => {
      const { copyAsCsv } = useTableCopy(csvOptions(['uid-2']))
      await copyAsCsv()
      expect(mockedCopy).toHaveBeenCalledWith('Namespace,Name,Status,Created\r\nkube-system,pod-2,"Pending, retrying",1h')
    })

    test('a cluster-scoped resource gets no Namespace column', () => {
      const { csvTable } = useTableCopy(createOptions({ allColumns: ref(all.slice(0, 2)), allItems: ref(rows.slice(0, 1)), namespaced: ref(false) }))
      expect(csvTable()).toEqual([['Name', 'Status'], ['pod-1', 'Running']])
    })
  })
})
