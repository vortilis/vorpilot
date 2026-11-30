/**
 * useIdentityState.test.ts — the three identity states and their
 * agreement with useUserScopedKey: the key is null exactly when the identity is
 * 'unknown', so a per-user setting and a per-user resource name are decided at
 * the same moment. Also useIdentity's own default (the core alone) and
 * useHubAdmin, which reads the same facts.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { installExtension, resetExtension } from '@/extensions/registry'
import type { IdentityFacts } from '@/extensions/types'
import { fakeIdentity } from '@/test/extension'

const platform = vi.hoisted(() => ({ desktop: false }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))

import { useIdentityState } from '../useIdentityState'
import { useUserScopedKey } from '../useUserScopedKey'
import { useHubAdmin } from '../useHubAdmin'
import { identityNow, isKnownNonAdmin, useIdentity } from '../useIdentity'

interface Case {
  name: string
  desktop?: boolean
  /** The extension's facts; absent = the core alone. */
  facts?: Partial<IdentityFacts>
  want: 'unknown' | 'anonymous' | 'user'
}

const cases: Case[] = [
  { name: 'Desktop', desktop: true, facts: { perUser: null }, want: 'anonymous' },
  { name: 'the core alone (Server CE)', want: 'anonymous' },
  { name: 'deployment not known yet', facts: { perUser: null }, want: 'unknown' },
  { name: 'people not told apart', facts: { perUser: false }, want: 'anonymous' },
  { name: 'user not named yet', facts: { perUser: true }, want: 'unknown' },
  { name: 'server answered without a user', facts: { perUser: true, known: true }, want: 'unknown' },
  { name: 'user named', facts: { perUser: true, known: true, user: 'alice@corp.com' }, want: 'user' },
]

beforeEach(() => {
  localStorage.clear()
  platform.desktop = false
})
afterEach(() => resetExtension())

describe('useIdentityState', () => {
  for (const c of cases) {
    it(`${c.name} → ${c.want}, and useUserScopedKey agrees`, () => {
      platform.desktop = c.desktop ?? false
      if (c.facts) installExtension({ identity: fakeIdentity(c.facts).source })

      const identity = useIdentityState()
      const key = useUserScopedKey('vorp:probe')

      expect(identity.value).toBe(c.want)
      expect(key.value === null).toBe(c.want === 'unknown')
    })
  }

  it('follows the facts as the server answers', () => {
    const fake = fakeIdentity({ perUser: true })
    installExtension({ identity: fake.source })
    const identity = useIdentityState()
    const key = useUserScopedKey('vorp:probe')
    expect(identity.value).toBe('unknown')

    fake.facts.user = 'alice@corp.com'
    fake.facts.known = true
    expect(identity.value).toBe('user')
    expect(key.value).toBe('vorp:probe:alice@corp.com')
  })

  it('deletes the shared key as soon as people are told apart, before the user is named', () => {
    localStorage.setItem('vorp:probe', 'someone else')
    const fake = fakeIdentity({ perUser: null })
    installExtension({ identity: fake.source })
    useUserScopedKey('vorp:probe')
    expect(localStorage.getItem('vorp:probe')).toBe('someone else')

    fake.facts.perUser = true
    return Promise.resolve().then(() => {
      expect(localStorage.getItem('vorp:probe')).toBeNull()
    })
  })
})

describe('useIdentity', () => {
  it('the core alone is one anonymous administrator, known at once', () => {
    expect(useIdentity().value).toEqual({ perUser: false, user: '', groups: [], isAdmin: true, known: true })
    expect(identityNow().isAdmin).toBe(true)
    expect(isKnownNonAdmin()).toBe(false)
  })

  it('reads the installed source', () => {
    const fake = fakeIdentity({ isAdmin: false })
    installExtension({ identity: fake.source })
    expect(useIdentity().value.isAdmin).toBe(false)
    expect(isKnownNonAdmin()).toBe(true)
    fake.facts.isAdmin = null
    expect(isKnownNonAdmin()).toBe(false) // unknown is not a non-administrator
  })
})

describe('useHubAdmin', () => {
  it('false for the core alone and on Desktop', () => {
    expect(useHubAdmin().value).toBe(false)
    platform.desktop = true
    installExtension({ identity: fakeIdentity({ known: true, isAdmin: true }).source })
    expect(useHubAdmin().value).toBe(false)
  })

  it('true only once the server answered admin', () => {
    const fake = fakeIdentity({ isAdmin: true }) // a stand-in before the answer
    installExtension({ identity: fake.source })
    const admin = useHubAdmin()
    expect(admin.value).toBe(false)
    fake.facts.known = true
    expect(admin.value).toBe(true)
    fake.facts.isAdmin = false
    expect(admin.value).toBe(false)
  })
})
