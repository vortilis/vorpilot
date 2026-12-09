/**
 * unavailableBodyPresence.test.ts — the layout's signal that the cluster
 * page's body is on screen: set while mounted, cleared when a KeepAlive
 * caches its view and set again when the view comes back, cleared on unmount.
 */
import { describe, expect, it } from 'vitest'
import { defineComponent, h, KeepAlive, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { unavailableBodyShown, useUnavailableBodyPresence } from '../unavailableBodyPresence'

const UnavailableBody = defineComponent({ name: 'UnavailableBody', setup() { useUnavailableBodyPresence(); return () => h('div', 'body') } })
const OtherView = defineComponent({ name: 'OtherView', setup: () => () => h('div', 'other') })

describe('unavailableBodyPresence', () => {
  it('follows the body through KeepAlive', async () => {
    const showBody = ref(true)
    const wrapper = mount(defineComponent({
      setup: () => () => h(KeepAlive, { include: ['UnavailableBody'] }, [showBody.value ? h(UnavailableBody) : h(OtherView)]),
    }))
    await nextTick()
    expect(unavailableBodyShown.value).toBe(true)
    showBody.value = false
    await nextTick()
    expect(unavailableBodyShown.value).toBe(false)
    showBody.value = true
    await nextTick()
    expect(unavailableBodyShown.value).toBe(true)
    wrapper.unmount()
    expect(unavailableBodyShown.value).toBe(false)
  })
})
