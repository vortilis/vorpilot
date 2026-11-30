/**
 * useOfferedActions — resource actions a deployment does not offer at all.
 *
 * One rule today: port-forward is hidden on Server CE — Scout refuses
 * it there, so the action, its hotkey and every list it sits in (table toolbar,
 * embedded pods table, detail page Actions menu) leave it out instead of showing
 * an action that can only fail. The reactive edition comes from useAppEdition;
 * before the first payload port-forward counts as not offered, so nothing flashes
 * on a CE cold start.
 *
 * This is not a feature tier: everywhere else everything is offered.
 */
import { useAppEdition } from '@/composables/useAppEdition'

export const PORT_FORWARD_ACTION = 'action.portForward'

export function useOfferedActions() {
  const { portForwardAvailable } = useAppEdition()

  /** Whether this deployment offers the action. Reactive when read in a computed. */
  function isOffered(actionId: string): boolean {
    return actionId !== PORT_FORWARD_ACTION || portForwardAvailable.value
  }

  return { isOffered }
}
