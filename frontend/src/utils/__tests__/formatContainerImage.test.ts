/**
 * formatContainerImage.test.ts — Unit tests for the shared image-display util.
 *
 * Covers the three branches of formatContainerImage (verbatim return,
 * imageID-derived truncation, and self-truncated hash fallback) plus the
 * QuickInfoBar regression guard (image=undefined call shape must reach
 * Case 2, not short-circuit to '').
 */
import { describe, test, expect } from 'vitest'
import { formatContainerImage } from '@/utils/formatContainerImage'

describe('formatContainerImage', () => {
  describe('Case 1: non-sha image returns as-is', () => {
    test('tagged image (nginx:1.25) → verbatim', () => {
      expect(formatContainerImage('nginx:1.25', undefined)).toBe('nginx:1.25')
    })

    test('full image ref with registry → verbatim (imageID ignored)', () => {
      expect(formatContainerImage(
        'registry.io/team/app:v2',
        'docker://registry.io/team/app@sha256:abc',
      )).toBe('registry.io/team/app:v2')
    })

    test('image without tag → verbatim', () => {
      expect(formatContainerImage('busybox', undefined)).toBe('busybox')
    })
  })

  describe('Case 2: sha-only (or absent) image + valid imageID → repo@sha256:<12hex>', () => {
    test('imageID with docker-pullable:// prefix', () => {
      const image = 'sha256:a1228112336b718284bb98a44bb9d0850150a4949abc'
      const imageID = 'docker-pullable://registry.example.com:5005/team/app/release@sha256:2bbd3cabcdef0123456789'
      expect(formatContainerImage(image, imageID))
        .toBe('registry.example.com:5005/team/app/release@sha256:2bbd3cabcdef')
    })

    test('imageID with docker:// prefix', () => {
      const image = 'sha256:fedcba9876543210abcdef0123456789'
      const imageID = 'docker://nginx@sha256:0123456789abcdef0123456789'
      expect(formatContainerImage(image, imageID)).toBe('nginx@sha256:0123456789ab')
    })

    test('imageID with no docker prefix', () => {
      const image = 'sha256:ffffffffffffffff'
      const imageID = 'busybox@sha256:abcdefabcdef1234567890'
      expect(formatContainerImage(image, imageID)).toBe('busybox@sha256:abcdefabcdef')
    })

    test('image undefined + imageID present → derives from imageID (QuickInfoBar call shape)', () => {
      // QuickInfoBar calls formatContainerImage(undefined, c.imageID) — this path
      // must NOT short-circuit to '' on empty image. Critical regression guard.
      const imageID = 'docker-pullable://registry.example.com/team/app@sha256:deadbeefcafe0123456789'
      expect(formatContainerImage(undefined, imageID))
        .toBe('registry.example.com/team/app@sha256:deadbeefcafe')
    })

    test('image empty string + imageID present → same as undefined image', () => {
      const imageID = 'nginx@sha256:abcdef012345678901234567890'
      expect(formatContainerImage('', imageID)).toBe('nginx@sha256:abcdef012345')
    })
  })

  describe('Case 3: sha-only image, no usable imageID → truncated hash', () => {
    test('imageID undefined → truncate hash to 12 hex', () => {
      // "sha256:" (7) + 12 hex chars = 19 total chars.
      expect(formatContainerImage('sha256:a1228112336b718284bb98a44bb9d0850150a4949abc', undefined))
        .toBe('sha256:a1228112336b')
    })

    test('imageID empty string → truncate hash', () => {
      expect(formatContainerImage('sha256:0123456789abcdef0123456789abcdef', ''))
        .toBe('sha256:0123456789ab')
    })

    test('imageID present but no @sha256: marker → fallback to stripped imageID', () => {
      // Pathological case — non-standard imageID. Use it (stripped) as-is.
      expect(formatContainerImage('sha256:abc', 'docker://weirdformat'))
        .toBe('weirdformat')
    })
  })

  describe('Edge cases', () => {
    test('both inputs undefined → empty string', () => {
      expect(formatContainerImage(undefined, undefined)).toBe('')
    })

    test('both inputs empty string → empty string', () => {
      expect(formatContainerImage('', '')).toBe('')
    })

    test('image is plain "sha256:" with no hex → returned verbatim (substring no-op)', () => {
      // "sha256:" is 7 chars; substring(0, 19) on a 7-char string yields the
      // full string. Trivial but documents the boundary behaviour.
      expect(formatContainerImage('sha256:', undefined)).toBe('sha256:')
    })
  })
})
