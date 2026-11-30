/**
 * ContainerCard.image.test.ts — the card shows the image as named,
 * cut to one line until a click shows it whole; a drag selecting the name to
 * copy it leaves the card as it is.
 */
import { afterEach, describe, expect, test, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ContainerCard from '../ContainerCard.vue'
import type { ContainerStatusEntry } from '@/utils/parseContainerStatus'

vi.mock('@/services/resourceActions', () => ({ useResourceActions: () => ({ execute: vi.fn() }) }))
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateTo: vi.fn() }) }))
vi.mock('@/composables/useEnvFromFetch', () => ({
  useEnvFromFetch: () => ({ envFromCache: {}, cacheKey: () => '', handleEnvFromOpen: vi.fn() }),
}))

const IMAGE = 'registry.example.com/a-very-long-team-name/a-very-long-application-name:1.2.3-build.456'

function mountCard() {
  const container: ContainerStatusEntry = {
    name: 'app', image: IMAGE, kind: 'regular', state: 'running', ready: true, restartCount: 0,
  }
  return mount(ContainerCard, { props: { container, clusterId: 'c1', namespace: 'default', podName: 'p1' } })
}

const expanded = (wrapper: ReturnType<typeof mountCard>) =>
  wrapper.find('.container-image-row').classes().includes('container-image-row--expanded')

describe('ContainerCard image', () => {
  afterEach(() => vi.restoreAllMocks())

  test('shows the image as named', () => {
    const image = mountCard().find('.container-image')
    expect(image.text()).toBe(IMAGE)
    expect(image.attributes('title')).toBe(IMAGE)
  })

  test('a click expands the name, a second one collapses it', async () => {
    const wrapper = mountCard()
    const image = wrapper.find('.container-image')
    expect(expanded(wrapper)).toBe(false)
    await image.trigger('click')
    expect(expanded(wrapper)).toBe(true)
    expect(image.attributes('aria-expanded')).toBe('true')
    await image.trigger('click')
    expect(expanded(wrapper)).toBe(false)
  })

  test('the keyboard does the same', async () => {
    const wrapper = mountCard()
    await wrapper.find('.container-image').trigger('keydown', { key: 'Enter' })
    expect(expanded(wrapper)).toBe(true)
  })

  test('a selection is not a click', async () => {
    vi.spyOn(window, 'getSelection').mockReturnValue({ toString: () => 'registry' } as Selection)
    const wrapper = mountCard()
    await wrapper.find('.container-image').trigger('click')
    expect(expanded(wrapper)).toBe(false)
  })
})
