/**
 * podOwner.ts — what the icon beside a pod's name says about who runs the pod.
 * The icon set lives here, in one map.
 */
import type { Component } from 'vue'
import { CircleDashed, Copy, Database, Layers, Pin, Play, Puzzle, Server } from 'lucide-vue-next'
import type { StructuredData } from '@/services/adapters/types'

export interface PodOwnerMark {
  icon: Component
  /** The tooltip. */
  label: string
}

const BUILT_IN: Record<string, Component> = {
  Deployment: Layers,
  ReplicaSet: Copy,
  DaemonSet: Server,
  StatefulSet: Database,
  Job: Play,
}

/** The mark for a pod's owner; undefined when Scout does not report it. */
export function podOwnerMark(owner: StructuredData['owner']): PodOwnerMark | undefined {
  if (!owner) return undefined
  const { kind, name, custom } = owner
  if (!kind) return { icon: CircleDashed, label: 'No owner' }
  if (custom) return { icon: Puzzle, label: `${kind} ${name} (custom resource)` }
  if (kind === 'Node') return { icon: Pin, label: `Static pod of node ${name}` }
  return { icon: BUILT_IN[kind] ?? Puzzle, label: `${kind} ${name}` }
}
