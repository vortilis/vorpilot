/**
 * clusterCache-types.test.ts — Unit tests for hasTerminalError and isTerminalState helpers.
 *
 * These pure functions are used across resourceEventHandlers, useResourceData, and
 * contextStore to guard terminal error state from being overwritten.
 *
 * @see stores/clusterCache-types.ts
 */

import { describe, test, expect } from 'vitest'
import { hasTerminalError, isTerminalState, createEmptySlot } from '../clusterCache-types'
import type { ResourceSlot } from '../clusterCache-types'

// =============================================================================
// hasTerminalError
// =============================================================================

describe('hasTerminalError', () => {
  test('returns false for null slot', () => {
    expect(hasTerminalError(null)).toBe(false)
  })

  test('returns false for undefined slot', () => {
    expect(hasTerminalError(undefined)).toBe(false)
  })

  test('returns false when slot has no lastError', () => {
    const slot = createEmptySlot()
    expect(hasTerminalError(slot)).toBe(false)
  })

  test('returns false when lastError is retryable', () => {
    const slot: ResourceSlot = {
      ...createEmptySlot(),
      lastError: { code: 'WATCH_EXPIRED', message: 'Watch expired', isRetryable: true },
    }
    expect(hasTerminalError(slot)).toBe(false)
  })

  test('returns true when lastError is non-retryable', () => {
    const slot: ResourceSlot = {
      ...createEmptySlot(),
      lastError: { code: 'PERMISSION_DENIED', message: 'No access', isRetryable: false },
    }
    expect(hasTerminalError(slot)).toBe(true)
  })

  test('returns true for AUTHENTICATION_FAILED (non-retryable)', () => {
    const slot: ResourceSlot = {
      ...createEmptySlot(),
      lastError: { code: 'AUTHENTICATION_FAILED', message: 'Auth failed', isRetryable: false },
    }
    expect(hasTerminalError(slot)).toBe(true)
  })
})

// =============================================================================
// isTerminalState
// =============================================================================

describe('isTerminalState', () => {
  test('returns false for null slot', () => {
    expect(isTerminalState(null)).toBe(false)
  })

  test('returns false for undefined slot', () => {
    expect(isTerminalState(undefined)).toBe(false)
  })

  test('returns false when connectionHealth is live', () => {
    const slot = createEmptySlot()
    slot.connectionHealth = 'live'
    expect(isTerminalState(slot)).toBe(false)
  })

  test('returns false when connectionHealth is reconnecting', () => {
    const slot = createEmptySlot()
    slot.connectionHealth = 'reconnecting'
    expect(isTerminalState(slot)).toBe(false)
  })

  test('returns false when connectionHealth is null', () => {
    const slot = createEmptySlot()
    slot.connectionHealth = null
    expect(isTerminalState(slot)).toBe(false)
  })

  test('returns true when connectionHealth is error', () => {
    const slot = createEmptySlot()
    slot.connectionHealth = 'error'
    expect(isTerminalState(slot)).toBe(true)
  })
})
