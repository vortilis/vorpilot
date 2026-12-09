/**
 * itemView.ts — how a What's new item shows, wherever it is listed (the
 * dialog after an update, Settings → About): its icon — the notice sign, the
 * screen's, the action's, or its own — the action's shortcut, and the label of
 * the link to its screen; and where that link goes now.
 */
import type { Component } from 'vue'
import { formatHotkey, getHotkeyById } from '@/composables/keyboard/hotkeyRegistry'
import { resolveActionIcon } from '@/features/resources/composables/actionIconMap'
import { APP_SCREENS, appScreenPath } from '@/lib/appScreens'
import { buildReportPath } from '@/stores/contextStore'
import { FALLBACK_ICON, NOTICE_ICON, WHATS_NEW_ICONS } from './icons'
import type { ReleaseItem } from './releases'

export interface ItemView {
  icon: Component
  /** The action's shortcut ('' without an action). */
  shortcut: string
  /** "Open <screen>" ('' without a screen). */
  link: string
}

export function itemView(item: ReleaseItem): ItemView {
  const hotkey = item.action ? getHotkeyById(item.action) : undefined
  const screen = item.screen ? APP_SCREENS[item.screen] : undefined
  const icon = item.notice
    ? NOTICE_ICON
    : screen?.icon ?? resolveActionIcon(hotkey?.icon) ?? (item.icon ? WHATS_NEW_ICONS[item.icon] : undefined) ?? FALLBACK_ICON
  return {
    icon,
    shortcut: hotkey ? formatHotkey(hotkey) : '',
    link: screen ? `Open ${screen.title}` : '',
  }
}

/** Where an item's link goes now: its screen, a cluster report under the selected cluster. */
export function itemPath(item: ReleaseItem): string | null {
  return item.screen ? appScreenPath(item.screen, report => buildReportPath(report)) : null
}
