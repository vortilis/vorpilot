/**
 * useAutoUpdateNotifications.test.ts — signature-failure messaging.
 *
 * The inputs below are the VERBATIM error strings from
 * backend/updater/updater.go. That is the whole point of this file: only the
 * message text crosses the Wails boundary, so the frontend distinguishes these
 * three outcomes by substring. Reword one side without the other and the toast
 * silently degrades to the generic "Update install failed" — which, for the
 * tampering case, is precisely the wrong thing to tell someone.
 *
 * If a case here fails after a Go-side edit, fix the substring rather than the
 * expectation: the pairing is the contract.
 */

import { describe, test, expect } from 'vitest'
import { describeSignatureFailure } from '../useAutoUpdateNotifications'

// Copied verbatim from backend/updater/updater.go.
const ERR_NO_SIGNATURE = 'release is missing a signature for checksums.txt'
const ERR_KEY_UNKNOWN =
  'release is signed with a key this build does not carry — reinstall from vortilis.com'
const ERR_SIGNATURE_INVALID =
  'checksums.txt failed signature verification — the release may have been tampered with'

describe('describeSignatureFailure', () => {
  test('an unknown signing key reads as "your build is old", not as tampering', () => {
    const got = describeSignatureFailure(ERR_KEY_UNKNOWN)
    expect(got).not.toBeNull()
    expect(got!.title).toMatch(/too old/i)
    // Must NOT alarm: the release is perfectly fine, this build simply predates
    // the key. Calling it tampering here would train users to ignore the real one.
    expect(`${got!.title} ${got!.body}`).not.toMatch(/tamper/i)
    expect(got!.body).toMatch(/vortilis\.com/)
  })

  test('a bad signature says nothing was installed and warns off other sources', () => {
    const got = describeSignatureFailure(ERR_SIGNATURE_INVALID)
    expect(got).not.toBeNull()
    expect(got!.title).toMatch(/integrity/i)
    expect(got!.body).toMatch(/NOT installed/)
    expect(got!.body).toMatch(/vortilis\.com/)
  })

  test('a missing signature is reported as a refusal, not a crash', () => {
    const got = describeSignatureFailure(ERR_NO_SIGNATURE)
    expect(got).not.toBeNull()
    expect(got!.title).toMatch(/not signed/i)
    expect(got!.body).toMatch(/not installed/i)
  })

  test('the three outcomes are distinguishable from each other', () => {
    const titles = [ERR_KEY_UNKNOWN, ERR_SIGNATURE_INVALID, ERR_NO_SIGNATURE].map(
      (m) => describeSignatureFailure(m)!.title,
    )
    expect(new Set(titles).size).toBe(3)
  })

  test('unrelated install failures fall through to the generic handler', () => {
    // Real messages seen from the apply step; none may be dressed up as a
    // security event.
    for (const msg of [
      'apply: rename: read-only file system',
      'download: unexpected EOF',
      'downloaded asset failed SHA256 verification',
      'update check unauthorized (release repository is not publicly readable)',
      '',
    ]) {
      expect(describeSignatureFailure(msg)).toBeNull()
    }
  })

  test('matching is case-insensitive', () => {
    expect(describeSignatureFailure(ERR_KEY_UNKNOWN.toUpperCase())).not.toBeNull()
  })
})
