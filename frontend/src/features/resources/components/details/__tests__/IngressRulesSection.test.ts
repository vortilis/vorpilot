/**
 * IngressRulesSection.test.ts — Unit tests for Ingress rules parsing logic.
 *
 * Mirrors the component's computed properties for defaultBackend, TLS entries, and rules.
 */

import { describe, test, expect } from 'vitest'

interface TlsEntry { secretName: string; hosts: string[] }
interface RuleRow { host: string; path: string; pathType: string; backend: string }

function parseDefaultBackend(spec: Record<string, unknown> | undefined): string | null {
  const db = spec?.defaultBackend as Record<string, unknown> | undefined
  if (!db) return null
  const svc = db.service as Record<string, unknown> | undefined
  if (!svc) return null
  const port = svc.port as Record<string, unknown> | undefined
  return `${svc.name}:${port?.number ?? port?.name ?? '—'}`
}

function parseTlsEntries(spec: Record<string, unknown> | undefined): TlsEntry[] {
  const tls = spec?.tls
  if (!Array.isArray(tls)) return []
  return tls.map((t: Record<string, unknown>) => ({
    secretName: (t.secretName as string) ?? '—',
    hosts: (t.hosts as string[] | undefined) ?? [],
  }))
}

function parseRules(spec: Record<string, unknown> | undefined): RuleRow[] {
  const raw = spec?.rules
  if (!Array.isArray(raw)) return []
  const rows: RuleRow[] = []
  for (const rule of raw as Record<string, unknown>[]) {
    const host = (rule.host as string) ?? '*'
    const http = rule.http as Record<string, unknown> | undefined
    const paths = (http?.paths as Record<string, unknown>[] | undefined) ?? []
    for (const p of paths) {
      const backend = p.backend as Record<string, unknown> | undefined
      const svc = backend?.service as Record<string, unknown> | undefined
      const port = svc?.port as Record<string, unknown> | undefined
      const backendStr = svc ? `${svc.name}:${port?.number ?? port?.name ?? '—'}` : '—'
      rows.push({
        host,
        path: (p.path as string) ?? '/',
        pathType: (p.pathType as string) ?? '—',
        backend: backendStr,
      })
    }
  }
  return rows
}

describe('IngressRulesSection — parseDefaultBackend', () => {
  test('returns null when no defaultBackend', () => {
    expect(parseDefaultBackend({})).toBeNull()
  })

  test('formats service name and port number', () => {
    const spec = { defaultBackend: { service: { name: 'web', port: { number: 80 } } } }
    expect(parseDefaultBackend(spec)).toBe('web:80')
  })

  test('formats service name with port name fallback', () => {
    const spec = { defaultBackend: { service: { name: 'api', port: { name: 'http' } } } }
    expect(parseDefaultBackend(spec)).toBe('api:http')
  })
})

describe('IngressRulesSection — parseTlsEntries', () => {
  test('returns empty when no tls', () => {
    expect(parseTlsEntries({})).toEqual([])
  })

  test('parses TLS entry with hosts', () => {
    const spec = { tls: [{ secretName: 'tls-cert', hosts: ['example.com', 'api.example.com'] }] }
    const entries = parseTlsEntries(spec)
    expect(entries).toHaveLength(1)
    expect(entries[0].secretName).toBe('tls-cert')
    expect(entries[0].hosts).toEqual(['example.com', 'api.example.com'])
  })
})

describe('IngressRulesSection — parseRules', () => {
  test('returns empty when no rules', () => {
    expect(parseRules({})).toEqual([])
  })

  test('parses host/path/pathType/backend', () => {
    const spec = {
      rules: [{
        host: 'example.com',
        http: {
          paths: [{
            path: '/api',
            pathType: 'Prefix',
            backend: { service: { name: 'api', port: { number: 8080 } } },
          }],
        },
      }],
    }
    const rows = parseRules(spec)
    expect(rows).toHaveLength(1)
    expect(rows[0].host).toBe('example.com')
    expect(rows[0].path).toBe('/api')
    expect(rows[0].pathType).toBe('Prefix')
    expect(rows[0].backend).toBe('api:8080')
  })

  test('missing host defaults to *', () => {
    const spec = { rules: [{ http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: 'web', port: { number: 80 } } } }] } }] }
    expect(parseRules(spec)[0].host).toBe('*')
  })
})
