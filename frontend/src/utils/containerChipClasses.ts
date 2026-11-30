/**
 * containerChipClasses.ts -- Shared CSS class mappers for container card chips.
 *
 * Provides probeChipClass (probe handler type -> chip variant) and
 * pullPolicyChipClass (imagePullPolicy -> badge variant).
 * Used by ContainerCard.vue and TemplateContainerCard.vue to avoid duplication.
 */
import type { ProbeHandlerType } from '@/utils/parseContainerStatus'

/**
 * Probe chip CSS class — neutral for all handler types.
 * The handler type is already visible as text in the chip label,
 * so color differentiation adds noise without value.
 */
export function probeChipClass(_type: ProbeHandlerType): string {
  return 'chip--probe'
}

/**
 * Map imagePullPolicy value to the badge CSS modifier class.
 * Always -> pull-policy--always (blue), Never -> pull-policy--never (yellow),
 * IfNotPresent or default -> pull-policy--if-not-present (neutral).
 */
export function pullPolicyChipClass(policy: string | undefined): string {
  switch (policy) {
    case 'Always':        return 'pull-policy--always'
    case 'IfNotPresent':  return 'pull-policy--if-not-present'
    case 'Never':         return 'pull-policy--never'
    default:              return 'pull-policy--if-not-present'
  }
}
