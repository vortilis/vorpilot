/**
 * actionDialogsStore.notices.test.ts — the notice queue: the head shows only
 * while no confirmation, custom dialog or hold is open (and comes back after),
 * progress dialogs do not hold it, dismissNotice closes exactly one,
 * dismissNotices drops one cluster's only, holds release once, reset clears.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore } from '../actionDialogsStore'

const notice = (clusterId: string, title: string) => ({ clusterId, title, message: `On ${clusterId}` })

describe('notice queue', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('shows the head, one at a time, in order', () => {
    const store = useActionDialogsStore()
    expect(store.visibleNotice).toBeNull()
    store.notice(notice('a', 'first'))
    store.notice(notice('a', 'second'))
    expect(store.visibleNotice?.title).toBe('first')
    store.dismissNotice(store.visibleNotice!.id)
    expect(store.visibleNotice?.title).toBe('second')
  })

  it('waits for a confirmation, and a confirmation over it hides it until closed', async () => {
    const store = useActionDialogsStore()
    void store.confirm({ title: 'Delete?', message: '', resourceNames: [] })
    store.notice(notice('a', 'later'))
    expect(store.visibleNotice).toBeNull()
    store.resolveConfirm('cancel')
    expect(store.visibleNotice?.title).toBe('later')

    void store.confirm({ title: 'Leave?', message: '', resourceNames: [] })
    expect(store.visibleNotice).toBeNull()
    store.resolveConfirm('confirm')
    expect(store.visibleNotice?.title).toBe('later')
  })

  it('waits for a custom dialog and a hold, not for a progress dialog', () => {
    const store = useActionDialogsStore()
    store.notice(notice('a', 'n'))
    void store.showCustomDialog('action.scale', {})
    expect(store.visibleNotice).toBeNull()
    store.closeCustomDialog('action.scale')
    expect(store.visibleNotice).not.toBeNull()

    const release = store.holdNotices()
    const second = store.holdNotices()
    expect(store.visibleNotice).toBeNull()
    release()
    release() // a second call does nothing
    expect(store.visibleNotice).toBeNull()
    second()
    expect(store.visibleNotice).not.toBeNull()

    store.startBulkProgress('bulk', 'Scaling', ['a'])
    expect(store.visibleNotice).not.toBeNull()
  })

  it('dismissNotice closes exactly one, and an unknown id nothing', () => {
    const store = useActionDialogsStore()
    store.notice(notice('a', 'one'))
    store.notice(notice('a', 'two'))
    const id = store.visibleNotice!.id
    store.dismissNotice(id)
    store.dismissNotice(id)
    store.dismissNotice(9999)
    expect(store.notices.map((n) => n.title)).toEqual(['two'])
  })

  it('dismissNotices drops one cluster\'s notices only; reset drops all', () => {
    const store = useActionDialogsStore()
    store.notice(notice('a', 'a1'))
    store.notice(notice('b', 'b1'))
    store.notice(notice('a', 'a2'))
    store.dismissNotices('a')
    expect(store.notices.map((n) => n.title)).toEqual(['b1'])
    const stale = store.holdNotices()
    store.reset()
    expect(store.notices).toHaveLength(0)
    store.notice(notice('c', 'c1'))
    expect(store.visibleNotice?.title).toBe('c1') // reset also cleared the hold
    stale() // a release from before the reset changes nothing
    store.holdNotices()
    expect(store.visibleNotice).toBeNull()
  })

  it('dismissActionDialogs leaves the queue alone', () => {
    const store = useActionDialogsStore()
    store.notice(notice('a', 'kept'))
    store.dismissActionDialogs()
    expect(store.visibleNotice?.title).toBe('kept')
  })

  it('keeps its own copy of the warning lines', () => {
    const store = useActionDialogsStore()
    const lines = ['Deployment/a: x']
    store.notice({ ...notice('a', 'w'), clusterWarnings: lines })
    lines.push('changed later')
    expect(store.visibleNotice?.clusterWarnings).toEqual(['Deployment/a: x'])
  })
})
