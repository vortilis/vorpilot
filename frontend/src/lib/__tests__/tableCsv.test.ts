/**
 * tableCsv.test.ts — RFC 4180 fields (quotes only when needed, doubled
 * quotes, line breaks, surrounding spaces, formulas), CRLF rows, the BOM of the
 * file form, the JSON form and the export file name.
 */
import { describe, it, expect } from 'vitest'
import { csvField, exportFileName, toCsv, toCsvFile, toJsonFile } from '../tableCsv'

describe('tableCsv', () => {
  it('quotes a field only when it has to', () => {
    expect(csvField('Running')).toBe('Running')
    expect(csvField('a,b')).toBe('"a,b"')
    expect(csvField('say "hi"')).toBe('"say ""hi"""')
    expect(csvField('line\nbreak')).toBe('"line\nbreak"')
    expect(csvField(' padded')).toBe('" padded"')
    expect(csvField('')).toBe('')
    expect(csvField('ünïcode ✓')).toBe('ünïcode ✓')
  })

  it('keeps a spreadsheet from running a value as a formula', () => {
    expect(csvField('=HYPERLINK("http://x","y")')).toBe(`"'=HYPERLINK(""http://x"",""y"")"`)
    expect(csvField('+1')).toBe("'+1")
    expect(csvField('@SUM(A1)')).toBe("'@SUM(A1)")
    expect(csvField('-cmd')).toBe("'-cmd")
    expect(csvField('\tx')).toBe("'\tx")
    // Numbers and the placeholder stay as they are.
    expect(csvField('-5')).toBe('-5')
    expect(csvField('-0.25')).toBe('-0.25')
    expect(csvField('-')).toBe('-')
  })

  it('joins rows with CRLF; the file form adds a BOM and a final line break', () => {
    const rows = [['Name', 'Status'], ['pod-1', 'Running, ok']]
    expect(toCsv(rows)).toBe('Name,Status\r\npod-1,"Running, ok"')
    expect(toCsvFile(rows)).toBe(`${String.fromCharCode(0xfeff)}Name,Status\r\npod-1,"Running, ok"\r\n`)
  })

  it('names the file after the resource and the local time', () => {
    const at = new Date(2026, 10, 24, 21, 30, 5)
    expect(exportFileName('pods', at, 'csv')).toBe('pods-20261124-213005.csv')
    expect(exportFileName('apps.deployments', at, 'json')).toBe('deployments-20261124-213005.json')
    expect(exportFileName('cert-manager.io.certificates', at, 'csv')).toBe('certificates-20261124-213005.csv')
    expect(exportFileName('', at, 'csv')).toBe('resources-20261124-213005.csv')
  })

  it('turns the table into JSON objects keyed by header, repeated headers made unique', () => {
    const rows = [['Name', 'Status', 'Status'], ['pod-1', '=x', 'ok'], ['pod-2', 'Pending, retrying', '']]
    expect(JSON.parse(toJsonFile(rows))).toEqual([
      { Name: 'pod-1', Status: '=x', 'Status (2)': 'ok' },
      { Name: 'pod-2', Status: 'Pending, retrying', 'Status (2)': '' },
    ])
    expect(toJsonFile(rows).endsWith('\n')).toBe(true)
    expect(toJsonFile([['Name']])).toBe('[]\n')
  })
})
