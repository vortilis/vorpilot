/**
 * factFetch.ts — one unary read of a cluster fact and what its failure means
 * on the cluster page: no permission ("no access"), a cluster that is not
 * ready (Scout refuses resource reads with FailedPrecondition), or any other
 * failure ("unavailable"). The node list is read page by page and folded as
 * it arrives (nodeFacts.ts); the caller's `isCurrent` is checked after every
 * page, so a page left behind stops paging (a Wails call cannot be aborted —
 * a late answer is dropped instead).
 */
import { Code, ConnectError } from '@connectrpc/connect'
import type { ScoutClientAdapter } from '@/services/adapters/types'
import { isPermissionDenied } from '@/features/reports/lib/kubeletAccess'
import { addNodes, emptyNodeFacts, type NodeFacts } from './nodeFacts'

/** A fact as the page shows it. */
export type FactState<T> =
  | { state: 'loading' }
  | { state: 'ready'; value: T; partial?: boolean }
  | { state: 'no-access' }
  | { state: 'not-ready' }
  | { state: 'unavailable'; message: string }

/** Nodes per list page: small pages bound what one answer carries. */
export const NODE_PAGE_LIMIT = 200

/** The gRPC code of an error from either transport (ConnectError, or Wails' "code = X" text). */
function grpcCode(err: unknown): string | undefined {
  if (err instanceof ConnectError) return Code[err.code]
  const text = String((err as { message?: string })?.message ?? err)
  return /code = (\w+)/.exec(text)?.[1]
}

/** What a failed read means for the page. */
export function factFailure(err: unknown): FactState<never> {
  if (isPermissionDenied(err)) return { state: 'no-access' }
  const code = grpcCode(err)
  if (code === 'FailedPrecondition') return { state: 'not-ready' }
  if (code === 'Unimplemented') return { state: 'unavailable', message: 'Not supported by this version of Scout' }
  return { state: 'unavailable', message: String((err as { message?: string })?.message ?? err) }
}

/** The list's continue token expired mid-paging (410): what was read stays, marked partial. */
function continueExpired(err: unknown): boolean {
  return /continue parameter is too old|\b410\b/i.test(String((err as { message?: string })?.message ?? err))
}

/**
 * The cluster's nodes folded into facts, or undefined when `isCurrent` turned
 * false (the answer is dropped).
 */
export async function fetchNodeFacts(
  client: Pick<ScoutClientAdapter, 'listResources'>,
  clusterId: string,
  isCurrent: () => boolean,
): Promise<FactState<NodeFacts> | undefined> {
  if (!client.listResources) return { state: 'unavailable', message: 'Not supported by this client' }
  const facts = emptyNodeFacts()
  let continueToken: string | undefined
  try {
    do {
      const page = await client.listResources({ clusterId, namespace: '', resourceType: 'nodes', limit: NODE_PAGE_LIMIT, continueToken })
      if (!isCurrent()) return undefined
      addNodes(facts, page.items)
      continueToken = page.continueToken || undefined
    } while (continueToken)
  } catch (err) {
    if (!isCurrent()) return undefined
    if (continueToken && continueExpired(err)) return { state: 'ready', value: facts, partial: true }
    return factFailure(err)
  }
  return { state: 'ready', value: facts }
}
