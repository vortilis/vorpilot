/**
 * fieldFilterConfig.ts - Preset field filter configuration
 *
 * Defines which fields are filterable per resource type.
 * Only fields present in FocusedResource (from StructuredData) can be offered.
 * No arbitrary field path input -- preset only for type safety.
 *
 * IMPORTANT: valueExtractor must use the real K8s field value, NOT the UI
 * presentation value. For pods, use podStatus.phase (e.g., "Running"), NOT
 * uiStatus (e.g., "CrashLoopBackOff"). The context menu shows the K8s value.
 */
import type { FocusedResource } from '@/types/focusedResource'

export interface PresetField {
  /** K8s field selector path (e.g., "status.phase") */
  fieldPath: string
  /** Display label for UI (e.g., "Phase") */
  displayLabel: string
  /** Extract current value from FocusedResource */
  valueExtractor: (resource: FocusedResource) => string | undefined
}

export const PRESET_FIELDS: Record<string, PresetField[]> = {
  pods: [
    {
      fieldPath: 'status.phase',
      displayLabel: 'Phase',
      valueExtractor: (r) => r.podStatus?.phase,
    },
    {
      fieldPath: 'spec.nodeName',
      displayLabel: 'Node',
      valueExtractor: (r) => r.nodeName,
    },
  ],
}

export function getPresetFields(resourceType: string): PresetField[] {
  return PRESET_FIELDS[resourceType] ?? []
}
