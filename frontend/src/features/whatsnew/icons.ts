/**
 * icons.ts — the icons a What's new item may name when it has neither a
 * screen nor an action to take one from. A closed list, so a misspelled name
 * fails the type check and every item renders an icon; add one when an entry
 * needs it.
 */
import type { Component } from 'vue'
import { CircleArrowUp, FilePlus2, Sparkles, SquareSplitHorizontal, TriangleAlert } from 'lucide-vue-next'

export const WHATS_NEW_ICONS = {
  CircleArrowUp,
  FilePlus2,
  Sparkles,
  SquareSplitHorizontal,
} satisfies Record<string, Component>

export type WhatsNewIconName = keyof typeof WHATS_NEW_ICONS

/** The one icon of a notice. */
export const NOTICE_ICON: Component = TriangleAlert

/** An item that names no icon and has nothing to take one from. */
export const FALLBACK_ICON: Component = Sparkles
