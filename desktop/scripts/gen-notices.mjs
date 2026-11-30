#!/usr/bin/env node
/**
 * gen-notices.mjs — builds the third-party notices manifest that ships inside the app.
 *
 * Why a generator and not a hand-kept list: the obligation covers everything we
 * distribute, and the curated list on the marketing site covers ~43 "significant"
 * packages out of ~180 actually linked. A list maintained by hand is a list that
 * silently stops matching the binary.
 *
 * WHAT IT COLLECTS
 *   Go   — `go-licenses report ./...` for the licence type, joined with `go list -deps`
 *          for module path, version and the module directory in GOMODCACHE. One run from
 *          desktop/ covers Scout too: the app imports Scout's packages, so they and their
 *          deps are already in this import graph.
 *   npm  — `license-checker-rseidelsohn --production`, which is accurate only because
 *          build-only tooling was moved out of `dependencies` (see 6d8ee894); otherwise
 *          it reports lightningcss and its MPL-2.0 as if we shipped it.
 *
 * COPYRIGHT IS THE POINT, not decoration. MIT requires reproducing "the above copyright
 * notice" — the holder's line for EACH package, not just the licence body. So the script
 * reads the actual LICENSE file out of the module directory and extracts that line, and
 * falls back to NOTICE (Apache-2.0 keeps the holder there, its LICENSE being the plain
 * unmodified text with a `[yyyy] [name of copyright owner]` placeholder).
 *
 * FIRST-PARTY IS DROPPED: `vortilis.com/vorpilot/*` on the Go side, the root
 * `frontend` package on the npm side. Our own code is not a third-party notice.
 *
 * FAILS LOUDLY on a third-party package whose licence could not be resolved. A silent
 * skip is how a notice goes missing, and missing is the one outcome this file exists to
 * prevent. Today there are none — every Unknown is first-party.
 *
 * Usage: node scripts/gen-notices.mjs   (or `make notices` from desktop/)
 */

import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync, existsSync, readdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
// desktop/: `./...` from here is exactly the Desktop binary's import graph (Scout's
// packages come in through it); the repository root would add Scout's tools and tests.
const VORP_DIR = resolve(SCRIPT_DIR, '..')
const FRONTEND_DIR = resolve(VORP_DIR, '..', 'frontend')
const OUT_FILE = join(FRONTEND_DIR, 'src/assets/notices.generated.json')

/** Import-path prefixes that are our own code, not a third-party dependency. */
const FIRST_PARTY_GO = ['vortilis.com/vorpilot']
/** The root package of the frontend workspace, reported by license-checker as UNLICENSED. */
const FIRST_PARTY_NPM = 'frontend'

/**
 * Dual licences we elect, and compound ones we keep verbatim.
 *
 * dompurify ships "MPL-2.0 OR Apache-2.0" — a choice, and we take Apache-2.0 so no
 * copyleft obligation attaches. Recorded here rather than in a comment somewhere because
 * the election is a legal decision and has to be visible where it is made.
 */
const LICENSE_ELECTION = {
  '(MPL-2.0 OR Apache-2.0)': 'Apache-2.0',
}

/** Placeholder copyright lines that carry no holder — the canonical Apache-2.0 text. */
const PLACEHOLDER = /\[yyyy\]|\[name of copyright owner\]|<YEAR>|<OWNER>|\[fullname\]/i

/**
 * How far into a licence file a real holder line can plausibly be.
 *
 * Not cosmetic. Apache-2.0's own body contains "...copyright notice that is included in
 * or attached to..." in section 4, roughly a hundred lines down, and scanning the whole
 * file happily returned that fragment as k8s.io/client-go's copyright. A genuine notice
 * sits at the top (MIT/BSD) or in NOTICE — never in the middle of a paragraph.
 */
const HOLDER_SCAN_LINES = 12

/**
 * Platforms whose binaries we ship. The Go import graph is NOT the same for all of them —
 * a Windows build links github.com/wailsapp/go-webview2 and charmbracelet/x/conpty, and
 * neither appears when the graph is resolved on macOS. Generating on one host would leave
 * the notices for the other two binaries incomplete, which is the exact failure this file
 * exists to prevent. So: resolve once per target and union the results.
 */
const GO_TARGETS = ['darwin', 'linux', 'windows']

/**
 * Build tags of the shipped binaries, so the graph is the one `wails build` links. Without
 * them every file behind a tag drops out, and with it whatever only that file imports —
 * Wails' asset MIME detection (gabriel-vasile/mimetype) and its Windows notifications
 * (go-toast) were missing from the notices exactly that way. `desktop`, `production` and
 * `wv2runtime.download` are the tags Wails adds itself. A union: listing a package one
 * build does not link costs a line, missing one a licence obligation.
 */
const GO_BUILD_TAGS = 'desktop,production,wv2runtime.download'

function run(cmd, args, cwd, env) {
  return execFileSync(cmd, args, {
    cwd,
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
    env: env ? { ...process.env, ...env } : process.env,
  })
}

/**
 * First genuine copyright line in a licence-ish file, or '' if there is none.
 *
 * Requires a year on the line: that is what separates "Copyright (c) 2016 Microsoft" from
 * a sentence in the licence body that merely starts with the word. Costs us holders
 * written without a year, which then fall back to the package's declared publisher.
 */
function copyrightFrom(filePath) {
  if (!filePath || !existsSync(filePath)) return ''
  let text
  try {
    text = readFileSync(filePath, 'utf8')
  } catch {
    return ''
  }
  for (const line of text.split('\n').slice(0, HOLDER_SCAN_LINES)) {
    const t = line.trim()
    if (!/^(copyright|\(c\)|©)\b/i.test(t)) continue
    if (PLACEHOLDER.test(t)) continue
    return t.replace(/\s+/g, ' ')
  }
  return ''
}

/**
 * Candidate licence files in a module directory, most likely first.
 *
 * Returns a LIST rather than one file because Apache-2.0 modules keep the plain
 * unmodified licence text — placeholder holder and all — in LICENSE and the actual
 * attribution in NOTICE. Stopping at LICENSE loses the holder for every one of them.
 */
function licenseFilesIn(dir) {
  if (!dir || !existsSync(dir)) return []
  let names
  try {
    names = readdirSync(dir)
  } catch {
    return []
  }
  const rank = (n) => (/^licen[sc]e/i.test(n) ? 0 : /^notice/i.test(n) ? 1 : /^copying/i.test(n) ? 2 : 9)
  return names
    .filter((n) => rank(n) < 9)
    .sort((a, b) => rank(a) - rank(b))
    .map((n) => join(dir, n))
}

/** First holder line found across a module's licence files. */
function copyrightForDir(dir) {
  for (const f of licenseFilesIn(dir)) {
    const c = copyrightFrom(f)
    if (c) return c
  }
  return ''
}

function isFirstPartyGo(importPath) {
  return FIRST_PARTY_GO.some((p) => importPath === p || importPath.startsWith(p + '/'))
}

// ── Go ────────────────────────────────────────────────────────────────────────
function collectGoFor(goos) {
  // CGO_ENABLED=1 because Go turns cgo off when GOOS is not the host's, and the Linux and
  // macOS Wails frontends are cgo files — listing needs no C toolchain for the target.
  const env = {
    GOOS: goos,
    CGO_ENABLED: '1',
    GOFLAGS: [process.env.GOFLAGS, `-tags=${GO_BUILD_TAGS}`].filter(Boolean).join(' '),
  }
  // go-licenses writes progress and per-package warnings to stderr; only stdout is data.
  const report = run('go-licenses', ['report', './...'], VORP_DIR, env)
  const licenseByPkg = new Map()
  for (const line of report.split('\n')) {
    const [pkg, , type] = line.split(',')
    if (pkg && type) licenseByPkg.set(pkg.trim(), type.trim())
  }

  const listed = run(
    'go',
    ['list', '-deps', '-f', '{{if .Module}}{{.ImportPath}}|{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}{{end}}', './...'],
    VORP_DIR,
    env,
  )

  // The report's rows are already LICENCE-SCOPED units, not packages: go-licenses emits
  // one row per distinct licence it found, so k8s.io/client-go appears once (Apache-2.0)
  // and k8s.io/client-go/third_party/forked/golang/template appears separately
  // (BSD-3-Clause), because that vendored fork carries its own LICENSE. Both belong in the
  // notices, and neither should overwrite the other — so the report drives the list and
  // `go list` is consulted only for the version and the directory to read the holder from.
  //
  // Joining the other way round (package → licence by exact path) is what mislabelled
  // client-go BSD-3-Clause: every ordinary client-go package misses the map, only the fork
  // matches, and the fork's licence wins by default.
  const mods = []
  for (const line of listed.split('\n')) {
    if (!line.trim()) continue
    const [, modPath, modVersion, modDir] = line.split('|')
    if (modPath && !mods.some((m) => m.path === modPath)) {
      mods.push({ path: modPath, version: modVersion || '', dir: modDir || '' })
    }
  }
  // Longest first, so k8s.io/client-go wins over k8s.io for a client-go path.
  mods.sort((a, b) => b.path.length - a.path.length)

  const out = []
  for (const [pkg, license] of licenseByPkg) {
    if (isFirstPartyGo(pkg) || license === 'Unknown') continue
    const mod = mods.find((m) => pkg === m.path || pkg.startsWith(m.path + '/'))
    if (!mod) continue // not part of this build's module graph
    // A vendored fork keeps its LICENSE in its own subdirectory, not at the module root.
    const subPath = pkg.slice(mod.path.length)
    const dir = mod.dir ? join(mod.dir, subPath) : ''
    out.push({
      name: pkg,
      version: mod.version,
      license,
      copyright: copyrightForDir(dir) || copyrightForDir(mod.dir),
      source: 'go',
    })
  }
  return out
}

/** Union across every platform we ship, keyed by name. */
function collectGo() {
  const merged = new Map()
  for (const goos of GO_TARGETS) {
    for (const entry of collectGoFor(goos)) {
      if (!merged.has(entry.name)) merged.set(entry.name, entry)
    }
  }
  return [...merged.values()]
}

// ── npm ───────────────────────────────────────────────────────────────────────
function collectNpm() {
  const json = run('npx', ['license-checker-rseidelsohn', '--production', '--json'], FRONTEND_DIR)
  const data = JSON.parse(json)
  const out = []
  for (const [key, v] of Object.entries(data)) {
    const at = key.lastIndexOf('@')
    const name = key.slice(0, at)
    const version = key.slice(at + 1)
    if (name === FIRST_PARTY_NPM) continue
    const raw = v.licenses || 'Unknown'
    const license = LICENSE_ELECTION[raw] || raw
    // Scan the whole package directory, not just the file license-checker points at: an
    // Apache-2.0 package keeps its holder in NOTICE beside the placeholder-bearing LICENSE.
    const copyright =
      (v.licenseFile ? copyrightForDir(dirname(v.licenseFile)) : '') ||
      (v.publisher ? `Copyright (c) ${v.publisher}` : '')
    out.push({ name, version, license, copyright, source: 'npm' })
  }
  return out
}

// ── bundled assets ────────────────────────────────────────────────────────────
/**
 * Components that ship but appear in no manifest, because they are committed files rather
 * than dependencies — today just the Nunito font. A scanner cannot find them by
 * construction, so they are the one part of this list that is maintained by hand.
 */
function collectManual() {
  const file = join(SCRIPT_DIR, 'notices-manual.json')
  if (!existsSync(file)) return []
  const parsed = JSON.parse(readFileSync(file, 'utf8'))
  return (parsed.entries || []).map(({ name, version, license, copyright, source }) => ({
    name,
    version,
    license,
    copyright,
    source: source || 'bundled',
  }))
}

// ── main ──────────────────────────────────────────────────────────────────────
const entries = [...collectGo(), ...collectNpm(), ...collectManual()].sort((a, b) =>
  a.name === b.name ? a.source.localeCompare(b.source) : a.name.localeCompare(b.name),
)

const unresolved = entries.filter((e) => !e.license || e.license === 'Unknown')
if (unresolved.length) {
  console.error('Unresolved licences — refusing to write an incomplete manifest:')
  for (const e of unresolved) console.error(`  ${e.source}  ${e.name}@${e.version}`)
  process.exit(1)
}

// Stable, pretty output: this file is committed and read in diffs.
writeFileSync(OUT_FILE, JSON.stringify(entries, null, 2) + '\n')

const byLicense = {}
for (const e of entries) byLicense[e.license] = (byLicense[e.license] || 0) + 1
const noCopyright = entries.filter((e) => !e.copyright).length

console.log(`notices: ${entries.length} components → ${OUT_FILE}`)
for (const [lic, n] of Object.entries(byLicense).sort((a, b) => b[1] - a[1])) {
  console.log(`  ${String(n).padStart(3)}  ${lic}`)
}
if (noCopyright) console.log(`  (${noCopyright} without a holder line — Apache-2.0 keeps it in NOTICE, absent for some)`)
