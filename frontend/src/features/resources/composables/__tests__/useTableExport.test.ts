/**
 * useTableExport.test.ts — the table's rows saved as CSV or JSON under the
 * resource's name and the time, with the titles that say how many rows went
 * and which format failed; the text made inside the save's guard.
 */
import { describe, expect, it, vi } from 'vitest'
import { computed } from 'vue'

const { saveFile } = vi.hoisted(() => ({
  saveFile: vi.fn(async (_name: string, _text: () => string, _titles: { done: string; failed: string }) => true),
}))
vi.mock('@/composables/useFileExport', () => ({ useFileExport: () => ({ saveFile }) }))

import { useTableExport } from '../useTableExport'
import { toCsvFile, toJsonFile } from '@/lib/tableCsv'

const rows = [['Name', 'Status'], ['web-1', 'Running'], ['web-2', 'Pending']]

describe('useTableExport', () => {
  it('saves CSV and JSON under the resource and the time, saying how many rows', async () => {
    const { exportRows } = useTableExport({ resourceType: computed(() => 'apps.deployments'), table: () => rows })
    await exportRows('csv')
    await exportRows('json')
    const [csv, json] = saveFile.mock.calls
    expect(csv[0]).toMatch(/^deployments-\d{8}-\d{6}\.csv$/)
    expect(csv[1]()).toBe(toCsvFile(rows))
    expect(csv[2]).toEqual({ done: 'Exported 2 row(s) to CSV', failed: 'CSV export failed' })
    expect(json[0]).toMatch(/^deployments-\d{8}-\d{6}\.json$/)
    expect(json[1]()).toBe(toJsonFile(rows))
    expect(json[2]).toEqual({ done: 'Exported 2 row(s) to JSON', failed: 'JSON export failed' })
  })
})
