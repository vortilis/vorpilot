/**
 * useBackNavigation - History-aware back navigation with fallback.
 *
 * `router.back()` is a no-op (or escapes the SPA) when the user lands on a
 * routed view via direct URL / bookmark — there is no prior history entry.
 * For top-level destinations like reports we resolve that by falling back to
 * a caller-supplied route (typically the cluster root, which the router
 * redirects to the user's appropriate default landing — but see Roadmap B
 * for the ClusterHealthView deviation that escapes an admin redirect loop).
 *
 * `router.replace()` is used for the fallback so the no-history state is
 * not turned into a forward-history entry the user can re-enter via the
 * browser forward button.
 */
import { useRouter, type RouteLocationRaw } from 'vue-router'

export interface UseBackNavigationReturn {
  goBack: () => void
}

/**
 * @param fallback - Lazy resolver returning the route to navigate to when
 *   `window.history.length <= 1`. Lazy so callers can capture reactive
 *   route params (e.g. `route.params.cluster`) at click time, not at
 *   composable-setup time.
 */
export function useBackNavigation(
  fallback: () => RouteLocationRaw,
): UseBackNavigationReturn {
  const router = useRouter()

  function goBack(): void {
    if (window.history.length > 1) {
      router.back()
    } else {
      router.replace(fallback())
    }
  }

  return { goBack }
}
