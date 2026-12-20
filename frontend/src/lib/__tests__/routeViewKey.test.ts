/**
 * routeViewKey.test.ts — the routed-view key of AppLayout:
 * data views keep the identity epoch key, other detail views are keyed on
 * their target (path + ns + container), every other route has no key.
 */
import { describe, it, expect } from 'vitest'
import type { LocationQuery, RouteMeta } from 'vue-router'
import { routeViewKey } from '../routeViewKey'

function route(path: string, query: LocationQuery = {}, meta: RouteMeta = { isDetail: true }) {
  return { path, query, meta }
}

const files = '/c/hub-cluster/pods/upload-target/files'
const target = { ns: 'upload-test', container: 'upload-target' }

describe('routeViewKey', () => {
  it('keys a data view on the identity epoch only', () => {
    const detail = route('/c/a/pods/web-0', { ns: 'default' }, { isDetail: true, reopenOnIdentity: true })
    expect(routeViewKey(detail, 3)).toBe('data-3')
    expect(routeViewKey({ ...detail, path: '/c/b/pods/web-0' }, 3)).toBe('data-3')
    expect(routeViewKey(route('/c/a/pods', {}, { reopenOnIdentity: true }), 4)).toBe('data-4')
  })

  it('gives no key to a route that is neither a data view nor a detail view', () => {
    expect(routeViewKey(route('/settings', {}, {}), 3)).toBeUndefined()
  })

  it('changes the key of a detail view with any part of its target', () => {
    const key = routeViewKey(route(files, target), 0)
    expect(key).toBeDefined()
    // The same pod name on another cluster.
    expect(routeViewKey(route('/c/remote-92eebd93/pods/upload-target/files', target), 0)).not.toBe(key)
    expect(routeViewKey(route('/c/hub-cluster/pods/other/files', target), 0)).not.toBe(key)
    expect(routeViewKey(route(files, { ...target, ns: 'default' }), 0)).not.toBe(key)
    expect(routeViewKey(route(files, { ...target, container: 'sidecar' }), 0)).not.toBe(key)
    expect(routeViewKey(route('/c/hub-cluster/pods/upload-target/exec', target), 0)).not.toBe(key)
  })

  it('keys a view whose query is not its target on the path alone', () => {
    const meta: RouteMeta = { isDetail: true, queryNotTarget: true }
    const key = routeViewKey(route('/c/a/create/deployments', { ns: 'team-a' }, meta), 0)
    expect(routeViewKey(route('/c/a/create/deployments', { ns: 'team-b' }, meta), 5)).toBe(key)
    expect(routeViewKey(route('/c/a/create/jobs', { ns: 'team-a' }, meta), 0)).not.toBe(key)
    expect(routeViewKey(route('/c/b/create/deployments', { ns: 'team-a' }, meta), 0)).not.toBe(key)
  })

  it('keeps the key of a detail view across identity changes and unrelated query', () => {
    const key = routeViewKey(route(files, target), 0)
    expect(routeViewKey(route(files, target), 7)).toBe(key)
    expect(routeViewKey(route(files, { ...target, mode: 'edit' }), 0)).toBe(key)
  })

  it('reads the first value of a repeated query key and treats a missing one as empty', () => {
    expect(routeViewKey(route(files, { ns: ['upload-test', 'x'], container: 'upload-target' }), 0))
      .toBe(routeViewKey(route(files, target), 0))
    expect(routeViewKey(route(files, { ns: null }), 0)).toBe(routeViewKey(route(files), 0))
  })

  it('cannot be forged by a value that spells out another target', () => {
    const a = routeViewKey(route(files, { ns: 'a","b', container: '' }), 0)
    const b = routeViewKey(route(files, { ns: 'a', container: 'b' }), 0)
    expect(a).not.toBe(b)
  })
})
