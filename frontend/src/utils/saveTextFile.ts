/**
 * saveTextFile.ts — saves generated text (a CSV or JSON export) as a file.
 *
 * - Desktop: the adapter's saveTextFile writes it to the Downloads folder
 *   under a unique name (a "(1)" suffix when the name is taken) and returns the
 *   path. The text crosses the bridge as one string.
 * - Browser (Server): an ordinary download of a UTF-8 Blob, whose media type
 *   follows the extension; the browser decides where it goes, so no path comes
 *   back.
 */
import type { ScoutClientAdapter } from '@/services/adapters/types'

export interface SaveTextFileResult {
  ok: boolean
  /** The saved file's path (Desktop only). */
  path?: string
  error?: string
}

export async function saveTextFile(
  client: Pick<ScoutClientAdapter, 'saveTextFile'>,
  fileName: string,
  text: string,
): Promise<SaveTextFileResult> {
  if (client.saveTextFile) {
    const result = await client.saveTextFile(fileName, text)
    return result.error ? { ok: false, error: result.error } : { ok: true, path: result.path }
  }
  const type = fileName.endsWith('.json') ? 'application/json' : fileName.endsWith('.csv') ? 'text/csv;charset=utf-8' : 'text/plain;charset=utf-8'
  const url = URL.createObjectURL(new Blob([new TextEncoder().encode(text)], { type }))
  try {
    const a = document.createElement('a')
    a.href = url
    a.download = fileName
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
  } finally {
    URL.revokeObjectURL(url)
  }
  return { ok: true }
}
