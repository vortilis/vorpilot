/**
 * useKubeconfigEdit.test.ts — the page's edits: a done edit is kept for Undo
 * and reloads the model; a refusal returns Go's sentence and, for a changed
 * file, reloads; Undo restores and forgets the edit; what a cluster has open
 * is counted from the pinned views, the open cluster, the panel and the live
 * port-forwards.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { shallowRef } from 'vue'
import { useKubeconfigEdit } from '../useKubeconfigEdit'

const EditKubeconfig = vi.fn()
const UndoKubeconfigEdit = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  EditKubeconfig: (req: unknown) => EditKubeconfig(req),
  UndoKubeconfigEdit: (id: string) => UndoKubeconfigEdit(id),
}))
vi.mock('@/stores/pinnedViewsStore', () => ({
  usePinnedViewsStore: () => ({ pinnedViews: [{ cluster: 'prod' }, { cluster: 'prod' }, { cluster: 'dev' }] }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ cluster: 'prod' }) }))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ tabs: [{ shellClusterId: 'prod' }, { resourceRef: { clusterId: 'prod' } }, { shellClusterId: 'dev' }] }),
}))
vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({
    sessions: new Map([
      ['a', { clusterId: 'prod', status: 'active' }],
      ['b', { clusterId: 'prod', status: 'closed' }],
      ['c', { clusterId: 'dev', status: 'active' }],
    ]),
  }),
}))

const request = {
  op: 'set-namespace', file: '/f', name: 'prod', newName: '', value: 'x', cluster: '', user: '', namespace: '',
  entries: [], deleteUnused: false,
}

describe('useKubeconfigEdit', () => {
  const reload = vi.fn()

  beforeEach(() => {
    reload.mockReset().mockResolvedValue(undefined)
    EditKubeconfig.mockReset()
    UndoKubeconfigEdit.mockReset().mockResolvedValue(undefined)
  })

  it('keeps a done edit for Undo and reloads', async () => {
    EditKubeconfig.mockResolvedValue({ editId: 'e1', files: ['config'] })
    const edit = useKubeconfigEdit(shallowRef(null), reload)
    expect(await edit.run(request, { '/f': 'h' })).toBe('')
    expect(EditKubeconfig.mock.calls[0][0]).toMatchObject({ op: 'set-namespace', hashes: { '/f': 'h' } })
    expect(edit.lastEdit.value).toEqual({ id: 'e1', files: ['config'] })
    expect(reload).toHaveBeenCalledTimes(1)

    await edit.undo()
    expect(UndoKubeconfigEdit).toHaveBeenCalledWith('e1')
    expect(edit.lastEdit.value).toBeNull()
  })

  it("returns Go's sentence and reloads after a changed file", async () => {
    EditKubeconfig.mockRejectedValue('file-changed: config changed since the page read it.')
    const edit = useKubeconfigEdit(shallowRef(null), reload)
    expect(await edit.run(request, {})).toBe('config changed since the page read it.')
    expect(reload).toHaveBeenCalledTimes(1)

    EditKubeconfig.mockRejectedValue('name-taken: taken')
    expect(await edit.run(request, {})).toBe('taken')
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('forgets an edit Go can no longer undo', async () => {
    EditKubeconfig.mockResolvedValue({ editId: 'e1', files: ['config'] })
    UndoKubeconfigEdit.mockRejectedValue('undo-unavailable: that edit can no longer be undone.')
    const edit = useKubeconfigEdit(shallowRef(null), reload)
    await edit.run(request, {})
    await edit.undo()
    expect(edit.lastEdit.value).toBeNull()
    expect(edit.undoError.value).toContain('can no longer be undone')
  })

  it('counts what a cluster has open in the app', () => {
    const edit = useKubeconfigEdit(shallowRef(null), reload)
    expect(edit.clusterImpact('prod')).toEqual({ pinnedViews: 2, open: true, panelTabs: 2, portForwards: 1 })
    expect(edit.clusterImpact('dev')).toEqual({ pinnedViews: 1, open: false, panelTabs: 1, portForwards: 1 })
  })
})
