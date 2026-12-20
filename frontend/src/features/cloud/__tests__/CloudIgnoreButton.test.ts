/**
 * CloudIgnoreButton.test.ts - the Ignore / Stop ignoring button of a cloud
 * cluster: its label by state, its attributes on the button itself, a click
 * passed on and none while disabled, and what ignoring does said in its
 * tooltip (offered no more, written entries untouched, where it is undone).
 */
import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import CloudIgnoreButton from '../CloudIgnoreButton.vue'

const mounted: VueWrapper[] = []
function mountButton(props: { ignored: boolean; disabled?: boolean }): VueWrapper {
  const wrapper = mount(CloudIgnoreButton, { props, attrs: { 'data-testid': 'ignore' }, attachTo: document.body })
  mounted.push(wrapper)
  return wrapper
}

async function hintOf(wrapper: VueWrapper): Promise<string> {
  await wrapper.find('[data-testid="ignore"]').trigger('focus')
  await flushPromises()
  return document.body.querySelector('[data-testid="cloud-ignore-hint"]')?.textContent ?? ''
}

describe('CloudIgnoreButton', () => {
  afterEach(() => {
    for (const wrapper of mounted.splice(0)) wrapper.unmount()
    document.body.innerHTML = ''
  })

  it('says Ignore or Stop ignoring on the button that carries its attributes, and passes a click on', async () => {
    const wrapper = mountButton({ ignored: false })
    const button = wrapper.find('[data-testid="ignore"]')
    expect(button.element.tagName).toBe('BUTTON')
    expect(button.text()).toBe('Ignore')
    await button.trigger('click')
    expect(wrapper.emitted('click')).toHaveLength(1)
    await wrapper.setProps({ ignored: true })
    expect(wrapper.find('[data-testid="ignore"]').text()).toBe('Stop ignoring')
  })

  it('passes no click on while disabled', async () => {
    const wrapper = mountButton({ ignored: false, disabled: true })
    await wrapper.find('[data-testid="ignore"]').trigger('click')
    expect(wrapper.emitted('click')).toBeUndefined()
  })

  it('says what ignoring does, what it leaves alone and where it is undone', async () => {
    const hint = await hintOf(mountButton({ ignored: false }))
    expect(hint).toContain('Sync cloud clusters stops offering this cluster as new')
    expect(hint).toContain('Entries already in a kubeconfig file stay and are still synced')
    expect(hint).toContain('first step of Add from cloud')
  })

  it('says what stopping to ignore does', async () => {
    expect(await hintOf(mountButton({ ignored: true }))).toContain('offers this cluster as new again')
  })
})
