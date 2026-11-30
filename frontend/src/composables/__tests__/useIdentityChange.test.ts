/**
 * useIdentityChange.test.ts — onIdentityChange runs only for the 'identity'
 * reason of vorp:connection-recover and stops with its effect scope or its
 * stop function.
 */
import { describe, it, expect, vi } from 'vitest'
import { effectScope } from 'vue'
import { onIdentityChange } from '../useIdentityChange'

const fire = (reason: string) =>
  window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason } }))

describe('onIdentityChange', () => {
  it('runs for identity only', () => {
    const fn = vi.fn()
    const stop = onIdentityChange(fn)
    fire('wake')
    fire('visible')
    expect(fn).not.toHaveBeenCalled()
    fire('identity')
    expect(fn).toHaveBeenCalledTimes(1)
    stop()
    fire('identity')
    expect(fn).toHaveBeenCalledTimes(1)
  })

  it('stops with its effect scope', () => {
    const fn = vi.fn()
    const scope = effectScope()
    scope.run(() => onIdentityChange(fn))
    scope.stop()
    fire('identity')
    expect(fn).not.toHaveBeenCalled()
  })

  it('tolerates an event without detail', () => {
    const fn = vi.fn()
    const stop = onIdentityChange(fn)
    window.dispatchEvent(new CustomEvent('vorp:connection-recover'))
    expect(fn).not.toHaveBeenCalled()
    stop()
  })
})
