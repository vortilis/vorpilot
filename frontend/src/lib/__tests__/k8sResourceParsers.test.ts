/**
 * k8sResourceParsers.test.ts - Unit tests for CPU/memory value parsers
 *
 * Tests cover all K8s resource value formats:
 * CPU: millicores, whole cores, fractional, nanocores, null variants
 * MEM: binary (Ki, Mi, Gi), decimal (K, M, G), raw bytes, null variants
 */

import { describe, test, expect } from 'vitest'
import { parseCpuValue, parseMemValue, formatCpuSmart } from '../k8sResourceParsers'

describe('parseCpuValue', () => {
  test('"100m" → 100 (millicores)', () => {
    expect(parseCpuValue('100m')).toBe(100)
  })

  test('"2" → 2000 (whole cores)', () => {
    expect(parseCpuValue('2')).toBe(2000)
  })

  test('"1.5" → 1500 (fractional cores)', () => {
    expect(parseCpuValue('1.5')).toBe(1500)
  })

  test('"1000000n" → 1 (nanocores)', () => {
    expect(parseCpuValue('1000000n')).toBe(1)
  })

  test('"1.5m" → 1.5 (fractional millicores preserved)', () => {
    expect(parseCpuValue('1.5m')).toBe(1.5)
  })

  test('"2500.5n" → 0.0025005 (fractional nanocores preserved)', () => {
    expect(parseCpuValue('2500.5n')).toBeCloseTo(0.0025005, 10)
  })

  test('"0" → 0', () => {
    expect(parseCpuValue('0')).toBe(0)
  })

  test('"-" → null', () => {
    expect(parseCpuValue('-')).toBeNull()
  })

  test('"<none>" → null', () => {
    expect(parseCpuValue('<none>')).toBeNull()
  })

  test('"" → null', () => {
    expect(parseCpuValue('')).toBeNull()
  })

  test('"<unknown>" → null', () => {
    expect(parseCpuValue('<unknown>')).toBeNull()
  })

  test('"500u" → 0.5 (micro-cores → millicores)', () => {
    expect(parseCpuValue('500u')).toBe(0.5)
  })

  test('"1000000u" → 1000 (1 core expressed in micro-cores)', () => {
    expect(parseCpuValue('1000000u')).toBe(1000)
  })

  test('unrecognised trailing suffix → null (no silent mis-scale)', () => {
    expect(parseCpuValue('2x')).toBeNull()
  })
})

describe('parseMemValue', () => {
  test('"128Mi" → 134217728', () => {
    expect(parseMemValue('128Mi')).toBe(128 * 1024 ** 2)
  })

  test('"2Gi" → 2147483648', () => {
    expect(parseMemValue('2Gi')).toBe(2 * 1024 ** 3)
  })

  test('"512Ki" → 524288', () => {
    expect(parseMemValue('512Ki')).toBe(512 * 1024)
  })

  test('"1048576" → 1048576 (raw bytes)', () => {
    expect(parseMemValue('1048576')).toBe(1048576)
  })

  test('"1G" → 1000000000 (decimal)', () => {
    expect(parseMemValue('1G')).toBe(1000 ** 3)
  })

  test('"2289.65Gi" → 2289.65 * 1024^3 (fractional Gi preserved)', () => {
    expect(parseMemValue('2289.65Gi')).toBeCloseTo(2289.65 * 1024 ** 3, 0)
  })

  test('"0.5Mi" → 524288 (fractional Mi preserved)', () => {
    expect(parseMemValue('0.5Mi')).toBe(0.5 * 1024 ** 2)
  })

  test('"1.5G" → 1500000000 (fractional decimal preserved)', () => {
    expect(parseMemValue('1.5G')).toBe(1.5 * 1000 ** 3)
  })

  test('"1048576.5" → 1048576.5 (fractional raw bytes preserved)', () => {
    expect(parseMemValue('1048576.5')).toBe(1048576.5)
  })

  test('"-" → null', () => {
    expect(parseMemValue('-')).toBeNull()
  })

  test('"<none>" → null', () => {
    expect(parseMemValue('<none>')).toBeNull()
  })

  test('"" → null', () => {
    expect(parseMemValue('')).toBeNull()
  })

  test('"<unknown>" → null', () => {
    expect(parseMemValue('<unknown>')).toBeNull()
  })

  // Sub-unit (milli) suffix — the muc-production Cluster Dashboard incident.
  // A summed node-requests Quantity that carries milli precision serialises as
  // "…m"; it must divide by 1000, NOT be read as raw bytes.
  test('"11980538931200m" → ~11.16 Gi (milli suffix, not 1000× over-count)', () => {
    expect(parseMemValue('11980538931200m')).toBeCloseTo(11980538931200 * 1e-3, 0)
  })

  test('milli node total stays ~11 Gi, never balloons to ~11 Ti', () => {
    // Regression guard: the pre-fix parseFloat path returned 11980538931200 bytes
    // (≈11158 Gi). The correct value is ≈11.16 Gi — comfortably under 12 Gi.
    expect(parseMemValue('11980538931200m')!).toBeLessThan(12 * 1024 ** 3)
  })

  test('"1395864371200m" → ~1.3 Gi (per-pod milli request literal)', () => {
    expect(parseMemValue('1395864371200m')).toBeCloseTo(1395864371200 * 1e-3, 0)
  })

  test('"1000000000n" → 1 byte (nano suffix)', () => {
    expect(parseMemValue('1000000000n')).toBeCloseTo(1, 6)
  })

  test('"1000000u" → 1 byte (micro suffix)', () => {
    expect(parseMemValue('1000000u')).toBeCloseTo(1, 6)
  })

  test('"500k" → 500000 (decimal kilo, lowercase per k8s)', () => {
    expect(parseMemValue('500k')).toBe(500000)
  })

  test('"1Pi" → 1024^5 (binary peta)', () => {
    expect(parseMemValue('1Pi')).toBe(1024 ** 5)
  })

  test('unrecognised trailing suffix → null (no silent mis-scale)', () => {
    expect(parseMemValue('123x')).toBeNull()
    expect(parseMemValue('12abc')).toBeNull()
  })
})

describe('formatCpuSmart', () => {
  test('< 2000m → millicores format', () => {
    expect(formatCpuSmart('250m')).toBe('250m')
    expect(formatCpuSmart('50m')).toBe('50m')
    expect(formatCpuSmart('1999m')).toBe('1999m')
  })

  test('>= 2000m → cores format', () => {
    expect(formatCpuSmart('2000m')).toBe('2.00')
    expect(formatCpuSmart('4500m')).toBe('4.50')
    expect(formatCpuSmart('15800m')).toBe('15.80')
  })

  test('whole cores input', () => {
    expect(formatCpuSmart('1')).toBe('1000m')
    expect(formatCpuSmart('1.5')).toBe('1500m')
    expect(formatCpuSmart('4')).toBe('4.00')
  })

  test('zero → 0m', () => {
    expect(formatCpuSmart('0')).toBe('0m')
  })

  test('null values → passthrough', () => {
    expect(formatCpuSmart('-')).toBe('-')
    expect(formatCpuSmart('')).toBe('')
  })
})
