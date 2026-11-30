/**
 * adapter-utils.parseLsOutput.test.ts — `ls -la` listings.
 *
 * Sizes are exact bytes (busybox and GNU), names are taken by position after
 * the eighth field — a year inside a byte size or spaces in the name do not
 * shift them — symlink targets are split off, devices get size 0, `-h` sizes
 * still parse.
 */
import { describe, test, expect } from 'vitest'
import { parseLsOutput, parseSize } from '../adapter-utils'

describe('parseLsOutput', () => {
  test('busybox ls -la: exact sizes, names with spaces, a year that also occurs in a size', () => {
    const out = [
      'total 191408',
      'drwxrwxrwt    1 root     root            60 Oct  8 19:09 .',
      'drwxr-xr-x    1 root     root            40 Oct  8 19:02 ..',
      '-rw-r--r--    1 root     root     195985299 Oct  8 19:10 Прорыв до Advanced.rar',
      '-rw-r--r--    1 root     root        120234 May 18  2023 old 2023 report.txt',
      'lrwxrwxrwx    1 root     root            11 May 18  2023 link -> /tmp/target',
      'crw-rw-rw-    1 root     root        1,   3 Oct  8 19:02 null',
    ].join('\n')

    expect(parseLsOutput(out)).toEqual([
      { name: 'Прорыв до Advanced.rar', type: 'file', size: 195985299, permissions: '-rw-r--r--', owner: 'root', group: 'root', modified: 'Oct 8 19:10', linkTarget: undefined },
      { name: 'old 2023 report.txt', type: 'file', size: 120234, permissions: '-rw-r--r--', owner: 'root', group: 'root', modified: 'May 18 2023', linkTarget: undefined },
      { name: 'link', type: 'symlink', size: 11, permissions: 'lrwxrwxrwx', owner: 'root', group: 'root', modified: 'May 18 2023', linkTarget: '/tmp/target' },
      { name: 'null', type: 'file', size: 0, permissions: 'crw-rw-rw-', owner: 'root', group: 'root', modified: 'Oct 8 19:02', linkTarget: undefined },
    ])
  })

  test('GNU ls -la: directory and file sizes in bytes', () => {
    const out = [
      'total 9776',
      'drwxr-xr-x 2 app app       4096 Oct  8 17:05 data',
      '-rw-r--r-- 1 app app   10000000 Oct  8 17:05 up-10mb.bin',
    ].join('\n')
    const entries = parseLsOutput(out)
    expect(entries.map(e => [e.name, e.type, e.size])).toEqual([
      ['data', 'directory', 4096],
      ['up-10mb.bin', 'file', 10000000],
    ])
  })

  test('lines that are not entries are skipped', () => {
    expect(parseLsOutput('total 0\nls: cannot access x: No such file\n')).toEqual([])
  })
})

describe('parseSize', () => {
  test.each([
    ['195985299', 195985299],
    ['4.0K', 4096],
    ['186.9M', 186.9 * 1024 * 1024],
    ['1,', 0],
  ])('%s', (raw, expected) => {
    expect(parseSize(raw)).toBe(expected)
  })
})
