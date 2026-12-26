/**
 * notices.test.ts — the shipped manifest still describes what we ship.
 *
 * Catches the ordinary drift: a dependency is added and nobody re-runs `make notices`, so
 * a component ships with no notice at all. Checks DIRECT dependencies only — the full
 * regeneration needs the network and about a minute, which does not belong in a unit
 * suite, and a direct dependency going missing is the failure that actually happens.
 *
 * Structural assertions ride along, because a manifest that is present but malformed
 * discharges nothing: an entry with no licence is not a notice.
 */

import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import notices from '../notices.generated.json'
import pkg from '../../../package.json'

interface Notice {
  name: string
  version: string
  license: string
  copyright: string
  source: string
}

const entries = notices as Notice[]
const names = new Set(entries.map((e) => e.name))

/** Go module paths reported by go-licenses are licence-scoped, so match by prefix. */
function hasGoModule(modulePath: string): boolean {
  return [...names].some((n) => n === modulePath || n.startsWith(modulePath + '/'))
}

describe('notices manifest', () => {
  it('covers every direct npm dependency', () => {
    const missing = Object.keys(pkg.dependencies ?? {}).filter((dep) => !names.has(dep))
    expect(missing, `run \`make notices\` in desktop/ — missing: ${missing.join(', ')}`).toEqual([])
  })

  // Direct requires of the repository's go.mod that never reach the Desktop binary: the
  // module also carries Scout's tests. Checked against `go list -deps ./desktop`
  // (2026-11-10); a new require lands here only when the same check says the
  // app does not link it, otherwise run `make notices`.
  const NOT_IN_DESKTOP = new Set([
    'github.com/stretchr/testify', // tests
    'go.uber.org/goleak', // tests
    'gopkg.in/yaml.v3', // tests
    'k8s.io/apiextensions-apiserver', // integration tests (envtest)
    'sigs.k8s.io/controller-runtime', // integration tests (envtest)
  ])

  it('covers the direct Go requires', () => {
    // Parsed rather than hard-coded so a new require is caught the same way.
    // From cwd (frontend/) rather than import.meta.url: the test environment does not
    // give the module a file: URL.
    const goMod = readFileSync(resolve(process.cwd(), '../go.mod'), 'utf8')
    const block = /require\s*\(([\s\S]*?)\)/.exec(goMod)?.[1] ?? ''
    const required = block
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith('//') && !l.includes('// indirect'))
      .map((l) => l.split(/\s+/)[0])
      // Our own module is not a third-party notice.
      .filter((m) => m && !m.startsWith('vortilis.com/') && !NOT_IN_DESKTOP.has(m))

    const missing = required.filter((m) => !hasGoModule(m))
    expect(missing, `run \`make notices\` in desktop/ — missing: ${missing.join(', ')}`).toEqual([])
  })

  it('gives every component a name, version and licence', () => {
    const broken = entries.filter((e) => !e.name || !e.license || e.license === 'Unknown')
    expect(broken.map((e) => e.name)).toEqual([])
  })

  it('carries the bundled font, which no dependency scanner can see', () => {
    // Nunito is a committed .woff2, not a dependency; OFL-1.1 requires the licence to
    // travel with it. It lives in scripts/notices-manual.json and is easy to lose.
    const font = entries.find((e) => e.name === 'Nunito')
    expect(font?.license).toBe('OFL-1.1')
    expect(font?.copyright).toMatch(/Copyright/)
  })

  it('carries the data built into the app, with the words of the repository\'s NOTICE', () => {
    const words = (text: string) => text.replace(/\s+/g, ' ')
    const notice = words(readFileSync(resolve(process.cwd(), '../NOTICE'), 'utf8'))
    for (const name of ['OpenCost public prices', 'Google Cloud Platform Pricing and Cost Calculator', 'endoflife.date']) {
      const entry = entries.find((e) => e.name === name)
      expect(entry?.copyright, name).toMatch(/Copyright/)
      expect(notice).toContain(words(entry!.copyright))
    }
  })

  it('includes the Windows-only dependencies, not just the host platform ones', () => {
    // The manifest is generated on macOS. Without unioning GOOS targets these are absent
    // and the Windows binary ships with an incomplete notice.
    expect(hasGoModule('github.com/wailsapp/go-webview2')).toBe(true)
    expect(hasGoModule('github.com/charmbracelet/x/conpty')).toBe(true)
  })
})
