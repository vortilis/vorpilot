/**
 * kubeconfigLabels.test.ts — the kubeconfig page's words for the model's
 * codes: a user's way of signing in, a context's state in the app (from the
 * catalog), a server's host, and problem severities per entity and in total.
 */
import { describe, expect, it } from 'vitest'
import type { backend } from '../../../../wailsjs/go/models'
import type { ClusterInfo } from '@/services/adapters/types'
import { authSummary, commandName, contextState, serverHost, severityCounts, worstSeverities } from '../kubeconfigLabels'

const user = (fields: Partial<backend.KubeconfigViewUser>) => fields as backend.KubeconfigViewUser
const cluster = (status: string, reason?: string) => ({ context: 'c', status, reason }) as ClusterInfo

describe('authSummary', () => {
  it('names the exec command, the provider, a JWT and a certificate', () => {
    expect(authSummary(user({ auth: 'exec', exec: { command: 'C:\\tools\\kubelogin.exe' } as backend.KubeconfigViewExec }))).toBe('exec · kubelogin.exe')
    expect(authSummary(user({ auth: 'auth-provider', authProvider: { name: 'oidc', configKeys: [] } }))).toBe('auth-provider · oidc')
    expect(authSummary(user({ auth: 'token', token: { jwt: true } as backend.KubeconfigViewToken }))).toBe('token (JWT)')
    expect(authSummary(user({ auth: 'client-certificate', certificate: { commonName: 'jane' } as backend.KubeconfigViewCertificate }))).toBe('client certificate · jane')
    expect(authSummary(user({ auth: 'none' }))).toBe('no credentials')
  })
})

describe('contextState', () => {
  it('reads the catalog the way the cluster switcher does', () => {
    expect(contextState(cluster('CLUSTER_STATUS_HEALTHY'), false).label).toBe('Connected')
    expect(contextState(cluster('CLUSTER_STATUS_UNVERIFIED'), false).label).toBe('Sign-in needed')
    expect(contextState(cluster('CLUSTER_STATUS_UNKNOWN', 'CLUSTER_STATUS_REASON_NEEDS_AUTH'), false).label).toBe('Sign-in needed')
    expect(contextState(cluster('CLUSTER_STATUS_UNHEALTHY'), false)).toEqual({ label: 'Unreachable', tone: 'danger' })
    expect(contextState(cluster('CLUSTER_STATUS_UNKNOWN'), false).label).toBe('Not checked yet')
  })

  it('tells a context Scout leaves out from one still being checked', () => {
    expect(contextState(undefined, true).label).toBe('Not shown in VorPilot')
    expect(contextState(undefined, false).label).toBe('Checking…')
  })
})

describe('helpers', () => {
  it('takes the host of a server and the name of a command', () => {
    expect(serverHost('https://api.example.com:6443/path')).toBe('api.example.com:6443')
    expect(serverHost('not a url')).toBe('not a url')
    expect(commandName('/usr/bin/aws')).toBe('aws')
  })

  it('keeps the worst severity of each entity and counts them all', () => {
    const problems = [
      { severity: 'info', entityId: 'a' },
      { severity: 'error', entityId: 'a' },
      { severity: 'warning', entityId: 'b' },
      { severity: 'error', entityId: '' },
    ] as backend.KubeconfigViewProblem[]
    expect([...worstSeverities(problems)]).toEqual([['a', 'error'], ['b', 'warning']])
    expect(severityCounts(problems)).toEqual({ error: 2, warning: 1, info: 1 })
  })
})
