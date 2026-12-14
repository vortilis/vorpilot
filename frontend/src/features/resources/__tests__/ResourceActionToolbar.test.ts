/**
 * ResourceActionToolbar.test.ts — the resource toolbar the table and the
 * detail page share: a plain action is a button with its label and hotkey that
 * runs it; a view / panel pair is one split button showing the action chosen
 * for the whole app; disabled reaches every button.
 */
import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { HotkeyDefinition } from '@/composables/keyboard'
import { TOOLBAR_GROUP_KEY, reloadToolbarGroupChoice, useToolbarGroupChoice } from '../composables/useToolbarGroupChoice'
import ResourceActionToolbar from '../components/ResourceActionToolbar.vue'

const action = (id: string, label: string, group?: string): HotkeyDefinition =>
  ({ id, keys: ['KeyD'], label, context: 'resource-action', category: 'Actions', group }) as HotkeyDefinition

const actions = [action('logs', 'Logs', 'logs'), action('logsPanel', 'Logs (Panel)', 'logs'), action('delete', 'Delete')]

describe('ResourceActionToolbar', () => {
  beforeEach(() => {
    localStorage.removeItem(TOOLBAR_GROUP_KEY)
    reloadToolbarGroupChoice()
  })

  it('a plain action is a button with its label and hotkey that runs it', async () => {
    const w = mount(ResourceActionToolbar, { props: { actions, disabled: false } })
    const button = w.get('[data-testid="toolbar-action-delete"]')
    expect(button.get('.action-label').text()).toBe('Delete')
    expect(button.get('.action-hotkey').text()).toBe('D')
    expect(button.attributes('title')).toBe('Delete (D)')
    await button.trigger('click')
    expect(w.emitted('run')).toEqual([[actions[2]]])
  })

  it('a view / panel pair is one split button with the chosen action', async () => {
    useToolbarGroupChoice().choose('logs', 'logsPanel')
    const w = mount(ResourceActionToolbar, { props: { actions, disabled: false } })
    expect(w.findAll('[data-testid="action-split"]')).toHaveLength(1)
    expect(w.find('[data-testid="toolbar-action-logs"]').exists()).toBe(false)
    const run = w.get('[data-testid="action-split-run"]')
    expect(run.text()).toContain('Logs (Panel)')
    await run.trigger('click')
    expect(w.emitted('run')).toEqual([[actions[1]]])
  })

  it('disabled reaches every button', () => {
    const w = mount(ResourceActionToolbar, { props: { actions, disabled: true } })
    expect(w.get('[data-testid="toolbar-action-delete"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="action-split-run"]').attributes('disabled')).toBeDefined()
  })
})
