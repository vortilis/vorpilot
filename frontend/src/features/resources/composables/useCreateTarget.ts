/**
 * useCreateTarget.ts — what the create page creates, from its URL alone
 * (cluster + the kind's key or bare plural): the page is reached from a table,
 * but also by a link, a reload or a restored route, so it reads discovery itself.
 *
 * The answer is found once discovery of that cluster is ready, and then kept:
 * a later reopen of discovery (an identity change, a reconnect) never resets a
 * form being filled. Every kind people create by hand (createTargets.isCreatable)
 * gets a page — its own form, or the generic one. Otherwise the page says why:
 * - missing: the cluster does not serve the kind;
 * - not-creatable: no verb create, the cluster creates such objects itself,
 *   or they cannot be read back; listKey is where its list is (null: it has
 *   none, or several groups serve the bare plural and none of them is creatable);
 * - choice: a bare plural that several groups serve, with the creatable ones
 *   — the page offers each, or opens the only one at once.
 */
import { computed, shallowRef, watch, type Ref } from 'vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import type { ApiResource } from '@/services/adapters/types'
import {
  createTargetOf, isCreatable, pageKindFor, resourceKeyOf, type CreateTarget, type PageKind,
} from '../createForm/createTargets'

export interface ResolvedCreateTarget {
  target: CreateTarget
  page: PageKind
}

export type CreateTargetState =
  | { status: 'loading' }
  | { status: 'missing' }
  | { status: 'not-creatable'; kind: string; listKey: string | null }
  | { status: 'choice'; candidates: CreateTarget[] }
  | ({ status: 'ready' } & ResolvedCreateTarget)

function notCreatable(resource: ApiResource): CreateTargetState {
  return {
    status: 'not-creatable',
    kind: resource.kind,
    listKey: resource.verbs.includes('list') ? resourceKeyOf({ group: resource.group, resource: resource.name }) : null,
  }
}

function stateOf(found: ApiResource | { ambiguous: ApiResource[] } | null): CreateTargetState {
  if (!found) return { status: 'missing' }
  if ('ambiguous' in found) {
    const creatable = found.ambiguous.filter(isCreatable)
    // No group's list is the one the address meant: the cluster's start page.
    if (creatable.length === 0) return { status: 'not-creatable', kind: found.ambiguous[0].kind, listKey: null }
    return { status: 'choice', candidates: creatable.map(createTargetOf) }
  }
  if (!isCreatable(found)) return notCreatable(found)
  const target = createTargetOf(found)
  return { status: 'ready', target, page: pageKindFor(target) }
}

export function useCreateTarget(clusterId: Ref<string>, resourceType: Ref<string>) {
  const discovery = useDiscoveryStore()
  const resolved = shallowRef<CreateTargetState>({ status: 'loading' })

  /** True once the answer is found. */
  function resolve(): boolean {
    if (discovery.currentClusterId !== clusterId.value || !discovery.isReady) return false
    resolved.value = stateOf(discovery.resolveCreateKey(resourceType.value))
    return true
  }

  // The answer is kept: once found, discovery is no longer read (every snapshot would scan it again).
  if (!resolve()) {
    const stop = watch(
      [() => discovery.currentClusterId, () => discovery.isReady, () => discovery.resources],
      () => { if (resolve()) stop() },
    )
  }

  return { state: computed(() => resolved.value) }
}
