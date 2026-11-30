/**
 * exec-session-audit.test.ts — Static regression guard against leaked exec sessions.
 *
 * Goal: every CreateExecSession / createExecSession call in the file-browser
 * adapter layer must be either (a) inside the ExecSessionAdapter factory
 * (wailsExecAdapter.create / makeGrpcWebExecAdapter.create), or (b) inside
 * a withExecSession(...) callback. Anything else is a potential new leak.
 *
 * Strategy: line-based scan. For each CreateExecSession/createExecSession
 * callsite, require one of:
 *   - the enclosing line contains "// audit: adapter-factory"
 *   - the line immediately above contains "// audit: adapter-factory"
 *
 * Implementation keeps it simple: every legitimate callsite gets an inline
 * audit marker comment that the test recognises. Anything without a marker
 * fails the test. This makes the guard explicit and searchable instead of
 * fragile regex heuristics.
 *
 * Only TWO legitimate raw callsites remain in the file-browser adapter
 * layer — both inside their respective factory `create()` methods.
 */
import { describe, test, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const FILES_TO_CHECK = [
  'src/services/adapters/wails-files.ts',
  'src/services/adapters/grpcWeb-files.ts',
]

// Callsites that are legitimate MUST be tagged with this marker comment
// on the same line or the line immediately above. Both factory-internal
// callsites carry it.
const AUDIT_MARKER = /audit:\s*adapter-factory/

// Matches CreateExecSession( and createExecSession( as whole tokens; excludes
// `client.createExecSession(` (the gRPC-Web proto method on the Connect client)
// which only appears inside grpcWeb-sessions.ts (not in FILES_TO_CHECK) and
// `_createExecSession(` import aliases in grpcWeb.ts / wails.ts.
// Word-boundary prefix excludes dotted member access and underscore prefixes.
const CALLSITE_RE = /(?<![.\w])(?:CreateExecSession|createExecSession)\(/

describe('exec session audit', () => {
  test('every file-browser CreateExecSession callsite is audit-marked', () => {
    const violations: string[] = []
    for (const rel of FILES_TO_CHECK) {
      const src = readFileSync(resolve(process.cwd(), rel), 'utf-8')
      const lines = src.split('\n')
      lines.forEach((line, i) => {
        // Skip comments-only lines.
        if (/^\s*(\/\/|\*)/.test(line)) return
        if (!CALLSITE_RE.test(line)) return
        const hasMarkerOnLine = AUDIT_MARKER.test(line)
        const hasMarkerAbove = i > 0 && AUDIT_MARKER.test(lines[i - 1])
        if (!hasMarkerOnLine && !hasMarkerAbove) {
          violations.push(`${rel}:${i + 1}  ${line.trim()}`)
        }
      })
    }
    expect(
      violations,
      `Regression: un-audited exec-session callsite(s). ` +
      `Either wrap in withExecSession() or add '// audit: adapter-factory' ` +
      `to the factory's create() method. Offenders:\n  ` +
      violations.join('\n  '),
    ).toEqual([])
  })

  test('at least one withExecSession() call exists in each file', () => {
    // Sanity: guards against accidental deletion of all withExecSession
    // usage while leaving adapter-factory markers intact.
    for (const rel of FILES_TO_CHECK) {
      const src = readFileSync(resolve(process.cwd(), rel), 'utf-8')
      expect(
        src.match(/withExecSession\(/g)?.length ?? 0,
        `${rel}: expected >=1 withExecSession(...) call — did you revert a refactor?`,
      ).toBeGreaterThan(0)
    }
  })
})
