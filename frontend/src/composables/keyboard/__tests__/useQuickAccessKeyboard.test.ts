/**
 * useQuickAccessKeyboard.test.ts — the 0 key: a list, an object's page and
 * its tabs open the kind's list without ?ns=; any other page — the create
 * page (/c/x/create/…, never a list named "create"), a report — does what
 * "All namespaces" in the sidebar does: the same address without ?ns=, its
 * other query kept.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'

let handlers: Record<string, () => boolean> = {}
vi.mock('../useKeyboardLayer', () => ({
  useKeyboardLayer: (options: { handlers: Record<string, () => boolean> }) => { handlers = options.handlers },
}))
const context = { cluster: 'prod' as string | null, namespace: 'team-a' as string | null, setNamespace: vi.fn() }
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
vi.mock('@/stores/quickAccessStore', () => ({ useQuickAccessStore: () => ({ getBySlot: () => null }) }))
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => ({ isReady: true }) }))

let router: Router
vi.mock('vue-router', async importOriginal => ({
  ...(await importOriginal<typeof import('vue-router')>()),
  useRouter: () => router,
}))

import { useQuickAccessKeyboard } from '../useQuickAccessKeyboard'

const blank = { render: () => null }

beforeEach(() => {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/c/:cluster/reports/helm-releases', name: 'helm-releases', component: blank },
      { path: '/c/:cluster/create/:resourceType', name: 'cluster-create', component: blank },
      { path: '/c/:cluster/:resourceType/:name/yaml', name: 'resource-yaml', component: blank },
      { path: '/c/:cluster/:resourceType/:name', name: 'resource-detail', component: blank },
      { path: '/c/:cluster/:resourceType', name: 'resource-list', component: blank },
    ],
  })
  context.setNamespace.mockClear()
  useQuickAccessKeyboard()
})

async function press0(at: string): Promise<string> {
  await router.push(at)
  handlers['quickAccess.resetNamespace']()
  await new Promise(resolve => setTimeout(resolve))
  return router.currentRoute.value.fullPath
}

describe('the 0 key', () => {
  it('opens the kind’s list without its namespace from a list, an object’s page or its tab', async () => {
    expect(await press0('/c/prod/apps.deployments?ns=team-a')).toBe('/c/prod/apps.deployments')
    expect(await press0('/c/prod/pods/web?ns=team-a')).toBe('/c/prod/pods')
    expect(await press0('/c/prod/pods/web/yaml?ns=team-a')).toBe('/c/prod/pods')
    expect(context.setNamespace).not.toHaveBeenCalled()
  })

  it('elsewhere does what "All namespaces" in the sidebar does', async () => {
    expect(await press0('/c/prod/create/widgets?ns=team-a')).toBe('/c/prod/create/widgets')
    expect(await press0('/c/prod/reports/helm-releases?ns=team-a&sort=name')).toBe('/c/prod/reports/helm-releases?sort=name')
    expect(context.setNamespace).toHaveBeenCalledTimes(2)
    expect(context.setNamespace).toHaveBeenCalledWith(null)
  })
})
