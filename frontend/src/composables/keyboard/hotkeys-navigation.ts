/**
 * hotkeys-navigation.ts — Navigation & UI context hotkey definitions.
 * Global, Quick Access, Table, Panel, Command, and Dialog hotkeys.
 * Pure data — no logic, no side effects.
 */

import type { HotkeyDefinition } from './types'

// ─────────────────────────────────────────────────────────────────────────
// GLOBAL (Priority 0)
// ─────────────────────────────────────────────────────────────────────────

export const globalHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'global.commandMode',
    keys: ['Semicolon'],
    modifiers: { shift: true }, // : requires Shift
    label: 'Command mode',
    description: 'Open command input for navigation',
    context: 'global',
    category: 'Commands',
  },
  {
    id: 'global.filterMode',
    keys: ['Slash'],
    label: 'Filter mode',
    description: 'Open filter input',
    context: 'global',
    category: 'Commands',
  },
  {
    id: 'global.clearDrilldown',
    keys: ['Backspace'],
    modifiers: { shift: true },
    label: 'Clear drilldown',
    description: 'Return to parent resource (clear drilldown filter)',
    context: 'global',
    category: 'Common',
  },
  {
    id: 'global.escape',
    keys: ['Escape'],
    label: 'Close / Cancel',
    description: 'Close modal, clear input, go back',
    context: 'global',
    category: 'Common',
    allowInInput: true,
  },
  {
    id: 'global.back',
    keys: ['Backspace'],
    label: 'Go back',
    description: 'Navigate to previous page',
    context: 'global',
    category: 'Common',
  },
  {
    id: 'global.help',
    keys: ['F1'],
    label: 'Help',
    description: 'Show keyboard shortcuts',
    context: 'global',
    category: 'Global',
  },
  {
    id: 'global.toggleSidebar',
    keys: ['KeyB'],
    modifiers: { ctrl: true },
    label: 'Toggle sidebar',
    description: 'Show/hide sidebar',
    context: 'global',
    category: 'Global',
  },
  {
    id: 'global.togglePanel',
    keys: ['KeyJ'],
    modifiers: { ctrl: true },
    label: 'Toggle panel',
    description: 'Show/hide bottom panel',
    context: 'global',
    category: 'Panel',
  },
  {
    id: 'global.clusterShell',
    keys: ['KeyS'],
    // Cmd on Mac / Ctrl on Win/Linux — cross-platform via single `ctrl` modifier
    // (see types.ts and buildKeyIdFromEvent). Rebound from Shift+S because
    // Shift+S collided with resource-action exec/suspend/scale
    // (priority 20 > global priority 0), making the global binding unreliable.
    modifiers: { ctrl: true },
    label: 'Cluster Shell',
    description: 'Open local shell for selected cluster',
    context: 'global',
    category: 'Panel',
    wailsOnly: true,
  },
  {
    id: 'global.deployManifest',
    keys: ['KeyN'],
    modifiers: { ctrl: true, shift: true },
    label: 'Deploy Manifest',
    description: 'Deploy manifests to cluster',
    context: 'global',
    category: 'Global',
  },
  {
    id: 'global.quickAction',
    keys: ['Backquote', 'IntlBackslash'], // ANSI + ISO keyboards
    label: 'Toggle Info Bar',
    keyDisplay: 'double tap `',
    description: 'Double-tap to toggle QuickInfoBar',
    context: 'global',
    category: 'Global',
  },
  {
    id: 'global.preventSelectAll',
    keys: ['KeyA'],
    modifiers: { ctrl: true },
    label: 'Prevent Select All',
    description: 'Block accidental select-all of entire page content',
    context: 'global',
    category: 'Global',
  },
] as const

// ─────────────────────────────────────────────────────────────────────────
// QUICK ACCESS (Priority 5)
// ─────────────────────────────────────────────────────────────────────────

export const quickAccessHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'quickAccess.resetNamespace',
    keys: ['Digit0'],
    label: 'All namespaces',
    description: 'Reset namespace filter to All',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot1',
    keys: ['Digit1'],
    label: 'Quick access 1',
    description: 'Navigate to favorite resource in slot 1',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot2',
    keys: ['Digit2'],
    label: 'Quick access 2',
    description: 'Navigate to favorite resource in slot 2',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot3',
    keys: ['Digit3'],
    label: 'Quick access 3',
    description: 'Navigate to favorite resource in slot 3',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot4',
    keys: ['Digit4'],
    label: 'Quick access 4',
    description: 'Navigate to favorite resource in slot 4',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot5',
    keys: ['Digit5'],
    label: 'Quick access 5',
    description: 'Navigate to favorite resource in slot 5',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot6',
    keys: ['Digit6'],
    label: 'Quick access 6',
    description: 'Navigate to favorite resource in slot 6',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot7',
    keys: ['Digit7'],
    label: 'Quick access 7',
    description: 'Navigate to favorite resource in slot 7',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot8',
    keys: ['Digit8'],
    label: 'Quick access 8',
    description: 'Navigate to favorite resource in slot 8',
    context: 'quickAccess',
    category: 'Quick Access',
  },
  {
    id: 'quickAccess.slot9',
    keys: ['Digit9'],
    label: 'Quick access 9',
    description: 'Navigate to favorite resource in slot 9',
    context: 'quickAccess',
    category: 'Quick Access',
  },
] as const

// ─────────────────────────────────────────────────────────────────────────
// TABLE NAVIGATION (Priority 10)
// ─────────────────────────────────────────────────────────────────────────

export const tableHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'table.drilldown',
    keys: ['Enter'],
    modifiers: { shift: true },
    label: 'Drilldown',
    description: 'Navigate to related child resources',
    context: 'table',
    category: 'Common',
  },
  {
    id: 'table.moveDown',
    keys: ['ArrowDown'],
    label: 'Move down',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.moveUp',
    keys: ['ArrowUp'],
    label: 'Move up',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.pageDown',
    keys: ['PageDown'],
    label: 'Page down',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.pageUp',
    keys: ['PageUp'],
    label: 'Page up',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.first',
    keys: ['Home'],
    label: 'First row',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.last',
    keys: ['End'],
    label: 'Last row',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.scrollLeft',
    keys: ['ArrowLeft'],
    label: 'Scroll left',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.scrollRight',
    keys: ['ArrowRight'],
    label: 'Scroll right',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.nextPage',
    keys: ['ArrowRight'],
    modifiers: { alt: true },
    label: 'Next page',
    description: 'Navigate to next table page',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.prevPage',
    keys: ['ArrowLeft'],
    modifiers: { alt: true },
    label: 'Previous page',
    description: 'Navigate to previous table page',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.open',
    keys: ['Enter'],
    label: 'Open detail',
    description: 'Open resource detail page',
    context: 'table',
    category: 'Navigation',
  },
  {
    id: 'table.toggleSelect',
    keys: ['Space'],
    label: 'Toggle select',
    description: 'Toggle selection and move down',
    context: 'table',
    category: 'Selection',
  },
  {
    id: 'table.selectAll',
    keys: ['KeyA'],
    modifiers: { ctrl: true },
    label: 'Select all',
    context: 'table',
    category: 'Selection',
  },
  {
    id: 'table.copy',
    keys: ['KeyC'],
    modifiers: { ctrl: true },
    label: 'Copy',
    description: 'Copy focused row or selected rows as JSON',
    context: 'table',
    category: 'Selection',
  },
  {
    id: 'table.escape',
    keys: ['Escape'],
    label: 'Clear selection, drilldown, or filters',
    description: 'Clear selection, text filter, exit drilldown, or advanced filters (focus remains)',
    context: 'table',
    category: 'Selection',
  },
] as const

// ─────────────────────────────────────────────────────────────────────────
// BOTTOM PANEL (Priority 40)
// ─────────────────────────────────────────────────────────────────────────

export const panelHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'panel.close',
    keys: ['Escape'],
    label: 'Close panel',
    description: 'Close panel (when no input focused)',
    context: 'panel',
    category: 'Panel',
  },
  {
    id: 'panel.nextTab',
    keys: ['Tab'],
    modifiers: { ctrl: true },
    label: 'Next tab',
    context: 'panel',
    category: 'Panel',
  },
  {
    id: 'panel.prevTab',
    keys: ['Tab'],
    modifiers: { ctrl: true, shift: true },
    label: 'Previous tab',
    context: 'panel',
    category: 'Panel',
  },
  {
    id: 'panel.closeTab',
    keys: ['KeyW'],
    modifiers: { ctrl: true },
    label: 'Close tab',
    context: 'panel',
    category: 'Panel',
  },
] as const

// ─────────────────────────────────────────────────────────────────────────
// COMMAND INPUT (Priority 50)
// ─────────────────────────────────────────────────────────────────────────

export const commandHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'command.cancel',
    keys: ['Escape'],
    label: 'Cancel',
    description: 'Clear input and return focus',
    context: 'command',
    category: 'Commands',
    allowInInput: true,
  },
  {
    id: 'command.execute',
    keys: ['Enter'],
    label: 'Execute',
    description: 'Execute command or apply filter',
    context: 'command',
    category: 'Commands',
    allowInInput: true,
  },
  {
    id: 'command.nextSuggestion',
    keys: ['ArrowDown'],
    label: 'Next suggestion',
    context: 'command',
    category: 'Commands',
    allowInInput: true,
  },
  {
    id: 'command.prevSuggestion',
    keys: ['ArrowUp'],
    label: 'Previous suggestion',
    context: 'command',
    category: 'Commands',
    allowInInput: true,
  },
  {
    id: 'command.accept',
    keys: ['Tab'],
    label: 'Accept autocomplete',
    context: 'command',
    category: 'Commands',
    allowInInput: true,
  },
] as const

// ─────────────────────────────────────────────────────────────────────────
// DIALOG (Priority 30+)
// These are for display in Help modal. Actual handling is via wildcard handler.
// ─────────────────────────────────────────────────────────────────────────

export const dialogHotkeys: readonly HotkeyDefinition[] = [
  {
    id: 'dialog.cancel',
    keys: ['Escape'],
    label: 'Cancel',
    description: 'Cancel and close dialog',
    context: 'dialog',
    category: 'Dialog',
    allowInInput: true,
  },
  {
    id: 'dialog.confirm',
    keys: ['Enter'],
    label: 'Confirm',
    description: 'Confirm primary action',
    context: 'dialog',
    category: 'Dialog',
    allowInInput: false,
  },
  {
    id: 'dialog.prevButton',
    keys: ['ArrowLeft'],
    label: 'Previous button',
    description: 'Focus previous button',
    context: 'dialog',
    category: 'Dialog',
  },
  {
    id: 'dialog.nextButton',
    keys: ['ArrowRight'],
    label: 'Next button',
    description: 'Focus next button',
    context: 'dialog',
    category: 'Dialog',
  },
] as const
