/**
 * registry.test.ts — the extension seam: the installed extension is
 * what every reader gets, the core alone is an empty one, the loader finds
 * src/enterprise/index.ts exactly when it is laid in, and Sign out runs the
 * extension's hook before it leaves — a failing hook does not keep anyone
 * signed in.
 */
import { existsSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, test, expect, vi, afterEach } from 'vitest'
import { extension, installExtension, resetExtension } from '@/extensions/registry'
import { laidInExtension } from '@/extensions/load'
import { signOut } from '@/lib/signOut'

afterEach(() => {
  resetExtension()
  vi.unstubAllGlobals()
})

describe('extension registry', () => {
  test('the core alone reads an empty extension', () => {
    expect(extension()).toEqual({})
  })

  test('an installed extension is what every reader gets until reset', () => {
    const ext = { userMenu: [] }
    installExtension(ext)
    expect(extension()).toBe(ext)
    resetExtension()
    expect(extension()).toEqual({})
  })

  test('finds src/enterprise/index.ts when it is laid in, nothing otherwise', () => {
    // vitest runs from the frontend root; the overlay may or may not be laid.
    const laidIn = existsSync(resolve(process.cwd(), 'src/enterprise/index.ts'))
    if (laidIn) expect(laidInExtension()).toEqual(expect.any(Object))
    else expect(laidInExtension()).toBeNull()
  })
})

describe('signOut', () => {
  function stubLocation() {
    const location = { href: '' }
    vi.stubGlobal('location', location)
    return location
  }

  test('signs straight in again when asked (expired session, revoked access)', () => {
    const location = stubLocation()
    signOut('/oauth2/start')
    expect(location.href).toBe('/oauth2/sign_out?rd=/oauth2/start')
  })

  test('runs beforeSignOut, then redirects to oauth2-proxy', () => {
    const location = stubLocation()
    const order: string[] = []
    installExtension({ beforeSignOut: () => { order.push(`hook:${location.href}`) } })
    signOut()
    expect(order).toEqual(['hook:'])
    expect(location.href).toBe('/oauth2/sign_out?rd=/')
  })

  test('a failing hook still signs out', () => {
    const location = stubLocation()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    installExtension({ beforeSignOut: () => { throw new Error('boom') } })
    signOut()
    expect(location.href).toBe('/oauth2/sign_out?rd=/')
  })

  test('without an extension it just signs out', () => {
    const location = stubLocation()
    signOut()
    expect(location.href).toBe('/oauth2/sign_out?rd=/')
  })
})
