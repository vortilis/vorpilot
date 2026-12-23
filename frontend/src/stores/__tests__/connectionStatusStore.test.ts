/**
 * connectionStatusStore.test.ts — publish/subscribe channel + owner-guard semantics.
 */
import { describe, test, expect, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useConnectionStatusStore } from '../connectionStatusStore'

describe('connectionStatusStore', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('starts empty', () => {
    expect(useConnectionStatusStore().current).toBeNull()
  })

  test('setStatus publishes owner/cluster/message', () => {
    const s = useConnectionStatusStore()
    s.setStatus('resource-list', 'prod', 'Connection lost — reconnecting…')
    expect(s.current).toEqual({ owner: 'resource-list', clusterId: 'prod', message: 'Connection lost — reconnecting…' })
  })

  test('a newer owner overwrites the current status', () => {
    const s = useConnectionStatusStore()
    s.setStatus('resource-list', 'prod', 'A')
    s.setStatus('cluster-dashboard', 'prod', 'B')
    expect(s.current).toEqual({ owner: 'cluster-dashboard', clusterId: 'prod', message: 'B' })
  })

  test('clearStatus clears only when the owner matches (guard)', () => {
    const s = useConnectionStatusStore()
    s.setStatus('cluster-dashboard', 'prod', 'B')

    // A departing view (different owner) must NOT wipe the current owner's status —
    // this is the KeepAlive deactivate/activate race guard.
    s.clearStatus('resource-list')
    expect(s.current).not.toBeNull()

    s.clearStatus('cluster-dashboard')
    expect(s.current).toBeNull()
  })
})
