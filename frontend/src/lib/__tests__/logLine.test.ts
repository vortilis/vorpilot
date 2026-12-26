import { describe, expect, test } from 'vitest'
import { fitLine, noWrapColumns, rowsOf } from '@/lib/logLine'

const RED = '\x1b[31m'
const RESET = '\x1b[0m'

describe('fitLine', () => {
  test.each([
    ['plain text', 'abc', 3],
    ['nothing', '', 0],
    ['colours take no columns', `${RED}abc${RESET}d`, 4],
    ['a tab goes to the next stop', 'ab\tc', 9],
    ['wide characters take two', '日本', 4],
    ['an emoji outside the basic plane', '🚀x', 3],
    ['a combining mark takes none', 'e\u0301', 1],
    ['letters that are not ASCII', 'żółć', 4],
    ['a backspace', 'abc\bd', 3],
    ['what tput sgr0 sends', 'ab\x1b(B\x1b[mc', 3],
    ['a saved and restored cursor', '\x1b7ab\x1b8', 2],
    ['a link of the terminal', '\x1b]8;;https://a.b\x07ab\x1b]8;;\x07', 2],
  ])('%s', (_name, text, width) => {
    expect(fitLine(text)).toEqual({ text, width, cut: false })
  })

  test('a carriage return starts over: the widest part counts', () => {
    expect(fitLine('abcdef\rxy')).toMatchObject({ width: 6, cut: false, parts: [6, 2] })
  })

  test('the cut never falls into an escape sequence', () => {
    expect(fitLine('abc\x1b(Bdef', 4).text).toBe('abc\x1b(B…')
  })

  test('a line of exactly the limit is whole', () => {
    expect(fitLine('abcde', 5)).toEqual({ text: 'abcde', width: 5, cut: false })
    expect(fitLine(`${RED}abcde${RESET}`, 5).cut).toBe(false)
    expect(fitLine('日本', 4).cut).toBe(false)
  })

  test('a longer line ends with an ellipsis within the limit', () => {
    expect(fitLine('abcdef', 5)).toEqual({ text: 'abcd…', width: 5, cut: true })
  })

  test('the cut never divides a wide character', () => {
    const { text, cut } = fitLine('a日本語', 4)
    expect({ text, cut }).toEqual({ text: 'a日…', cut: true })
    expect(fitLine(text).width).toBeLessThanOrEqual(4)
    expect(fitLine('🚀🚀🚀', 4).text).toBe('🚀…')
  })

  test('the line is cut in whatever piece reaches the limit', () => {
    expect(fitLine(`ab${RED}cd${RESET}ef`, 5).text).toBe(`ab${RED}cd${RESET}…`)
    expect(fitLine(`abcde${RED}f`, 5).text).toBe(`abcd…${RED}`)
  })

  test('colours behind the cut stay in force', () => {
    expect(fitLine(`${RED}abcdef${RESET}`, 4).text).toBe(`${RED}abc…${RESET}`)
    expect(fitLine(`abcdef${RED}gh`, 4).text).toBe(`abc…${RED}`)
  })

  test('a link behind the cut is closed', () => {
    expect(fitLine('\x1b]8;;https://a.b\x07abcdef\x1b]8;;\x07', 4).text)
      .toBe('\x1b]8;;https://a.b\x07abc…\x1b]8;;\x07')
  })

  test('what a carriage return overwrites does not count', () => {
    expect(fitLine('abcd\rabcd\rab', 5).cut).toBe(false)
    expect(fitLine('abcde\rabcdef', 5).text).toBe('abcde\rabcd…')
  })

  test('a megabyte is cut in no time', () => {
    const started = performance.now()
    const { width, cut } = fitLine('x'.repeat(1 << 20), 1170)
    expect({ width, cut }).toEqual({ width: 1170, cut: true })
    expect(performance.now() - started).toBeLessThan(200)
  })
})

describe('rowsOf', () => {
  test.each([
    [0, undefined, 1],
    [80, undefined, 1],
    [81, undefined, 2],
    [400, undefined, 5],
    [150, [150, 150, 20], 3], // a progress bar drawn twice, too wide each time
  ])('%i columns, parts %j', (width, parts, rows) => {
    expect(rowsOf({ width, parts }, 80)).toBe(rows)
  })
})

describe('noWrapColumns', () => {
  test('never fewer than the view has', () => {
    expect(noWrapColumns(0, 185, 1170)).toBe(185)
    expect(noWrapColumns(120, 185, 1170)).toBe(185)
  })

  test('nothing to scroll sideways when the lines fit', () => {
    expect(noWrapColumns(160, 185, 1170)).toBe(185)
    expect(noWrapColumns(185, 185, 1170)).toBe(185)
  })

  test('as many as the longest line needs, in steps', () => {
    expect(noWrapColumns(301, 185, 1170)).toBe(350)
    expect(noWrapColumns(350, 185, 1170)).toBe(350)
  })

  test('never more than can be drawn', () => {
    expect(noWrapColumns(1170, 185, 1170)).toBe(1170)
    expect(noWrapColumns(9000, 185, 1170)).toBe(1170)
  })
})
