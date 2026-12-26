import { describe, expect, test } from 'vitest'
import { logsCount, logsViewNote } from '../logsFooter'

describe('logsCount', () => {
  test.each([
    [0, false, false, '0 lines'],
    [1, false, false, '1 line'],
    [1000, true, false, 'last 1,000 lines'],
    [37, false, true, '37 matching lines'],
    [1, true, true, '1 matching line, older ones may not be loaded'],
  ])('%i, older %s, filter %s', (count, olderMayExist, filtered, text) => {
    expect(logsCount(count, olderMayExist, filtered)).toBe(text)
  })
})

describe('logsViewNote', () => {
  test('everything is shown', () => {
    expect(logsViewNote({ cut: 0, limit: 1170, held: null })).toBe('')
  })

  test('cut lines', () => {
    expect(logsViewNote({ cut: 1, limit: 1170, held: null })).toBe('1 line cut at 1,170 characters, Wrap shows it whole')
    expect(logsViewNote({ cut: 12, limit: 1170, held: null })).toBe('12 lines cut at 1,170 characters, Wrap shows them whole')
  })

  test('more rows than the view holds', () => {
    expect(logsViewNote({ cut: 0, limit: 0, held: 1812 })).toBe('too long to show at once: the view holds the last 1,812')
  })
})
