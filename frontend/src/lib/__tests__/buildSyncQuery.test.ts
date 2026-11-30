/**
 * Tests for buildSyncQuery utility
 *
 * Verifies that buildSyncQuery merges currentRoute.query with
 * filterStore.text and caller-provided overrides in correct order.
 */
import { describe, test, expect } from 'vitest'
import { buildSyncQuery } from '../buildSyncQuery'
import { useFilterStore } from '@/stores/filterStore'
import type { Router } from 'vue-router'

/** Create a minimal mock router with given query params */
function mockRouter(query: Record<string, string>): Router {
  return {
    currentRoute: {
      value: {
        query,
        path: '/c/prod/pods',
        fullPath: '/c/prod/pods',
      },
    },
  } as unknown as Router
}

describe('buildSyncQuery', () => {
  test('stamps filterStore.text as ?filter=', () => {
    const filterStore = useFilterStore()
    filterStore.setText('nginx')
    const router = mockRouter({ ns: 'default' })

    const result = buildSyncQuery(router, {})

    expect(result.filter).toBe('nginx')
    expect(result.ns).toBe('default')
  })

  test('sets filter to undefined when filterStore.text is empty', () => {
    const filterStore = useFilterStore()
    filterStore.setText('')
    const router = mockRouter({ ns: 'default', filter: 'stale' })

    const result = buildSyncQuery(router, {})

    expect(result.filter).toBeUndefined()
  })

  test('preserves existing query params (ns, drilldownFrom)', () => {
    const filterStore = useFilterStore()
    filterStore.setText('test')
    const router = mockRouter({
      ns: 'kube-system',
      drilldownFrom: 'deployments:web:default',
    })

    const result = buildSyncQuery(router, { labelSelector: 'app=nginx' })

    expect(result.ns).toBe('kube-system')
    expect(result.drilldownFrom).toBe('deployments:web:default')
    expect(result.labelSelector).toBe('app=nginx')
    expect(result.filter).toBe('test')
  })

  test('overrides take precedence over currentRoute.query', () => {
    const filterStore = useFilterStore()
    filterStore.setText('')
    const router = mockRouter({ labelSelector: 'old=value' })

    const result = buildSyncQuery(router, { labelSelector: 'new=value' })

    expect(result.labelSelector).toBe('new=value')
  })

  test('removes override param when value is undefined', () => {
    const filterStore = useFilterStore()
    filterStore.setText('')
    const router = mockRouter({ labelSelector: 'app=nginx' })

    const result = buildSyncQuery(router, { labelSelector: undefined })

    expect(result.labelSelector).toBeUndefined()
  })

  test('overwrites stale ?filter= in URL with current filterStore.text', () => {
    const filterStore = useFilterStore()
    filterStore.setText('current-value')
    const router = mockRouter({ filter: 'stale-value', ns: 'default' })

    const result = buildSyncQuery(router, {})

    expect(result.filter).toBe('current-value')
    expect(result.ns).toBe('default')
  })
})
