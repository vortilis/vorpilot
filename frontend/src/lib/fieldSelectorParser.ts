/**
 * fieldSelectorParser.ts - K8s field selector string -> FieldFilter[]
 *
 * Thin wrapper over parseLabelSelector. Field selectors are a strict
 * subset of label selector syntax: only equals (=) and notEquals (!=).
 * exists/notExists are not valid in K8s field selectors and are filtered.
 *
 * @see lib/labelSelectorParser.ts - underlying parser
 * @see stores/fieldFilterStore.ts - FieldFilter type
 */
import { parseLabelSelector } from './labelSelectorParser'
import type { FieldFilter, FieldFilterType } from '@/stores/fieldFilterStore'

export function parseFieldSelector(selector: string): FieldFilter[] {
  const labelFilters = parseLabelSelector(selector)
  return labelFilters
    .filter(f => f.type === 'equals' || f.type === 'notEquals')
    .map(f => ({
      id: f.id,
      key: f.key,        // field path preserved as-is (e.g., "status.phase")
      value: f.value!,   // guaranteed non-undefined for equals/notEquals
      type: f.type as FieldFilterType,
    }))
}
