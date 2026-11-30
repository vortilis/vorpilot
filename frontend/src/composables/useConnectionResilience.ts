/**
 * useConnectionResilience.ts — Pure state machine for connection resilience.
 *
 * Encapsulates circuit breaker and exponential backoff logic
 * extracted from useResourceData.ts. No Vue reactivity (no ref/computed/watch).
 *
 * Circuit breaker opens after MAX_CONSECUTIVE_FAILURES consecutive errors,
 * blocking new subscriptions for CIRCUIT_OPEN_DURATION. Resets on success.
 *
 * Exponential backoff uses RECONNECT_DELAYS array for increasing delays
 * between reconnection attempts.
 */

// Exponential backoff for reconnection attempts
// Matches discoveryStore.ts pattern for consistency
const RECONNECT_DELAYS = [1000, 2000, 5000, 10000, 30000] // ms

// Circuit breaker configuration
// Opens after consecutive failures, preventing reconnect spam
const MAX_CONSECUTIVE_FAILURES = 5
const CIRCUIT_OPEN_DURATION = 60000 // 1 minute

/**
 * Return type for createConnectionResilience factory.
 */
export interface ConnectionResilienceReturn {
  isCircuitOpen(): boolean
  recordFailure(): void
  recordSuccess(): void
  getReconnectDelay(): number
  resetReconnectAttempts(): void
  getTimeToCircuitReset(): number
  getReconnectAttempts(): number
}

/**
 * Create a connection resilience state machine.
 *
 * Pure JavaScript — no Vue dependencies.
 * Manages circuit breaker state and exponential backoff for reconnections.
 */
export function createConnectionResilience(): ConnectionResilienceReturn {
  // Reconnection attempt counter for exponential backoff
  let reconnectAttempts = 0

  // Circuit breaker state
  let consecutiveFailures = 0
  let circuitOpenUntil = 0

  /**
   * Check if circuit breaker is open (blocking new subscriptions)
   */
  function isCircuitOpen(): boolean {
    if (Date.now() < circuitOpenUntil) {
      return true
    }
    // Circuit has reset, clear the state
    if (circuitOpenUntil > 0) {
      circuitOpenUntil = 0
      consecutiveFailures = 0
    }
    return false
  }

  /**
   * Record a connection failure (may open circuit)
   */
  function recordFailure(): void {
    consecutiveFailures++
    if (consecutiveFailures >= MAX_CONSECUTIVE_FAILURES) {
      circuitOpenUntil = Date.now() + CIRCUIT_OPEN_DURATION
      console.warn(`[useResourceData] Circuit breaker OPEN for ${CIRCUIT_OPEN_DURATION / 1000}s after ${consecutiveFailures} consecutive failures`)
    }
  }

  /**
   * Record successful connection (resets failure counter)
   */
  function recordSuccess(): void {
    if (consecutiveFailures > 0) {
      console.log(`[useResourceData] Connection success, resetting failure counter (was ${consecutiveFailures})`)
      consecutiveFailures = 0
      circuitOpenUntil = 0
    }
  }

  /**
   * Get delay for next reconnection attempt (exponential backoff)
   */
  function getReconnectDelay(): number {
    const delay = RECONNECT_DELAYS[Math.min(reconnectAttempts, RECONNECT_DELAYS.length - 1)]
    reconnectAttempts++
    return delay
  }

  /**
   * Reset reconnection attempts counter (called on successful sync)
   */
  function resetReconnectAttempts(): void {
    if (reconnectAttempts > 0) {
      console.log(`[useResourceData] Connection restored, resetting reconnect attempts (was ${reconnectAttempts})`)
      reconnectAttempts = 0
    }
  }

  /**
   * Get time remaining until circuit breaker resets (ms).
   * Returns 0 if circuit is not open.
   */
  function getTimeToCircuitReset(): number {
    const remaining = circuitOpenUntil - Date.now()
    return remaining > 0 ? remaining : 0
  }

  /**
   * Get current reconnect attempt count (for logging).
   */
  function getReconnectAttempts(): number {
    return reconnectAttempts
  }

  return {
    isCircuitOpen,
    recordFailure,
    recordSuccess,
    getReconnectDelay,
    resetReconnectAttempts,
    getTimeToCircuitReset,
    getReconnectAttempts,
  }
}
