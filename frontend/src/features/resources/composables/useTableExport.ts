/**
 * useTableExport — saves the resource table's rows as a CSV or JSON file: the
 * same rows and columns as the CSV copy (useTableCopy.csvTable — the
 * selection or every filtered row, every column). Saving and saying so is
 * useFileExport's: Desktop saves to Downloads and the notification names the
 * path with "Show in folder"; a browser downloads the file; a failure is
 * reported.
 */
import type { ComputedRef, Ref } from 'vue'
import { useFileExport } from '@/composables/useFileExport'
import { exportFileName, toCsvFile, toJsonFile } from '@/lib/tableCsv'

export function useTableExport(options: {
  resourceType: Ref<string> | ComputedRef<string>
  /** Header and rows (useTableCopy.csvTable). */
  table: () => string[][]
}) {
  const { saveFile } = useFileExport()

  async function exportRows(format: 'csv' | 'json'): Promise<void> {
    const rows = options.table()
    const label = format.toUpperCase()
    await saveFile(
      exportFileName(options.resourceType.value, new Date(), format),
      () => (format === 'csv' ? toCsvFile(rows) : toJsonFile(rows)),
      { done: `Exported ${rows.length - 1} row(s) to ${label}`, failed: `${label} export failed` },
    )
  }

  return { exportRows }
}
