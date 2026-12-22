/**
 * reloadGuard.test.ts — the browser is asked before a reload only while an
 * operation holds the guard; a release counts once however often it is called;
 * the listener is installed once and comes off with its uninstall.
 */
import { afterEach, describe, expect, it } from 'vitest'
import { holdReload, installReloadGuard, reloadHeld } from '../reloadGuard'

function unload(): BeforeUnloadEvent {
  const event = new Event('beforeunload', { cancelable: true }) as BeforeUnloadEvent
  window.dispatchEvent(event)
  return event
}

describe('reloadGuard', () => {
  let uninstall: () => void = () => {}
  afterEach(() => uninstall())

  it('asks only while held', () => {
    uninstall = installReloadGuard()
    expect(unload().defaultPrevented).toBe(false)

    const release = holdReload()
    expect(reloadHeld()).toBe(true)
    expect(unload().defaultPrevented).toBe(true)

    release()
    expect(reloadHeld()).toBe(false)
    expect(unload().defaultPrevented).toBe(false)
  })

  it('counts holders, and a release twice once', () => {
    const a = holdReload()
    const b = holdReload()
    a()
    a()
    expect(reloadHeld()).toBe(true)
    b()
    expect(reloadHeld()).toBe(false)
  })

  it('installs one listener and removes it', () => {
    uninstall = installReloadGuard()
    const second = installReloadGuard()
    second() // the second install was a no-op; its uninstall must not remove the first
    const release = holdReload()
    expect(unload().defaultPrevented).toBe(true)
    uninstall()
    uninstall = () => {}
    expect(unload().defaultPrevented).toBe(false)
    release()
  })
})
