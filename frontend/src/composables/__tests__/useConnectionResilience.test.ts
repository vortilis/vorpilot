/**
 * useConnectionResilience.test.ts — Unit tests for connection resilience state machine.
 *
 * Tests circuit breaker behavior, exponential backoff delays,
 * and reset logic for the pure state machine.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createConnectionResilience } from '../useConnectionResilience'

describe('createConnectionResilience', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  describe('circuit breaker', () => {
    it('circuit is closed initially', () => {
      const r = createConnectionResilience()
      expect(r.isCircuitOpen()).toBe(false)
    })

    it('circuit stays closed after fewer than 5 failures', () => {
      const r = createConnectionResilience()
      for (let i = 0; i < 4; i++) {
        r.recordFailure()
      }
      expect(r.isCircuitOpen()).toBe(false)
    })

    it('circuit opens after 5 consecutive failures', () => {
      const r = createConnectionResilience()
      for (let i = 0; i < 5; i++) {
        r.recordFailure()
      }
      expect(r.isCircuitOpen()).toBe(true)
    })

    it('circuit resets after CIRCUIT_OPEN_DURATION (60s)', () => {
      const r = createConnectionResilience()
      for (let i = 0; i < 5; i++) {
        r.recordFailure()
      }
      expect(r.isCircuitOpen()).toBe(true)

      // Advance past the 60s duration
      vi.advanceTimersByTime(60_001)
      expect(r.isCircuitOpen()).toBe(false)
    })

    it('getTimeToCircuitReset returns remaining time', () => {
      const r = createConnectionResilience()
      for (let i = 0; i < 5; i++) {
        r.recordFailure()
      }
      const remaining = r.getTimeToCircuitReset()
      expect(remaining).toBeGreaterThan(0)
      expect(remaining).toBeLessThanOrEqual(60_000)
    })

    it('getTimeToCircuitReset returns 0 when circuit is closed', () => {
      const r = createConnectionResilience()
      expect(r.getTimeToCircuitReset()).toBe(0)
    })

    it('recordSuccess resets failure counter', () => {
      const r = createConnectionResilience()
      for (let i = 0; i < 4; i++) {
        r.recordFailure()
      }
      r.recordSuccess()
      // Should need 5 more failures to open circuit
      for (let i = 0; i < 4; i++) {
        r.recordFailure()
      }
      expect(r.isCircuitOpen()).toBe(false)
      r.recordFailure()
      expect(r.isCircuitOpen()).toBe(true)
    })
  })

  describe('exponential backoff', () => {
    it('returns delays in order: 1s, 2s, 5s, 10s, 30s', () => {
      const r = createConnectionResilience()
      expect(r.getReconnectDelay()).toBe(1000)
      expect(r.getReconnectDelay()).toBe(2000)
      expect(r.getReconnectDelay()).toBe(5000)
      expect(r.getReconnectDelay()).toBe(10000)
      expect(r.getReconnectDelay()).toBe(30000)
    })

    it('caps at last delay (30s) for subsequent calls', () => {
      const r = createConnectionResilience()
      // Consume all 5 delays
      for (let i = 0; i < 5; i++) {
        r.getReconnectDelay()
      }
      // Should stay at 30s
      expect(r.getReconnectDelay()).toBe(30000)
      expect(r.getReconnectDelay()).toBe(30000)
    })

    it('getReconnectAttempts tracks attempt count', () => {
      const r = createConnectionResilience()
      expect(r.getReconnectAttempts()).toBe(0)
      r.getReconnectDelay()
      expect(r.getReconnectAttempts()).toBe(1)
      r.getReconnectDelay()
      expect(r.getReconnectAttempts()).toBe(2)
    })

    it('resetReconnectAttempts resets counter to 0', () => {
      const r = createConnectionResilience()
      r.getReconnectDelay()
      r.getReconnectDelay()
      r.resetReconnectAttempts()
      expect(r.getReconnectAttempts()).toBe(0)
      // Should start from first delay again
      expect(r.getReconnectDelay()).toBe(1000)
    })
  })
})
