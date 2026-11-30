/**
 * labelColumns.test.ts - Tests for label column injection in getMiddleware
 *
 * Verifies that getMiddleware() reads label mappings from labelMappingsStore
 * and generates correct computedColumns with proper keys, headers,
 * compute functions, and insertAfter placement.
 */

import { describe, test, expect, beforeEach } from 'vitest'
import { getMiddleware } from '../index'
import { useLabelMappingsStore } from '@/stores/labelMappingsStore'

describe('getMiddleware: label column injection', () => {
  let labelStore: ReturnType<typeof useLabelMappingsStore>

  beforeEach(() => {
    localStorage.clear()
    labelStore = useLabelMappingsStore()
  })

  test('no label mappings — no extra computedColumns from labels', () => {
    const config = getMiddleware('pods')
    // computedColumns may exist from global/specific middleware, but no label_ prefixed ones
    const labelCols = (config.computedColumns ?? []).filter(c => c.key.startsWith('label_'))
    expect(labelCols).toHaveLength(0)
  })

  test('single label mapping generates computedColumn', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const labelCols = (config.computedColumns ?? []).filter(c => c.key.startsWith('label_'))

    expect(labelCols).toHaveLength(1)
    expect(labelCols[0].key).toBe('label_app')
    expect(labelCols[0].header).toBe('App')
    expect(labelCols[0].insertAfter).toBe('name')
    expect(labelCols[0].priority).toBe(0)
  })

  test('multiple label mappings generate multiple computedColumns in reversed order', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })
    labelStore.addMapping('pods', { labelKey: 'env', header: 'Environment' })

    const config = getMiddleware('pods')
    const labelCols = (config.computedColumns ?? []).filter(c => c.key.startsWith('label_'))

    expect(labelCols).toHaveLength(2)
    // Reversed for correct insertAfter ordering:
    // env is inserted first (at name+1), then app is inserted (at name+1),
    // so final order is: name, app, env
    expect(labelCols[0].key).toBe('label_env')
    expect(labelCols[1].key).toBe('label_app')
  })

  test('label key with dots/slashes is sanitized in column key', () => {
    labelStore.addMapping('pods', {
      labelKey: 'app.kubernetes.io/version',
      header: 'Version',
    })

    const config = getMiddleware('pods')
    const labelCols = (config.computedColumns ?? []).filter(c => c.key.startsWith('label_'))

    expect(labelCols[0].key).toBe('label_app_kubernetes_io_version')
  })

  test('compute function extracts label from structuredData', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const labelCol = (config.computedColumns ?? []).find(c => c.key === 'label_app')!

    // Row with label present
    const rowWithLabel = {
      structuredData: { labels: { app: 'nginx' } },
    }
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    expect(labelCol.compute(rowWithLabel as any)).toBe('nginx')

    // Row with label missing — returns dash
    const rowNoLabel = {
      structuredData: { labels: {} },
    }
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    expect(labelCol.compute(rowNoLabel as any)).toBe('-')
  })

  test('compute function handles missing structuredData', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const labelCol = (config.computedColumns ?? []).find(c => c.key === 'label_app')!

    // Row without structuredData
    const emptyRow = {}
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    expect(labelCol.compute(emptyRow as any)).toBe('-')
  })

  test('compute function handles missing labels object', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const labelCol = (config.computedColumns ?? []).find(c => c.key === 'label_app')!

    const rowNoLabels = { structuredData: {} }
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    expect(labelCol.compute(rowNoLabels as any)).toBe('-')
  })

  test('uses normalized resource type (apps.deployments -> deployments)', () => {
    labelStore.addMapping('deployments', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('apps.deployments')
    const labelCols = (config.computedColumns ?? []).filter(c => c.key.startsWith('label_'))

    expect(labelCols).toHaveLength(1)
  })

  test('label columns are appended after existing computedColumns', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const allComputed = config.computedColumns ?? []

    // Label columns should be at the end
    const lastCol = allComputed[allComputed.length - 1]
    expect(lastCol.key).toBe('label_app')
  })

  test('type is set to text', () => {
    labelStore.addMapping('pods', { labelKey: 'app', header: 'App' })

    const config = getMiddleware('pods')
    const labelCol = (config.computedColumns ?? []).find(c => c.key === 'label_app')!

    expect(labelCol.type).toBe('text')
  })
})
