/**
 * tableCsv.ts — exports of resource table rows: JSON (toJsonFile) and
 * CSV (RFC 4180): comma-separated,
 * CRLF line ends, a header row first. A field is quoted when it holds a comma,
 * a quote, a line break or surrounding spaces, and a quote inside it doubles.
 *
 * The file form starts with a UTF-8 byte order mark: spreadsheet apps (Excel)
 * otherwise read non-ASCII text as a legacy code page. The clipboard form has
 * none — a pasted BOM would land in the first cell.
 */

/** UTF-8 byte order mark (built from its code: the character is invisible in source). */
const BOM = String.fromCharCode(0xfeff)

/**
 * A value a spreadsheet would run as a formula: one starting with = + @, a tab
 * or a carriage return, or with - unless it is a number or the bare '-'
 * placeholder. Event messages and custom resource columns are free text anyone
 * who may create those objects controls.
 */
function looksLikeFormula(value: string): boolean {
  if (/^[=+@\t\r]/.test(value)) return true
  return value.startsWith('-') && value !== '-' && !/^-\d+(\.\d+)?$/.test(value)
}

/**
 * One CSV field: a formula-looking value gets a leading apostrophe (OWASP's
 * advice; spreadsheets show it as text), and the field is quoted when it holds
 * a comma, a quote, a line break or surrounding spaces.
 */
export function csvField(value: string): string {
  const safe = looksLikeFormula(value) ? `'${value}` : value
  if (/[",\r\n]/.test(safe) || safe !== safe.trim()) return `"${safe.replace(/"/g, '""')}"`
  return safe
}

/** CSV text of rows (the first one the header), without a trailing line break. */
export function toCsv(rows: string[][]): string {
  return rows.map(row => row.map(csvField).join(',')).join('\r\n')
}

/** The same CSV for a file: BOM first, a final line break. */
export function toCsvFile(rows: string[][]): string {
  return `${BOM}${toCsv(rows)}\r\n`
}

/**
 * The same table as JSON: an array with one object per row, keyed by the
 * header (a repeated header gets " (2)", " (3)"…), pretty-printed with a
 * final line break.
 */
export function toJsonFile(rows: string[][]): string {
  const [header = [], ...data] = rows
  const seen = new Map<string, number>()
  const keys = header.map((name) => {
    const count = (seen.get(name) ?? 0) + 1
    seen.set(name, count)
    return count === 1 ? name : `${name} (${count})`
  })
  const objects = data.map(row => Object.fromEntries(keys.map((key, i) => [key, row[i] ?? ''])))
  return `${JSON.stringify(objects, null, 2)}\n`
}

/**
 * File name of an export: the table's resource and the local time, e.g.
 * `pods-20261124-213005.csv`. A `group.resource` key keeps only the
 * resource; anything unsafe in a file name becomes '-'.
 */
export function exportFileName(resourceType: string, now: Date, extension: 'csv' | 'json'): string {
  const resource = (resourceType.split('.').pop() || 'resources').replace(/[^A-Za-z0-9_-]+/g, '-')
  return `${resource}-${fileStamp(now)}.${extension}`
}

/** The local time in an export's file name: `20261124-213005`. */
export function fileStamp(now: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
}
