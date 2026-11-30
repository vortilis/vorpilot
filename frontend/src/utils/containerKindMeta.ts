/**
 * containerKindMeta.ts -- Shared visual metadata for container kinds.
 *
 * Maps ContainerKind to { icon, label, colorClass } for use in both
 * ContainerCard (live) and TemplateContainerCard (template) headers.
 * Single source of truth -- add new kinds here only.
 */
import { Play, Box, Zap, RefreshCw } from 'lucide-vue-next'
import type { Component } from 'vue'
import type { ContainerKind } from '@/utils/parseContainerStatus'

export interface ContainerKindMeta {
  /** Lucide icon component */
  icon: Component
  /** Human-readable label (e.g. "Init", "Sidecar") */
  label: string
  /** Tailwind color class using semantic tokens (e.g. "text-status-info") */
  colorClass: string
}

const META_MAP: Record<ContainerKind, ContainerKindMeta> = {
  init: {
    icon: Play,
    label: 'Init',
    colorClass: 'text-muted-foreground',
  },
  sidecar: {
    icon: RefreshCw,
    label: 'Sidecar',
    colorClass: 'text-muted-foreground',
  },
  regular: {
    icon: Box,
    label: 'Regular',
    colorClass: 'text-muted-foreground',
  },
  ephemeral: {
    icon: Zap,
    label: 'Ephemeral',
    colorClass: 'text-status-warning',
  },
}

/**
 * Get visual metadata for a container kind.
 * Returns icon component, display label, and color class.
 */
export function getContainerKindMeta(kind: ContainerKind): ContainerKindMeta {
  return META_MAP[kind]
}
