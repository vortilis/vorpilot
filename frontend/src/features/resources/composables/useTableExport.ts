/**
 * useTableExport — saves the resource table's rows as a CSV or JSON file: the
 * same rows and columns as the CSV copy (useTableCopy.csvTable — the
 * selection or every filtered row, every column). Desktop saves to Downloads
 * and the notification names the path with "Show in folder"; a browser
 * downloads the file. A failure is reported, never left as a silent rejection.
 */
import type { ComputedRef, Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { saveTextFile, type SaveTextFileResult } from '@/utils/saveTextFile'
import { exportFileName, toCsvFile, toJsonFile } from '@/lib/tableCsv'

export function useTableExport(options: {
  resourceType: Ref<string> | ComputedRef<string>
  /** Header and rows (useTableCopy.csvTable). */
  table: () => string[][]
}) {
  const client = useScoutClient()
  const notify = useNotifications()

  async function exportRows(format: 'csv' | 'json'): Promise<void> {
    const rows = options.table()
    const label = format.toUpperCase()
    let result: SaveTextFileResult
    try {
      const text = format === 'csv' ? toCsvFile(rows) : toJsonFile(rows)
      result = await saveTextFile(client, exportFileName(options.resourceType.value, new Date(), format), text)
    } catch (err) {
      result = { ok: false, error: err instanceof Error ? err.message : String(err) }
    }
    if (!result.ok) {
      notify.error(`${label} export failed`, result.error ?? 'The file was not saved.')
      return
    }
    const path = result.path
    const reveal = path && client.revealInFinder
      ? { label: 'Show in folder', handler: () => { void client.revealInFinder?.(path) } }
      : undefined
    notify.success(`Exported ${rows.length - 1} row(s) to ${label}`, path ?? '', reveal)
  }

  return { exportRows }
}
