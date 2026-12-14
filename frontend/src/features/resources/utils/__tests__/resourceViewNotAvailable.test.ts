/**
 * resourceViewNotAvailable.test.ts — when a resource list says a cluster or a
 * type is not available instead of loading.
 */
import { describe, test, expect } from 'vitest'
import { resourceViewNotAvailable, type NotAvailableInput } from '../resourceViewNotAvailable'

const base: NotAvailableInput = {
  catalogLive: true,
  clusterInCatalog: true,
  discoveryHasTypes: true,
  typeNotServed: false,
  clusterName: 'prod-eu',
  typeName: 'example.com.widgets',
}

describe('resourceViewNotAvailable', () => {
  test('a served type of a listed cluster: nothing to say', () => {
    expect(resourceViewNotAvailable(base)).toBeNull()
  })

  test('a cluster outside the live catalog without discovery: the catalog notification words, no Retry', () => {
    expect(resourceViewNotAvailable({ ...base, clusterInCatalog: false, discoveryHasTypes: false, clusterName: 'gone' })).toEqual({
      title: 'Cluster gone is not available',
      detail: 'It does not exist or is hidden from you.',
      retry: false,
    })
  })

  test('not before the catalog is live, and not while discovery is in (a departure keeps its table)', () => {
    expect(resourceViewNotAvailable({ ...base, catalogLive: false, clusterInCatalog: false, discoveryHasTypes: false })).toBeNull()
    expect(resourceViewNotAvailable({ ...base, clusterInCatalog: false })).toBeNull()
  })

  test('a type discovery does not list: names cluster and type, offers Retry', () => {
    expect(resourceViewNotAvailable({ ...base, typeNotServed: true })).toEqual({
      title: 'Cluster prod-eu does not serve example.com.widgets',
      detail: 'It may have been removed. This page opens again when the cluster serves it.',
      retry: true,
    })
  })
})
