/**
 * dataViewRemount.test.ts — the routed-view key of AppLayout, rebuilt here with
 * the same router-view + KeepAlive shape. Bumping
 * dataViewEpoch remounts a data view (meta.reopenOnIdentity, a KeepAlive'd
 * ResourceView included) but never a detail view (an exec shell). A
 * detail view remounts when its target changes instead of being patched with
 * the new params.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { computed, defineComponent, h, KeepAlive, nextTick, onMounted } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import { dataViewEpoch, dataViewKey } from '../useIdentityChange'
import { routeViewKey } from '@/lib/routeViewKey'

const mounts = { ResourceView: 0, ExecView: 0, FileBrowserView: 0 }
const view = (name: keyof typeof mounts) =>
  defineComponent({ name, setup() { onMounted(() => { mounts[name]++ }); return () => h('div', name) } })

function harness() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/list', component: view('ResourceView'), meta: { reopenOnIdentity: true } },
      { path: '/exec', component: view('ExecView'), meta: { isDetail: true } },
      { path: '/c/:cluster/:resourceType/:name/files', component: view('FileBrowserView'), meta: { isDetail: true } },
    ],
  })
  const Layout = defineComponent({
    setup() {
      const route = useRoute()
      const key = computed(() => routeViewKey(route, dataViewEpoch.value))
      // Same shape as AppLayout: router-view → KeepAlive(ResourceView, max 1) → keyed component.
      return () => h(RouterView, null, {
        default: ({ Component }: { Component: unknown }) =>
          h(KeepAlive, { include: ['ResourceView'], max: 1 }, [Component ? h(Component as never, { key: key.value }) : null]),
      })
    },
  })
  return { router, wrapper: mount(Layout, { global: { plugins: [router] } }) }
}

describe('routed view remount', () => {
  beforeEach(() => {
    mounts.ResourceView = 0
    mounts.ExecView = 0
    mounts.FileBrowserView = 0
  })

  it('keys only marked routes on the epoch', () => {
    expect(dataViewKey(3)).toBe('data-3')
    expect(routeViewKey({ path: '/settings', query: {}, meta: {} }, 3)).toBeUndefined()
  })

  it('remounts the kept-alive list view, not an exec view', async () => {
    const { router } = harness()
    await router.push('/list')
    await flushPromises()
    expect(mounts.ResourceView).toBe(1)

    dataViewEpoch.value++
    await nextTick()
    expect(mounts.ResourceView).toBe(2)

    await router.push('/exec')
    await flushPromises()
    expect(mounts.ExecView).toBe(1)
    dataViewEpoch.value++
    await nextTick()
    expect(mounts.ExecView).toBe(1)
  })

  it('remounts a detail view for a new target, not for an identity change', async () => {
    const { router } = harness()
    await router.push('/c/hub-cluster/pods/upload-target/files?ns=upload-test&container=upload-target')
    await flushPromises()
    expect(mounts.FileBrowserView).toBe(1)

    // The same pod name on another cluster: a fresh instance, not a patched one.
    await router.push('/c/remote-92eebd93/pods/upload-target/files?ns=upload-test&container=upload-target')
    await flushPromises()
    expect(mounts.FileBrowserView).toBe(2)

    await router.replace('/c/remote-92eebd93/pods/upload-target/files?ns=upload-test&container=sidecar')
    await flushPromises()
    expect(mounts.FileBrowserView).toBe(3)

    dataViewEpoch.value++
    await nextTick()
    expect(mounts.FileBrowserView).toBe(3)
  })
})
