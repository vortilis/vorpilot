/**
 * useHpaForm.test.ts — the autoscaler page's state with the cluster's
 * schema: a metric of one container offered from 1.27 and only where the
 * schema has it; a Pods row seeded from the schema with its target type, its
 * required fields asked for through its own Other fields.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { nextTick } from 'vue'
import type { ResourceSchemaResponse } from '@/services/adapters/types'

let getResourceSchema = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    getResourceSchema: (...args: unknown[]) => getResourceSchema(...args),
    listResources: async () => ({ items: [] }),
    getResource: async () => { throw new Error('not found') },
  }),
}))
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => ({ getResource: () => ({ name: 'pods' }) }) }))

import { withSetup } from '@/test/withSetup'
import { useHpaForm } from '../useHpaForm'
import { writeValue } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'

function schema(containerResource: boolean): ResourceSchemaResponse {
  const target = { type: 'object', required: ['type'], properties: { type: { type: 'string' }, averageValue: { type: 'string' } } }
  const metric = {
    type: 'object', required: ['type'],
    properties: {
      type: { type: 'string' },
      resource: { type: 'object', properties: { name: { type: 'string' }, target } },
      ...(containerResource ? { containerResource: { type: 'object', properties: { name: { type: 'string' }, container: { type: 'string' }, target } } } : {}),
      pods: {
        type: 'object', required: ['metric', 'target'],
        properties: { metric: { type: 'object', required: ['name'], properties: { name: { type: 'string' } } }, target },
      },
    },
  }
  const spec = {
    type: 'object',
    properties: {
      scaleTargetRef: { type: 'object', properties: { kind: { type: 'string' }, name: { type: 'string' }, apiVersion: { type: 'string' } } },
      minReplicas: { type: 'integer' }, maxReplicas: { type: 'integer' },
      metrics: { type: 'array', items: metric },
      behavior: { type: 'object', properties: {} },
    },
  }
  return { schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec } }), definitionsJson: '{}' }
}

const flush = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() } }

async function setup(version: string, containerResource = true) {
  getResourceSchema.mockResolvedValue(schema(containerResource))
  const { result } = withSetup(() => useHpaForm({
    clusterId: 'prod',
    target: { group: 'autoscaling', version: 'v2', kind: 'HorizontalPodAutoscaler', namespaced: true, resource: 'horizontalpodautoscalers' },
    namespace: 'team-a',
    clusterVersion: () => version,
  }))
  await flush()
  return result
}

describe('useHpaForm', () => {
  beforeEach(() => { getResourceSchema = vi.fn() })

  it('offers a metric of one container from 1.27, and only where the schema has it', async () => {
    expect((await setup('v1.30.2')).containerOffered.value).toBe(true)
    expect((await setup('v1.26.9')).containerOffered.value).toBe(false)
    expect((await setup('v1.30.2', false)).containerOffered.value).toBe(false)
  })

  it('seeds a Pods row from the schema and asks for its required fields there', async () => {
    const form = await setup('v1.30.2')
    form.chooseMetric(0, 'Pods')
    expect(getAt(form.doc.object, ['spec', 'metrics', 0])).toEqual({ type: 'Pods', pods: { metric: {}, target: { type: 'AverageValue' } } })
    writeValue(form.doc, ['metadata', 'name'], 'web')
    writeValue(form.doc, ['spec', 'scaleTargetRef', 'name'], 'web')
    writeValue(form.doc, ['spec', 'maxReplicas'], 3)
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({ 'spec.metrics[0].pods.metric.name': 'Required' })
  })
})
