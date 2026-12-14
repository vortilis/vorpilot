/**
 * resourceViewNotAvailable.ts — what a resource list says in place of a
 * loading spinner that would never end.
 *
 * - The cluster is not in the live catalog and its discovery never came in (a
 *   link to a cluster that does not exist or is hidden; an embedded Scout
 *   answers such a link with an empty snapshot, which does not count as
 *   discovery in): the catalog rule
 *   (useCatalogMembership) leaves the page after its grace — 2 s, or 30 s for
 *   a remote cluster that may still join after a server restart — and until
 *   then the page says why instead of "Loading API discovery...". The words
 *   are the rule's own notification's: the two cases cannot be told apart. A
 *   cluster whose discovery is in keeps its table through a departure grace,
 *   as the rule intends.
 * - The cluster's discovery is in and does not list the type (a CRD removed, a
 *   stale bookmark). Retry reads discovery again; the type coming back opens
 *   the list by itself.
 */

export interface NotAvailableInput {
  /** The cluster catalog delivered a list: before it, absence says nothing. */
  catalogLive: boolean
  clusterInCatalog: boolean
  /** useResourceData.discoveryHasTypes: an empty snapshot does not count as discovery in */
  discoveryHasTypes: boolean
  /** useResourceData.typeNotServed */
  typeNotServed: boolean
  clusterName: string
  typeName: string
}

export interface NotAvailableState {
  title: string
  detail: string
  /** Whether a Retry can change anything (the catalog rule handles a missing cluster). */
  retry: boolean
}

export function resourceViewNotAvailable(input: NotAvailableInput): NotAvailableState | null {
  if (input.catalogLive && !input.clusterInCatalog && !input.discoveryHasTypes) {
    return {
      title: `Cluster ${input.clusterName} is not available`,
      detail: 'It does not exist or is hidden from you.',
      retry: false,
    }
  }
  if (input.typeNotServed) {
    return {
      title: `Cluster ${input.clusterName} does not serve ${input.typeName}`,
      detail: 'It may have been removed. This page opens again when the cluster serves it.',
      retry: true,
    }
  }
  return null
}
