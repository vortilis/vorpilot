/**
 * actionIconMap -- Maps HotkeyDefinition.icon string to Lucide Vue component.
 *
 * Used by What's new (features/whatsnew/itemView.ts) to show an action's icon.
 * Only includes icons used in hotkeys-actions.ts resource actions.
 */
import {
  Bug,
  Terminal,
  SquareTerminal,
  FolderOpen,
  Info,
  Pencil,
  FileCode,
  Trash2,
  RotateCcw,
  Network,
  Ban,
  CheckCircle,
  ArrowDownToLine,
  Play,
  Pause,
  PlayCircle,
  RotateCw,
  Maximize2,
  Image,
  Code,
  Tag,
  Magnet,
} from 'lucide-vue-next'
import type { Component } from 'vue'

const ICON_MAP: Record<string, Component> = {
  Bug,
  Terminal,
  SquareTerminal,
  FolderOpen,
  Info,
  Pencil,
  FileCode,
  Trash2,
  RotateCcw,
  Network,
  Ban,
  CheckCircle,
  ArrowDownToLine,
  Play,
  Pause,
  PlayCircle,
  RotateCw,
  Maximize2,
  Image,
  Code,
  Tag,
  Magnet,
}

/**
 * Resolve icon name from HotkeyDefinition to Lucide component.
 * Returns undefined if icon name not found (action has no icon).
 */
export function resolveActionIcon(iconName: string | undefined): Component | undefined {
  if (!iconName) return undefined
  return ICON_MAP[iconName]
}
