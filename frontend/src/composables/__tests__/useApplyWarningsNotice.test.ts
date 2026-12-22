/**
 * useApplyWarningsNotice.test.ts — the notice after a write: queued with only
 * what the dry-run did not show, naming the cluster by its label; nothing new
 * queues nothing, nor does a cluster gone from the live catalog.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

vi.mock('@/lib/clusterDisplay', () => ({ useClusterDisplayName: () => (id: string) => `label-of-${id}` }))
const catalog = { isLive: true, held: new Set(['c1']) }
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({
    get isLive() { return catalog.isLive },
    getCluster: (id: string) => (catalog.held.has(id) ? { context: id } : undefined),
  }),
}))

import { useApplyWarningsNotice } from '../useApplyWarningsNotice'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { APPLY_WARNED_TITLE, applyWarnings } from '@/lib/applyWarnings'
import type { ResourceApplyResult } from '@/services/adapters/types'

const doc = (warnings: string[]): ResourceApplyResult => ({
  documentIndex: 0, apiVersion: 'v1', kind: 'Pod', name: 'p', namespace: 'ns', status: 'SUCCESS', warnings,
})

describe('useApplyWarningsNotice', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    catalog.isLive = true
    catalog.held = new Set(['c1'])
  })

  it('a cluster gone from the live catalog gets no notice; before the first live list it does', () => {
    const store = useActionDialogsStore()
    const after = applyWarnings([doc(['late'])])
    useApplyWarningsNotice().noticeUnseen({ clusterId: 'gone', title: APPLY_WARNED_TITLE, after })
    expect(store.notices).toHaveLength(0)

    catalog.isLive = false
    useApplyWarningsNotice().noticeUnseen({ clusterId: 'gone', title: APPLY_WARNED_TITLE, after })
    expect(store.notices).toHaveLength(1)
  })

  it('queues only the unseen warnings, naming the cluster', () => {
    const store = useActionDialogsStore()
    useApplyWarningsNotice().noticeUnseen({
      clusterId: 'c1', title: APPLY_WARNED_TITLE,
      before: applyWarnings([doc(['seen'])]), after: applyWarnings([doc(['seen', 'new'])]),
    })
    expect(store.notices).toHaveLength(1)
    expect(store.notices[0]).toMatchObject({
      clusterId: 'c1', title: APPLY_WARNED_TITLE, message: 'Cluster label-of-c1 sent these warnings.',
      clusterWarnings: ['Pod/p: new'],
    })
  })

  it('nothing new → no notice', () => {
    const store = useActionDialogsStore()
    const w = applyWarnings([doc(['seen'])])
    useApplyWarningsNotice().noticeUnseen({ clusterId: 'c1', title: APPLY_WARNED_TITLE, before: w, after: w })
    useApplyWarningsNotice().noticeUnseen({ clusterId: 'c1', title: APPLY_WARNED_TITLE, after: applyWarnings([doc([])]) })
    expect(store.notices).toHaveLength(0)
  })
})
