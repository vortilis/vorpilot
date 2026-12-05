/**
 * kubeconfigFixture.ts — a kubeconfig page model for the page's tests: two
 * files; an OIDC user shared by two contexts; a context overridden by the
 * first file; a context whose user no file defines; an unused cluster and an
 * overridden one.
 */
import type { backend } from '../../../../wailsjs/go/models'

export const FIRST = '/home/u/.kube/config'
export const SECOND = '/home/u/.kube/stage.yaml'

function context(id: string, name: string, file: string, fields: Partial<backend.KubeconfigViewContext> = {}): backend.KubeconfigViewContext {
  return {
    id, name, file, shadowedBy: '', cluster: '', user: '', namespace: '',
    clusterId: '', userId: '', current: false, ...fields,
  }
}

function cluster(id: string, name: string, file: string, fields: Partial<backend.KubeconfigViewCluster> = {}): backend.KubeconfigViewCluster {
  return {
    id, name, file, shadowedBy: '', server: `https://${name}.example.com:6443`, proxyUrl: '',
    tls: 'ca-data', caFile: '', tlsServerName: '', used: true, ...fields,
  } as backend.KubeconfigViewCluster
}

function user(id: string, name: string, file: string, fields: Partial<backend.KubeconfigViewUser> = {}): backend.KubeconfigViewUser {
  return {
    id, name, file, shadowedBy: '', auth: 'token', certificateFile: '', keyFile: '', tokenFile: '',
    username: '', actsAs: '', actsAsUid: '', actsAsGroups: [], actsAsExtraKeys: [],
    used: true, ...fields,
  } as backend.KubeconfigViewUser
}

export function kubeconfigFixture(): backend.KubeconfigView {
  return {
    files: [
      { path: FIRST, label: 'config', order: 1, exists: true, size: 2048, modified: '2026-06-01T10:00:00Z', error: '', contexts: 2, hash: 'h1', writable: true, unsupported: '', duplicateOf: '' },
      { path: SECOND, label: 'stage.yaml', order: 2, exists: true, size: 1024, modified: '2026-06-01T11:00:00Z', error: '', contexts: 3, hash: 'h2', writable: true, unsupported: '', duplicateOf: '' },
    ],
    currentContext: 'stage',
    contexts: [
      context('context:1:prod', 'prod', FIRST, { cluster: 'prod', user: 'oidc', clusterId: 'cluster:1:prod', userId: 'user:1:oidc', namespace: 'payments' }),
      context('context:1:twice', 'twice', FIRST, { cluster: 'prod', user: 'oidc', clusterId: 'cluster:1:prod', userId: 'user:1:oidc' }),
      context('context:2:twice', 'twice', SECOND, { shadowedBy: FIRST, cluster: 'stage' }),
      context('context:2:stage', 'stage', SECOND, { cluster: 'stage', user: 'ghost', clusterId: 'cluster:2:stage', current: true }),
      context('context:2:anon', 'anon', SECOND, { cluster: 'stage', clusterId: 'cluster:2:stage' }),
    ],
    clusters: [
      cluster('cluster:1:prod', 'prod', FIRST),
      cluster('cluster:1:stage-old', 'stage-old', FIRST, { used: false }),
      cluster('cluster:2:stage', 'stage', SECOND),
      cluster('cluster:2:prod', 'prod', SECOND, { shadowedBy: FIRST, used: false }),
    ],
    users: [
      user('user:1:oidc', 'oidc', FIRST, { auth: 'exec', exec: { command: '/usr/local/bin/kubelogin', apiVersion: 'client.authentication.k8s.io/v1', args: ['get-token', '--oidc-client-secret', '<hidden>'], hiddenArgs: 0, env: ['HOME'], installHint: '', path: '/usr/local/bin/kubelogin', interaction: 'interactive' } as backend.KubeconfigViewExec }),
    ],
    problems: [
      { severity: 'warning', code: 'context-missing-user', message: 'Context "stage" uses user "ghost", which no file defines: its requests go without credentials.', entityId: 'context:2:stage', file: SECOND },
      { severity: 'warning', code: 'shadowed', message: 'Context "twice" in stage.yaml is overridden by the one in config.', entityId: 'context:2:twice', file: SECOND },
      { severity: 'info', code: 'unused', message: 'Cluster "stage-old" is not used by any context.', entityId: 'cluster:1:stage-old', file: FIRST },
    ],
    loadFails: false,
    partial: false,
  } as backend.KubeconfigView
}
