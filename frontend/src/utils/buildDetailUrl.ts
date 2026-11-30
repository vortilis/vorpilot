/**
 * buildDetailUrl — Builds the router path to a resource detail page.
 *
 * Pattern: /c/{clusterId}/{resourceType}/{name}[?ns={namespace}]
 * Cluster-scoped resources (nodes, namespaces, etc.) omit the namespace query param.
 */

export interface DetailUrlParams {
  clusterId: string
  resourceType: string
  name: string
  namespace?: string | null
}

export function buildDetailUrl(params: DetailUrlParams): string {
  const { clusterId, resourceType, name, namespace } = params
  const base = `/c/${encodeURIComponent(clusterId)}/${resourceType}/${encodeURIComponent(name)}`
  return namespace ? `${base}?ns=${encodeURIComponent(namespace)}` : base
}
