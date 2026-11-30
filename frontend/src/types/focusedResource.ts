/**
 * focusedResource.ts - Types for QuickInfoBar focused resource state
 *
 * Data extracted from ResourceRow.structuredData for display in QuickInfoBar.
 * In table-only mode, full K8s object is not available.
 */

import type { PodUIStatus, PodUIColor, ContainerStatusInfo } from '@/services/adapters/types-core'

/**
 * Data for QuickInfoBar, extracted from structured_data Scout API.
 * In table-only mode full K8s object is not available.
 */
export interface FocusedResource {
  // Identification (from ResourceRow)
  name: string
  namespace?: string
  uid?: string

  // From structured_data (all resources)
  labels?: Record<string, string>

  // Pod-specific (from structured_data.status)
  podStatus?: {
    phase?: string
    podIP?: string
    conditions?: Array<{ type: string; status: string }>
    containerStatuses?: ContainerStatusInfo[]
    initContainerStatuses?: ContainerStatusInfo[]
  }

  // Node-specific (from structured_data.taints)
  taints?: Array<{ key: string; value?: string; effect: string }>

  // Pod-specific (from structured_data.nodeName / spec.nodeName)
  nodeName?: string

  // Service-specific (from structured_data)
  externalIPs?: string[]
  selector?: Record<string, string>
  endpoints?: Array<{
    ip: string
    port: number
    protocol?: string
    ready: boolean
    podName?: string
  }>

  // Workload-specific (from hidden table columns)
  workloadContainers?: Array<{ name: string; image: string }>

  // Timestamp (from creation_timestamp)
  creationTimestamp?: Date

  // Pod UI status (computed from structuredData via computePodUIStatus)
  uiStatus?: PodUIStatus
  uiColor?: PodUIColor
}
