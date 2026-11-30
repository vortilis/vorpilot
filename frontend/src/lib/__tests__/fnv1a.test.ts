/**
 * fnv1a.test.ts — FNV-1a 32-bit reference vectors and the node suffix it backs
 * (the hash moved out of yamlNodeInjection without changing its output).
 */
import { describe, it, expect } from 'vitest'
import { fnv1aHex } from '../fnv1a'
import { nodeNameHash } from '@/features/resources/utils/yamlNodeInjection'

describe('fnv1aHex', () => {
  it('matches the FNV-1a 32-bit reference vectors', () => {
    expect(fnv1aHex('')).toBe('811c9dc5')
    expect(fnv1aHex('a')).toBe('e40c292c')
    expect(fnv1aHex('foobar')).toBe('bf9cf968')
  })

  it('always returns 8 lowercase hex chars', () => {
    for (const s of ['x', 'node-1', 'alice@corp.com', 'пользователь']) {
      expect(fnv1aHex(s)).toMatch(/^[0-9a-f]{8}$/)
    }
  })

  it('keeps the node suffix of node-targeted debug pods unchanged', () => {
    expect(nodeNameHash('node-1')).toBe(fnv1aHex('node-1').slice(0, 5))
  })
})
