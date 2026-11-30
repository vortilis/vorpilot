/**
 * pinnedViewsStore.userScope.test.ts — pinned views and
 * the notification history are stored per user where the deployment tells
 * people apart, nothing is read or written before that and the user are
 * known, the shared key is deleted there and never read; pins of clusters the
 * catalog lacks are hidden (not deleted) and do not count against the cap;
 * hidden pins are bounded.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { installExtension, resetExtension } from '@/extensions/registry'
import { fakeIdentity } from '@/test/extension'

const vue = await vi.hoisted(async () => await import('vue'))
const platform = vi.hoisted(() => ({ desktop: false }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))

import { usePinnedViewsStore, type PinnedView } from '../pinnedViewsStore'
import { useNotificationStore } from '../notificationStore'

// Fresh facts per test (beforeEach): a store of an earlier test must not see
// this test's changes. perUser null = the deployment is not known yet.
let identity = fakeIdentity({ perUser: null })

const KEY = 'vorp:pinned-views'
const pinData = (cluster: string, path = `/c/${cluster}/pods`) => ({
  type: 'list' as const, path, cluster, namespace: 'All', label: 'Pods', icon: 'Box',
})
const stored = (key: string): PinnedView[] => JSON.parse(localStorage.getItem(key) ?? '[]')

async function signIn(user: string) {
  identity.facts.user = user
  identity.facts.known = true
  await nextTick()
}

/** The deployment is known: it tells people apart, or not (Server CE). */
async function server(perUser: boolean) {
  identity.facts.perUser = perUser
  await nextTick()
}

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  platform.desktop = false
  identity = fakeIdentity({ perUser: null })
  installExtension({ identity: identity.source })
})
afterEach(() => {
  localStorage.clear()
  resetExtension()
})

describe('pinned views storage key', () => {
  it('reads and writes nothing until the deployment is known', async () => {
    localStorage.setItem(KEY, JSON.stringify([{ ...pinData('prev'), id: 'x', pinnedAt: 1 }]))
    const store = usePinnedViewsStore()
    expect(store.pinnedViews).toEqual([])
    store.pin(pinData('mine'))
    expect(stored(KEY).map(p => p.cluster)).toEqual(['prev']) // untouched
  })

  it('uses the shared key on Desktop and Server CE', async () => {
    platform.desktop = true
    localStorage.setItem(KEY, JSON.stringify([{ ...pinData('prod'), id: 'x', pinnedAt: 1 }]))
    expect(usePinnedViewsStore().pinnedViews.map(p => p.cluster)).toEqual(['prod'])

    platform.desktop = false
    setActivePinia(createPinia())
    identity = fakeIdentity({ perUser: null })
    installExtension({ identity: identity.source })
    const store = usePinnedViewsStore()
    await server(false)
    expect(store.pinnedViews.map(p => p.cluster)).toEqual(['prod'])
  })

  it('where people are told apart deletes the shared key, never reads it and keys by user', async () => {
    localStorage.setItem(KEY, JSON.stringify([{ ...pinData('prev-user'), id: 'x', pinnedAt: 1 }]))
    const store = usePinnedViewsStore()
    await server(true)
    expect(localStorage.getItem(KEY)).toBeNull()
    expect(store.pinnedViews).toEqual([])

    await signIn('qa@example.com')
    store.pin(pinData('qa-cluster'))
    expect(stored(`${KEY}:qa@example.com`).map(p => p.cluster)).toEqual(['qa-cluster'])
  })

  it('keeps pins made before the user was known, under that user', async () => {
    localStorage.setItem(`${KEY}:dev@example.com`, JSON.stringify([{ ...pinData('old'), id: 'o', pinnedAt: 1 }]))
    const store = usePinnedViewsStore()
    await server(true)
    store.pin(pinData('early'))
    await signIn('dev@example.com')
    expect(store.pinnedViews.map(p => p.cluster)).toEqual(['old', 'early'])
    expect(stored(`${KEY}:dev@example.com`).map(p => p.cluster)).toEqual(['old', 'early'])
  })

  it('does not show one user the pins of another in the same browser', async () => {
    localStorage.setItem(`${KEY}:qa@example.com`, JSON.stringify([{ ...pinData('qa-only'), id: 'q', pinnedAt: 1 }]))
    const store = usePinnedViewsStore()
    await server(true)
    await signIn('dev@example.com')
    expect(store.pinnedViews).toEqual([])
  })
})

describe('pins of clusters outside the catalog', () => {
  it('are hidden, do not count against the cap, and come back with the cluster', async () => {
    platform.desktop = true
    const store = usePinnedViewsStore()
    const catalog = new Set(['a'])
    store.setCatalogHolds((cluster) => catalog.has(cluster))
    store.pin(pinData('a'))
    store.pin(pinData('gone'))
    expect(store.effectivePins.map(p => p.cluster)).toEqual(['a'])
    expect(store.pinnedViews).toHaveLength(2)

    catalog.delete('a')
    store.setCatalogHolds((cluster) => catalog.has(cluster)) // re-evaluate
    expect(store.isEmpty).toBe(true)
    expect(store.canPin()).toBe(true)

    catalog.add('gone')
    store.setCatalogHolds((cluster) => catalog.has(cluster))
    expect(store.effectivePins.map(p => p.cluster)).toEqual(['gone'])
  })

  it('keep at most MAX_PINS hidden pins, dropping the oldest', async () => {
    platform.desktop = true
    const store = usePinnedViewsStore()
    store.setCatalogHolds(() => false)
    vi.useFakeTimers()
    for (let i = 0; i < 21; i++) {
      vi.setSystemTime(1_000 + i)
      store.pin(pinData(`c${i}`))
    }
    vi.useRealTimers()
    expect(store.pinnedViews).toHaveLength(20)
    expect(store.pinnedViews.some(p => p.cluster === 'c0')).toBe(false)
  })

  it('before the first catalog list counts every stored pin and prunes none', () => {
    platform.desktop = true
    const store = usePinnedViewsStore()
    const known = vue.ref(false)
    store.setCatalogHolds(() => false, () => known.value)
    for (let i = 0; i < 21; i++) store.pin(pinData(`c${i}`))
    expect(store.pinnedViews).toHaveLength(20) // the cap held, nothing evicted
    expect(store.isFull).toBe(true)
    expect(store.effectivePins).toEqual([]) // nothing shown yet
    known.value = true
    expect(store.isFull).toBe(false) // all hidden now: they do not count
  })

  it('a key that comes back after a session reset merges what was pinned meanwhile', async () => {
    const store = usePinnedViewsStore()
    await server(true)
    await signIn('qa@example.com')
    store.pin(pinData('before'))
    identity.facts.known = false // the extension's session reset, e.g. on a lost sign-in
    await nextTick()
    store.pin(pinData('during'))
    identity.facts.known = true
    await nextTick()
    expect(store.pinnedViews.map(p => p.cluster)).toEqual(['before', 'during'])
    expect(stored(`${KEY}:qa@example.com`).map(p => p.cluster)).toEqual(['before', 'during'])
  })

  it('reordering visible pins keeps the hidden ones', async () => {
    platform.desktop = true
    const store = usePinnedViewsStore()
    store.setCatalogHolds((cluster) => cluster !== 'hidden')
    store.pin(pinData('a'))
    store.pin(pinData('hidden'))
    store.pin(pinData('b'))
    store.reorderPins([...store.effectivePins].reverse())
    expect(store.pinnedViews.map(p => p.cluster)).toEqual(['b', 'a', 'hidden'])
  })
})

describe('notification history', () => {
  const note = (id: string) => ({ id, type: 'info' as const, title: id, createdAt: Date.now(), dismissed: false })

  it('stays in memory until the user is known, then joins that user’s history', async () => {
    localStorage.setItem('vorp-notifications', JSON.stringify([note('shared-old')]))
    localStorage.setItem('vorp-notifications:qa@example.com', JSON.stringify([note('qa-old')]))
    const store = useNotificationStore()
    store.addNotification(note('page'))
    await server(true)
    expect(localStorage.getItem('vorp-notifications')).toBeNull()
    await signIn('qa@example.com')
    expect(store.notifications.map(n => n.id)).toEqual(['qa-old', 'page'])
    expect(JSON.parse(localStorage.getItem('vorp-notifications:qa@example.com')!).map((n: { id: string }) => n.id))
      .toEqual(['qa-old', 'page'])
  })

  it('keeps the shared history on Desktop', () => {
    // isDesktopMode is constant for the app's life: start a fresh pinia after
    // switching it (beforeEach already created stores as a server).
    platform.desktop = true
    setActivePinia(createPinia())
    localStorage.setItem('vorp-notifications', JSON.stringify([note('old')]))
    const store = useNotificationStore()
    expect(store.notifications.map(n => n.id)).toEqual(['old'])
    store.addNotification(note('new'))
    expect(JSON.parse(localStorage.getItem('vorp-notifications')!)).toHaveLength(2)
  })
})
