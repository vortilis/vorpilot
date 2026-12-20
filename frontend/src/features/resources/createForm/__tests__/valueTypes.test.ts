/**
 * valueTypes.test.ts — typed text into values and back.
 */
import { describe, expect, it } from 'vitest'
import { formatValue, parseText } from '../valueTypes'

describe('valueTypes', () => {
  it('treats empty text as not set', () => {
    expect(parseText('integer', '  ')).toEqual({ ok: true, value: undefined })
  })

  it('parses whole numbers with bounds', () => {
    expect(parseText('integer', '3')).toEqual({ ok: true, value: 3 })
    expect(parseText('integer', '3x')).toEqual({ ok: false, error: 'Must be a whole number' })
    expect(parseText('integer', '0', { min: 1 })).toEqual({ ok: false, error: 'Must be at least 1' })
  })

  it('makes digits a number and keeps names as text for int-or-string', () => {
    expect(parseText('intOrString', '8080')).toEqual({ ok: true, value: 8080 })
    expect(parseText('intOrString', 'http')).toEqual({ ok: true, value: 'http' })
    expect(parseText('intOrString', '25%')).toEqual({ ok: true, value: '25%' })
  })

  it('reads a file mode as octal and shows it as octal', () => {
    expect(parseText('octal', '0644')).toEqual({ ok: true, value: 420 })
    expect(parseText('octal', '644')).toEqual({ ok: true, value: 420 })
    expect(parseText('octal', '0844').ok).toBe(false)
    expect(formatValue('octal', 420)).toBe('0644')
  })

  it('checks quantities and keeps them as text', () => {
    expect(parseText('quantity', '500m')).toEqual({ ok: true, value: '500m' })
    expect(parseText('quantity', '1Gi')).toEqual({ ok: true, value: '1Gi' })
    expect(parseText('quantity', '1 GB').ok).toBe(false)
  })

  it('checks booleans and options', () => {
    expect(parseText('boolean', 'false')).toEqual({ ok: true, value: false })
    expect(parseText('boolean', 'no').ok).toBe(false)
    expect(parseText('string', 'TCP', { options: ['TCP', 'UDP'] })).toEqual({ ok: true, value: 'TCP' })
    expect(parseText('string', 'tcp', { options: ['TCP', 'UDP'] }).ok).toBe(false)
  })
})
