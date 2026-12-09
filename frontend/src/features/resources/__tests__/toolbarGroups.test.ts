/**
 * toolbarGroups.test.ts — the toolbar's split buttons: actions of one group
 * become one item where the first of them stands, showing the chosen action
 * (the first by default, a stale choice ignored); a group with one available
 * action is a plain button; the choice is kept for the whole app; the split
 * button runs the chosen action and choosing in its menu runs nothing.
 */
import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { HotkeyDefinition } from '@/composables/keyboard'
import { resourceActionHotkeys } from '@/composables/keyboard/hotkeys-actions'
import { toolbarItems } from '../lib/toolbarGroups'
import { TOOLBAR_GROUP_KEY, reloadToolbarGroupChoice, useToolbarGroupChoice } from '../composables/useToolbarGroupChoice'
import ActionSplitButton from '../components/ActionSplitButton.vue'

const action = (id: string, group?: string): HotkeyDefinition =>
  ({ id, keys: ['KeyA'], label: id, context: 'resource-action', category: 'Actions', group }) as HotkeyDefinition

describe('toolbarItems', () => {
  const actions = [action('logs', 'logs'), action('logsPanel', 'logs'), action('describe'), action('exec', 'exec')]

  it('groups where the first member stands; a lone member is a button', () => {
    const items = toolbarItems(actions, {})
    expect(items.map(i => (i.kind === 'group' ? `group:${i.group}:${i.active.id}` : i.action.id))).toEqual(['group:logs:logs', 'describe', 'exec'])
  })

  it('shows the chosen action, ignoring a choice outside the group', () => {
    expect(toolbarItems(actions, { logs: 'logsPanel' })[0]).toMatchObject({ kind: 'group', active: { id: 'logsPanel' } })
    expect(toolbarItems(actions, { logs: 'gone' })[0]).toMatchObject({ kind: 'group', active: { id: 'logs' } })
  })

  it('pairs view and panel in the registry, eight buttons on pods becoming four', () => {
    const pods = resourceActionHotkeys.filter(a => a.group && (!a.resourceTypes || a.resourceTypes.includes('pods')))
    const groups = toolbarItems(pods, {}).filter(i => i.kind === 'group')
    expect(groups.map(g => g.kind === 'group' && g.actions.map(a => a.id))).toEqual([
      ['action.logs', 'action.logsPanel'],
      ['action.exec', 'action.execPanel'],
      ['action.edit', 'action.editPanel'],
      ['action.yaml', 'action.yamlPanel'],
    ])
  })
})

describe('useToolbarGroupChoice', () => {
  beforeEach(() => {
    localStorage.removeItem(TOOLBAR_GROUP_KEY)
    reloadToolbarGroupChoice()
  })

  it('keeps the choice across reloads, one for the whole app', () => {
    useToolbarGroupChoice().choose('logs', 'action.logsPanel')
    reloadToolbarGroupChoice()
    expect(useToolbarGroupChoice().chosen.value).toEqual({ logs: 'action.logsPanel' })
  })

  it('ignores a broken stored value', () => {
    localStorage.setItem(TOOLBAR_GROUP_KEY, '{"logs": 5, "exec": "action.execPanel"')
    reloadToolbarGroupChoice()
    expect(useToolbarGroupChoice().chosen.value).toEqual({})
    localStorage.setItem(TOOLBAR_GROUP_KEY, '{"logs": 5, "exec": "action.execPanel"}')
    reloadToolbarGroupChoice()
    expect(useToolbarGroupChoice().chosen.value).toEqual({ exec: 'action.execPanel' })
  })
})

describe('ActionSplitButton', () => {
  const members = [action('logs', 'logs'), action('logsPanel', 'logs')]

  it('runs the chosen action and is disabled without a target', async () => {
    const w = mount(ActionSplitButton, { props: { actions: members, active: members[1], disabled: false } })
    expect(w.get('[data-testid="action-split-run"]').text()).toContain('logsPanel')
    await w.get('[data-testid="action-split-run"]').trigger('click')
    expect(w.emitted('run')?.[0]).toEqual([members[1]])
    const off = mount(ActionSplitButton, { props: { actions: members, active: members[0], disabled: true } })
    expect(off.get('[data-testid="action-split-run"]').attributes('disabled')).toBeDefined()
    expect(off.get('[data-testid="action-split-menu"]').attributes('disabled')).toBeDefined()
  })

  it('choosing another action only chooses it', () => {
    const w = mount(ActionSplitButton, { props: { actions: members, active: members[0], disabled: false } })
    const vm = w.vm as unknown as { onChoose: (id: unknown) => void }
    vm.onChoose('logsPanel')
    vm.onChoose('logs')
    expect(w.emitted('choose')).toEqual([['logsPanel']])
    expect(w.emitted('run')).toBeUndefined()
  })
})
