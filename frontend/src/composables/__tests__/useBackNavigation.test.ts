/**
 * useBackNavigation.test.ts - Unit tests for the back-navigation composable.
 *
 * Covers both branches of the history guard (back vs replace), the boundary
 * at history.length === 2 (documents the strict > 1 threshold), the
 * lazy-fallback contract (function is evaluated on each goBack call, not at
 * setup time), and named-route fallback shape (RouteLocationRaw object).
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { useBackNavigation } from '../useBackNavigation'

const back = vi.fn()
const replace = vi.fn()

vi.mock('vue-router', () => ({
  useRouter: () => ({ back, replace }),
}))

function setHistoryLength(n: number): void {
  Object.defineProperty(window.history, 'length', {
    configurable: true,
    value: n,
  })
}

describe('useBackNavigation', () => {
  beforeEach(() => {
    back.mockClear()
    replace.mockClear()
  })

  it('calls router.back() when history.length > 1', () => {
    setHistoryLength(3)
    const { goBack } = useBackNavigation(() => '/c/prod')
    goBack()
    expect(back).toHaveBeenCalledOnce()
    expect(replace).not.toHaveBeenCalled()
  })

  it('calls router.replace(fallback) when history.length === 1', () => {
    setHistoryLength(1)
    const { goBack } = useBackNavigation(() => '/c/prod')
    goBack()
    expect(replace).toHaveBeenCalledWith('/c/prod')
    expect(back).not.toHaveBeenCalled()
  })

  it('calls router.replace(fallback) when history.length === 0', () => {
    setHistoryLength(0)
    const { goBack } = useBackNavigation(() => '/c/prod')
    goBack()
    expect(replace).toHaveBeenCalledWith('/c/prod')
    expect(back).not.toHaveBeenCalled()
  })

  it('calls router.back() at the boundary history.length === 2 (> 1)', () => {
    // Boundary case: documents the strict > 1 threshold. length=2 means
    // exactly one prior entry exists → router.back() is correct.
    setHistoryLength(2)
    const { goBack } = useBackNavigation(() => '/c/prod')
    goBack()
    expect(back).toHaveBeenCalledOnce()
    expect(replace).not.toHaveBeenCalled()
  })

  it('evaluates the fallback lazily on each goBack invocation', () => {
    setHistoryLength(1)
    const fallback = vi.fn(() => '/c/prod')
    const { goBack } = useBackNavigation(fallback)
    expect(fallback).not.toHaveBeenCalled() // not at setup time
    goBack()
    expect(fallback).toHaveBeenCalledOnce()
    goBack()
    expect(fallback).toHaveBeenCalledTimes(2) // re-evaluated each time
  })

  it('accepts named-route fallback (RouteLocationRaw object)', () => {
    setHistoryLength(1)
    const { goBack } = useBackNavigation(() => ({
      name: 'cluster-dashboard',
      params: { cluster: 'prod' },
    }))
    goBack()
    expect(replace).toHaveBeenCalledWith({
      name: 'cluster-dashboard',
      params: { cluster: 'prod' },
    })
  })
})
