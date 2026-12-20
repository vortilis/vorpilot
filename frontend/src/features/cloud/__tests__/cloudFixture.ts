/**
 * cloudFixture.ts — synthetic units, clusters and job snapshots for the
 * wizard's tests (made-up accounts and projects).
 */
import { backend } from '../../../../wailsjs/go/models'

export function unit(fields: Partial<backend.CloudJobUnit>): backend.CloudJobUnit {
  return backend.CloudJobUnit.createFrom({
    id: 'u', stage: 'clusters', identity: 'ann@example.com', scope: '', cluster: '', state: 'pending',
    class: '', message: '', durationMs: 0, ...fields,
  })
}

export function cluster(fields: Partial<backend.CloudCluster>): backend.CloudCluster {
  return backend.CloudCluster.createFrom({
    key: 'k', provider: 'gcp', identity: 'ann@example.com', scope: 'demo', region: 'europe-west1', name: 'main',
    account: 'demo', id: 'projects/demo/locations/europe-west1/clusters/main', server: 'https://34.1.2.3',
    version: '1.33', status: 'RUNNING', privateOnly: false, notReady: false, staticCredentials: false, added: '',
    ignored: false, ...fields,
  })
}

export function snapshot(fields: Partial<backend.CloudJobSnapshot>): backend.CloudJobSnapshot {
  return backend.CloudJobSnapshot.createFrom({
    id: 'j1', kind: 'discover', provider: 'gcp', state: 'running', seq: 0, units: [], clusters: [], sourceJobId: '',
    estimateMs: -1, ...fields,
  })
}
