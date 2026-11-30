/**
 * useResourceNavigation.ts -- Composable for navigating to resource detail pages.
 *
 * Two entry points:
 *  - navigateTo(link: ResourceLink) — Kind-based (uses kindToResourceType; lossy
 *    for CRDs but OK for the 4 existing callers that only traffic in core kinds:
 *    ResourceRefLink, ContainerCard, TemplateContainerCard, ResourceInfoBar).
 *  - navigateToByKindKey(kindKey, name, opts) — pre-resolved routing for CRD-safe
 *    navigation (e.g. from NamespaceAllResourcesView/KindGroupBlock where the
 *    kindKey is already known from discovery).
 *
 * Both methods use router.push (NOT replace) so the browser history stack
 * preserves the click-nav step; this is what makes the Esc-to-go-back pattern
 * (ResourceDetailPage.vue, NamespaceAllResourcesView.vue) work.
 *
 * Extracted from ResourceInfoBar.vue originally.
 */
import { useRoute, useRouter } from 'vue-router'
import { kindToResourceType } from '@/utils/kindMapping'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'

export interface NavigateByKindKeyOptions {
  /** Namespace for namespaced resources. Omit for cluster-scoped. */
  namespace?: string
  /** Override cluster. Defaults to current route's `cluster` param. */
  cluster?: string
}

export function useResourceNavigation() {
  const route = useRoute()
  const router = useRouter()

  /**
   * Navigate to a resource detail page.
   * Uses cluster from current route params. Namespace passed via query when present.
   */
  function navigateTo(link: ResourceLink) {
    const cluster = route.params.cluster as string
    const resourceType = kindToResourceType(link.kind)

    router.push({
      name: 'resource-detail',
      params: {
        cluster,
        resourceType,
        name: link.name,
      },
      query: link.namespace ? { ns: link.namespace } : undefined,
    })
  }

  /**
   * Navigate to a resource detail page using a pre-resolved kindKey
   * (buildResourceKey(group, name) form — e.g. 'pods', 'apps.deployments',
   * 'cert-manager.io.certificates').
   *
   * Prefer this over navigateTo when the caller already has the group-prefixed
   * key available (e.g. from discoveryStore) — it avoids kindToResourceType's
   * lossy lowercase+s fallback and keeps CRD routing collision-safe.
   *
   * Uses router.push so the history stack preserves the click-nav step for
   * subsequent Esc → router.back() (see file header).
   *
   * Caller contract (NOT validated here — kept as a thin router wrapper):
   *  - `kindKey` must be non-empty; callers in this codebase source it from
   *    `KindGroup.kindKey` (always populated via buildResourceKey).
   *  - `opts.namespace` is treated as "no namespace" when falsy — the empty
   *    string `''` and `undefined` both produce `query: undefined`. Pass it
   *    ONLY for namespaced kinds; omit for cluster-scoped kinds (the detail
   *    page silently ignores a spurious `?ns=` for cluster-scoped kinds, but
   *    callers should not rely on that — it's a forgiveness feature, not a
   *    contract).
   *  - `opts.cluster`, when provided, overrides the current route's cluster.
   */
  function navigateToByKindKey(
    kindKey: string,
    name: string,
    opts: NavigateByKindKeyOptions = {},
  ) {
    const cluster = opts.cluster ?? (route.params.cluster as string)

    router.push({
      name: 'resource-detail',
      params: {
        cluster,
        resourceType: kindKey,
        name,
      },
      query: opts.namespace ? { ns: opts.namespace } : undefined,
    })
  }

  return { navigateTo, navigateToByKindKey }
}
