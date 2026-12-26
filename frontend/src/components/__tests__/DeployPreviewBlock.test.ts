// DeployPreviewBlock.test.ts — the three blocks of a deploy's preview: what is
// removed is always readable, what stays opens by a click, the text never HTML.
import { mount } from '@vue/test-utils'
import { expect, test } from 'vitest'
import DeployPreviewBlock from '../DeployPreviewBlock.vue'

const block = (preview: Record<string, unknown>) =>
  mount(DeployPreviewBlock, { props: { preview: { removed: [], kept: [], changed: [], ...preview } } })

test('what is removed: by object, in red, as text', () => {
  const wrapper = block({ removed: [{ resource: 'Deployment/web', lines: ['replicas: 3 → 1', 'data["<b>x</b>"]'] }] })
  const removed = wrapper.get('[data-testid="deploy-preview-removed"]')
  expect(removed.text()).toContain('Will be removed')
  expect(removed.text()).toContain('Deployment/web')
  expect(removed.classes()).toContain('border-destructive')
  expect(removed.findAll('li').map((li) => li.text())).toEqual(['replicas: 3 → 1', 'data["<b>x</b>"]'])
  expect(removed.find('b').exists()).toBe(false)
  expect(wrapper.find('[data-testid="deploy-preview-changed"]').exists()).toBe(false)
  expect(wrapper.find('[data-testid="deploy-preview-kept"]').exists()).toBe(false)
})

test('what stays: a line each, its fields after a click, and closed again', async () => {
  const wrapper = block({ kept: [{ summary: 'first', lines: ['a'] }, { summary: 'second', lines: ['b', 'c'] }] })
  const buttons = wrapper.findAll('button')
  expect(buttons.map((b) => b.text())).toEqual(['first', 'second'])
  // Enter opens the line, it does not run the deploy (useDialogKeyboard)
  expect(buttons.every((b) => b.attributes('data-own-enter') !== undefined)).toBe(true)
  expect(wrapper.text()).not.toContain('b')
  await buttons[1].trigger('click')
  expect(buttons[1].attributes('aria-expanded')).toBe('true')
  expect(wrapper.findAll('ul ul li').map((li) => li.text())).toEqual(['b', 'c'])
  await buttons[1].trigger('click')
  expect(wrapper.find('ul ul').exists()).toBe(false)
})

test('what the cluster changes is told apart from what is removed', () => {
  const wrapper = block({ changed: [{ resource: 'Pod/p', lines: ['spec.x'] }] })
  expect(wrapper.get('[data-testid="deploy-preview-changed"]').text()).toContain('The cluster changes these values')
  expect(wrapper.find('[data-testid="deploy-preview-removed"]').exists()).toBe(false)
})
