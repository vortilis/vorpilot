/**
 * useGenericForm.ts — the state of the generic create page, for every kind
 * without a form of its own (createTargets.pageKindFor): the shared form
 * state (useCreateDoc) with the kind's fields drawn from its schema from the
 * root of the object, below the name, namespace, labels and annotations of
 * the frame (CreatePageShell).
 *
 * The object starts with apiVersion, kind and, for a namespaced kind, the
 * namespace; when the cluster's schema comes, the root fields it requires
 * (and spec) are added, and what was typed meanwhile stays. The create runs in
 * the frame (useCreatePage), which binds to the form once it exists: a schema
 * that comes during a create waits for its end (busy, afterCreate), and what
 * the schema seeds is reported to the frame as part of the object the page
 * opened with, not as something entered — seeds that come before the binding
 * wait for it.
 *
 * A Namespace's name is a DNS label (no dots); every other kind's a DNS subdomain.
 */
import { apiVersionOf } from '../createForm/createTargets'
import { labelNameError, objectName, requiredSubdomainError } from '../createForm/objectNames'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import type { CreatePageBinding } from './useCreatePage'

/** The page's one "tab": it has none, but the form state counts errors per tab. */
type Tab = 'main'

/** The core Namespace, whose name becomes a DNS label in every object's address. */
function isNamespaceKind(target: { group: string; kind: string }): boolean {
  return target.group === '' && target.kind === 'Namespace'
}

export function useGenericForm(options: PageFormOptions) {
  const { target } = options
  const metadata: Record<string, unknown> = target.namespaced && options.namespace ? { namespace: options.namespace } : {}

  let binding: CreatePageBinding | null = null
  const unbound: Record<string, unknown>[] = []

  const form = useCreateDoc<Tab>(
    {
      clusterId: options.clusterId,
      target,
      initial: { apiVersion: apiVersionOf(target), kind: target.kind, metadata },
      seedFromSchema: true,
      busy: () => binding?.busy() ?? false,
      onSeeded: fields => {
        if (binding) binding.seeded(fields)
        else unbound.push(fields)
      },
    },
    ({ doc }) => ({
      // Other fields start at the root: the schema's root leaves out metadata, apiVersion and kind.
      anchors: () => [{ path: [], tab: 'main' }],
      handTargets: () => metaTargets<Tab>('main'),
      nameError: () => {
        if (!isNamespaceKind(target)) return requiredSubdomainError(doc)
        const name = objectName(doc).trim()
        return name ? labelNameError(name) : 'Required'
      },
    }),
  )

  function bindFlow(next: CreatePageBinding): void {
    binding = next
    for (const fields of unbound.splice(0)) next.seeded(fields)
  }

  return { ...form, bindFlow, afterCreate: () => form.applyPendingSchema() }
}

export type GenericForm = ReturnType<typeof useGenericForm>
