/**
 * whatsNew.test.ts — versions and their order, the releases a digest covers,
 * the limits (notices first and never cut, highlights over the limit moved to
 * "also", "also" capped and counted), the start decision, and the releases
 * data itself: order, at most three highlights a release, and an icon for
 * every item from its screen, its action or its own name.
 */
import { describe, expect, it } from 'vitest'
import { getHotkeyById } from '@/composables/keyboard/hotkeyRegistry'
import { resolveActionIcon } from '@/features/resources/composables/actionIconMap'
import { APP_SCREENS, appScreenPath } from '@/lib/appScreens'
import { WHATS_NEW_ICONS } from '../icons'
import { RELEASES, type ReleaseEntry, type ReleaseItem } from '../releases'
import {
  MAX_ALSO, MAX_ITEMS, buildDigest, compareVersions, decide, parseVersion, releasesBetween, releasesUpTo,
} from '../whatsNew'

const item = (title: string, extra: Partial<ReleaseItem> = {}): ReleaseItem => ({ title, text: `${title} text`, icon: 'Sparkles', ...extra })
const entry = (version: string, items: ReleaseItem[] = [], also: string[] = []): ReleaseEntry => ({ version, items, also })

describe('versions', () => {
  it('parses X.Y.Z with an optional v and a pre-release, nothing else', () => {
    expect(parseVersion('0.15.0')?.parts).toEqual([0, 15, 0])
    expect(parseVersion('v1.2.3-beta.1')).toEqual({ parts: [1, 2, 3], pre: true })
    expect(parseVersion('dev')).toBeNull()
    expect(parseVersion('1.2')).toBeNull()
  })

  it('takes a build of a release for that release', () => {
    expect(parseVersion('0.18.0+c327-e4a926bb')).toEqual({ parts: [0, 18, 0], pre: false })
    expect(compareVersions('0.18.0+c327-e4a926bb', '0.18.0')).toBe(0)
    expect(compareVersions('0.18.0-rc1+c327', '0.18.0')).toBeLessThan(0)
    expect(parseVersion('0.18.0+')).toBeNull()
  })

  it('orders numerically, a pre-release before its release', () => {
    expect(compareVersions('0.10.0', '0.9.9')).toBeGreaterThan(0)
    expect(compareVersions('0.15.0-rc1', '0.15.0')).toBeLessThan(0)
    expect(compareVersions('0.15.0', '0.15.0')).toBe(0)
    expect(compareVersions('dev', '0.1.0')).toBeNaN()
  })
})

describe('the releases a digest covers', () => {
  const releases = [entry('0.13.0'), entry('0.15.0'), entry('0.14.2'), entry('0.16.0')]

  it('after the last one shown, up to the running one, newest first', () => {
    expect(releasesBetween(releases, '0.13.0', '0.15.0').map(r => r.version)).toEqual(['0.15.0', '0.14.2'])
  })

  it('all up to the running one (every one in a build without a version)', () => {
    expect(releasesUpTo(releases, '0.15.0').map(r => r.version)).toEqual(['0.15.0', '0.14.2', '0.13.0'])
    expect(releasesUpTo(releases, 'dev')).toHaveLength(4)
  })
})

describe('buildDigest', () => {
  it('puts notices first, then highlights newest first', () => {
    const d = buildDigest([entry('0.15.0', [item('a')]), entry('0.14.2', [item('n', { notice: true }), item('b')])])
    expect(d.items.map(i => `${i.title}@${i.version}`)).toEqual(['n@0.14.2', 'a@0.15.0', 'b@0.14.2'])
  })

  it('moves the highlights over the limit into "also", before that release\'s own lines', () => {
    const d = buildDigest([
      entry('0.17.0', [item('a1'), item('a2'), item('a3')], ['fix 17']),
      entry('0.16.0', [item('b1'), item('b2'), item('b3')], ['fix 16']),
    ])
    expect(d.items.map(i => i.title)).toEqual(['a1', 'a2', 'a3', 'b1', 'b2'])
    expect(d.items).toHaveLength(MAX_ITEMS)
    expect(d.also.map(l => `${l.text}@${l.version}`)).toEqual(['fix 17@0.17.0', 'b3@0.16.0', 'fix 16@0.16.0'])
  })

  it('never cuts notices, even past the limit', () => {
    const notices = Array.from({ length: MAX_ITEMS + 1 }, (_, i) => item(`n${i}`, { notice: true }))
    const d = buildDigest([entry('0.16.0', [...notices, item('h')])])
    expect(d.items).toHaveLength(MAX_ITEMS + 1)
    expect(d.items.every(i => i.notice)).toBe(true)
    expect(d.also.map(l => l.text)).toEqual(['h'])
  })

  it('caps "also" and counts the rest', () => {
    const d = buildDigest([entry('0.16.0', [], Array.from({ length: MAX_ALSO + 3 }, (_, i) => `line ${i}`))])
    expect(d.also).toHaveLength(MAX_ALSO)
    expect(d.moreCount).toBe(3)
  })
})

describe('decide', () => {
  const releases = [entry('0.15.0', [item('a')]), entry('0.14.2', [], ['fix'])]

  it('shows the digest since the last version shown', () => {
    const d = decide(releases, '0.15.0', '0.14.1')
    expect(d.show && d.since).toBe('0.14.1')
    expect(d.show && d.digest.items.map(i => i.title)).toEqual(['a'])
  })

  it('first start: nothing shown, this version remembered', () => {
    expect(decide(releases, '0.15.0', null)).toEqual({ show: false, remember: '0.15.0' })
  })

  it('no last version but an in-app update to this one: its own release, from an unknown version', () => {
    const d = decide(releases, '0.15.0', null, '0.15.0')
    expect(d.show && d.since).toBe('')
    expect(d.show && d.digest.items.map(i => `${i.title}@${i.version}`)).toEqual(['a@0.15.0'])
    expect(d.show && d.digest.also).toEqual([])
  })

  it('an in-app update to another version, or to one with nothing to tell: first start', () => {
    expect(decide(releases, '0.15.0', null, '0.14.2')).toEqual({ show: false, remember: '0.15.0' })
    expect(decide(releases, '0.16.0', null, '0.16.0')).toEqual({ show: false, remember: '0.16.0' })
  })

  it('a build without a version: nothing shown, nothing remembered', () => {
    expect(decide(releases, 'dev', '0.14.1')).toEqual({ show: false, remember: null })
  })

  it('the same version or a downgrade: nothing shown, the last one kept', () => {
    expect(decide(releases, '0.15.0', '0.15.0')).toEqual({ show: false, remember: null })
    expect(decide(releases, '0.14.2', '0.15.0')).toEqual({ show: false, remember: null })
  })

  it('releases with nothing to tell: nothing shown, this version remembered', () => {
    expect(decide(releases, '0.16.1', '0.15.0')).toEqual({ show: false, remember: '0.16.1' })
  })
})

describe('the releases data', () => {
  it('is newest first, each version once and valid', () => {
    const versions = RELEASES.map(r => r.version)
    expect(versions.every(v => parseVersion(v) && !parseVersion(v)!.pre)).toBe(true)
    expect([...versions].sort((a, b) => compareVersions(b, a))).toEqual(versions)
    expect(new Set(versions).size).toBe(versions.length)
  })

  it('has at most three highlights a release, and text in every item and line', () => {
    for (const r of RELEASES) {
      expect(r.items.filter(i => !i.notice).length, r.version).toBeLessThanOrEqual(3)
      for (const i of r.items) expect(i.title.trim() && i.text.trim(), `${r.version} ${i.title}`).toBeTruthy()
      for (const line of r.also) expect(line.trim(), r.version).toBeTruthy()
    }
  })

  it('gives every item an icon: its screen, its action, its own name, or the notice sign', () => {
    for (const r of RELEASES) {
      for (const i of r.items) {
        const label = `${r.version} ${i.title}`
        if (i.screen) expect(APP_SCREENS[i.screen], label).toBeDefined()
        if (i.action) expect(resolveActionIcon(getHotkeyById(i.action)?.icon), label).toBeDefined()
        if (i.icon) expect(WHATS_NEW_ICONS[i.icon], label).toBeDefined()
        expect(Boolean(i.notice || i.screen || i.action || i.icon), label).toBe(true)
      }
    }
  })
})

describe('appScreenPath', () => {
  it('a cluster report under the selected cluster, else the Clusters report', () => {
    expect(appScreenPath('kubeconfig', () => null)).toBe('/kubeconfig')
    expect(appScreenPath('cluster-dashboard', r => `/c/dev/reports/${r}`)).toBe('/c/dev/reports/cluster-dashboard')
    expect(appScreenPath('cluster-dashboard', () => null)).toBe('/clusters')
  })
})
