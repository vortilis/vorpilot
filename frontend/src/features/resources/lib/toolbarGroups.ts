/**
 * toolbarGroups.ts — the resource action toolbar (ResourceActionToolbar, on the
 * table and the detail page): actions sharing a `group`
 * (Logs and Logs (Panel), …) become one split button showing the chosen
 * action; the others stay buttons of their own. A group stands where its first
 * action stands in the registry; a group with one available action (the other
 * not offered for this kind) is a plain button.
 */
import type { HotkeyDefinition } from '@/composables/keyboard'

export type ToolbarItem =
  | { kind: 'action'; action: HotkeyDefinition }
  | { kind: 'group'; group: string; actions: HotkeyDefinition[]; active: HotkeyDefinition }

/**
 * Toolbar items of the available actions, in registry order. `chosen` names
 * the chosen action of each group; one not in the group falls back to its
 * first action.
 */
export function toolbarItems(actions: readonly HotkeyDefinition[], chosen: Readonly<Record<string, string>>): ToolbarItem[] {
  const members = new Map<string, HotkeyDefinition[]>()
  for (const action of actions) {
    if (!action.group) continue
    const list = members.get(action.group) ?? []
    list.push(action)
    members.set(action.group, list)
  }
  const items: ToolbarItem[] = []
  const placed = new Set<string>()
  for (const action of actions) {
    const group = action.group
    const list = group ? members.get(group) : undefined
    if (!group || !list || list.length < 2) {
      items.push({ kind: 'action', action })
      continue
    }
    if (placed.has(group)) continue
    placed.add(group)
    items.push({ kind: 'group', group, actions: list, active: list.find(a => a.id === chosen[group]) ?? list[0] })
  }
  return items
}
