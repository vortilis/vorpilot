/**
 * useFileExport — saves generated text as a file: Desktop saves to Downloads
 * and knows the path (and can show it in the file manager); a browser
 * downloads the file. saveFile says so in a notification ("Show in folder" on
 * Desktop) and reports a failure there, never as a silent rejection; save
 * only returns the result, for a dialog that shows it itself — a modal
 * dialog covers the notifications and keeps them from being clicked. The
 * table export (useTableExport) and the report exports share it.
 */
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { saveTextFile, type SaveTextFileResult } from '@/utils/saveTextFile'

export function useFileExport() {
  const client = useScoutClient()
  const notify = useNotifications()

  /**
   * Saves what text() makes under fileName. text runs inside the guard, so a
   * failure to make it comes back like a failure to save it; nothing throws.
   */
  async function save(fileName: string, text: () => string): Promise<SaveTextFileResult> {
    try {
      return await saveTextFile(client, fileName, text())
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) }
    }
  }

  /** Whether a saved file can be shown in the file manager (Desktop). */
  const canReveal = !!client.revealInFinder

  function reveal(path: string): void {
    void client.revealInFinder?.(path)
  }

  /** save, then a notification: done (with the path) or failed (with the error). */
  async function saveFile(fileName: string, text: () => string, titles: { done: string; failed: string }): Promise<boolean> {
    const result = await save(fileName, text)
    if (!result.ok) {
      notify.error(titles.failed, result.error ?? 'The file was not saved.')
      return false
    }
    const path = result.path
    const action = path && canReveal ? { label: 'Show in folder', handler: () => reveal(path) } : undefined
    notify.success(titles.done, path ?? '', action)
    return true
  }

  return { save, saveFile, reveal, canReveal }
}
