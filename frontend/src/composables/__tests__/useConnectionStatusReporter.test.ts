/**
 * useConnectionStatusReporter.test.ts — reactive publish + lifecycle cleanup + owner guard.
 */
import { describe, test, expect, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { ref, defineComponent, nextTick, h, KeepAlive, type Ref } from 'vue'
import { mount } from '@vue/test-utils'
import { useConnectionStatusReporter } from '../useConnectionStatusReporter'
import { useConnectionStatusStore } from '@/stores/connectionStatusStore'

function mountReporter(owner: string, clusterId: string, message: Ref<string | null>) {
  return mount(defineComponent({
    setup() {
      useConnectionStatusReporter(owner, () => clusterId, message)
      return {}
    },
    template: '<div />',
  }))
}

describe('useConnectionStatusReporter', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('publishes the message on mount and clears when it goes null', async () => {
    const msg = ref<string | null>('Connection lost — reconnecting…')
    mountReporter('resource-list', 'prod', msg)
    const store = useConnectionStatusStore()
    expect(store.current).toEqual({ owner: 'resource-list', clusterId: 'prod', message: 'Connection lost — reconnecting…' })

    msg.value = null                       // stream recovered
    await nextTick()
    expect(store.current).toBeNull()
  })

  test('clears its entry on unmount', () => {
    const wrapper = mountReporter('resource-list', 'prod', ref('boom'))
    const store = useConnectionStatusStore()
    expect(store.current).not.toBeNull()
    wrapper.unmount()
    expect(store.current).toBeNull()
  })

  test('unmount only clears its OWN entry (owner guard vs a view that already took over)', () => {
    const wrapper = mountReporter('resource-list', 'prod', ref('A'))
    const store = useConnectionStatusStore()
    store.setStatus('cluster-dashboard', 'prod', 'B')   // another view takes the bar
    wrapper.unmount()                                 // stale view unmounts afterwards
    expect(store.current?.owner).toBe('cluster-dashboard')
  })

  test('a DEACTIVATED KeepAlive view does not publish background stream changes', async () => {
    const msg = ref<string | null>(null)
    const Child = defineComponent({
      name: 'Child',
      setup() {
        useConnectionStatusReporter('resource-list', () => 'prod', msg)
        return () => h('div')
      },
    })
    const show = ref(true)
    mount(defineComponent({
      setup: () => () => h(KeepAlive, null, [show.value ? h(Child) : null]),
    }))
    const store = useConnectionStatusStore()

    show.value = false          // cache the view (deactivate)
    await nextTick()

    msg.value = 'Connection lost — reconnecting…'   // background flip while cached
    await nextTick()
    expect(store.current).toBeNull()                 // must NOT paint the bar

    show.value = true           // reactivate → re-assert current status
    await nextTick()
    expect(store.current?.message).toBe('Connection lost — reconnecting…')
  })
})
