/**
 * kindMeta.ts — Shared visual metadata for namespaced resource Kinds.
 *
 * Maps a Kind to { family, icon, colorClass } for ResourceKindRail (master pane)
 * and any family-grouped UI. Single source of truth — add new Kinds here only.
 * Mirrors utils/containerKindMeta.ts (same Record + resolver shape).
 *
 * Lookup precedence (getKindMeta): display `kind` name → `kindKey` → Box/Other
 * fallback. Never throws — CRDs (arbitrary display kind) reliably hit Other.
 */
import {
  Layers,
  Database,
  Grid3x3,
  Clock,
  Share2,
  Globe,
  Shield,
  Cable,
  Plug,
  FileText,
  KeyRound,
  HardDrive,
  User,
  ShieldCheck,
  TrendingUp,
  ShieldAlert,
  Box,
} from 'lucide-vue-next'
import type { Component } from 'vue'

export type KindFamily =
  | 'workloads'
  | 'network'
  | 'config'
  | 'storage'
  | 'scaling'
  | 'rbac'
  | 'other'

export interface KindMeta {
  family: KindFamily
  /** Lucide icon component */
  icon: Component
  /** Tailwind colour class using a semantic token (e.g. "text-status-info") */
  colorClass: string
}

/** Canonical family render order (issue §4.4) + human labels for the rail. */
export const FAMILY_ORDER: readonly KindFamily[] = [
  'workloads',
  'network',
  'config',
  'storage',
  'scaling',
  'rbac',
  'other',
]

export const FAMILY_LABEL: Record<KindFamily, string> = {
  workloads: 'Workloads',
  network: 'Network',
  config: 'Config',
  storage: 'Storage',
  scaling: 'Scaling',
  rbac: 'RBAC',
  other: 'Other',
}

/** Per-family colour class — five reuse existing tokens; two are new. */
const FAMILY_COLOR: Record<KindFamily, string> = {
  workloads: 'text-status-info', // existing
  network: 'text-family-network', // NEW token
  config: 'text-status-success', // existing
  storage: 'text-family-storage', // NEW token
  scaling: 'text-status-warning', // existing
  rbac: 'text-muted-foreground', // existing
  other: 'text-primary', // existing
}

// Keyed by Kind DISPLAY name (issue §4.4). Extend here only.
const META_MAP: Record<string, { family: KindFamily; icon: Component }> = {
  // Workloads
  Deployment: { family: 'workloads', icon: Layers },
  StatefulSet: { family: 'workloads', icon: Database },
  DaemonSet: { family: 'workloads', icon: Grid3x3 },
  ReplicaSet: { family: 'workloads', icon: Layers },
  ReplicationController: { family: 'workloads', icon: Layers },
  Job: { family: 'workloads', icon: Clock },
  CronJob: { family: 'workloads', icon: Clock },
  // Network
  Service: { family: 'network', icon: Share2 },
  Ingress: { family: 'network', icon: Globe },
  IngressClass: { family: 'network', icon: Globe },
  NetworkPolicy: { family: 'network', icon: Shield },
  Endpoints: { family: 'network', icon: Cable },
  EndpointSlice: { family: 'network', icon: Plug },
  // Config & secrets
  ConfigMap: { family: 'config', icon: FileText },
  Secret: { family: 'config', icon: KeyRound },
  // Storage
  PersistentVolumeClaim: { family: 'storage', icon: HardDrive },
  // Scaling & policy
  HorizontalPodAutoscaler: { family: 'scaling', icon: TrendingUp },
  PodDisruptionBudget: { family: 'scaling', icon: ShieldAlert },
  // Access (RBAC)
  ServiceAccount: { family: 'rbac', icon: User },
  Role: { family: 'rbac', icon: ShieldCheck },
  RoleBinding: { family: 'rbac', icon: ShieldCheck },
}

const OTHER_FALLBACK = { family: 'other' as const, icon: Box }

/**
 * Resolve visual metadata for a Kind. Display-name first, then kindKey, then
 * Box/Other — never throws.
 */
export function getKindMeta(kind: string, kindKey?: string): KindMeta {
  const hit =
    META_MAP[kind] ?? (kindKey ? META_MAP[kindKey] : undefined) ?? OTHER_FALLBACK
  return { family: hit.family, icon: hit.icon, colorClass: FAMILY_COLOR[hit.family] }
}
