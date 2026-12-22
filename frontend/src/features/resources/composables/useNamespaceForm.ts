/**
 * useNamespaceForm.ts — the state of the Namespace create page: the shared
 * form state (useCreateDoc) with Pod Security over its labels
 * (podSecurity.ts) and the boxes that make NetworkPolicies after it
 * (namespaceKinds.ts), which useCreateFlow creates in a second call. The
 * boxes are locked while a create runs: it sends the set fixed at the press.
 *
 * Whether the user may create NetworkPolicies in the namespace being typed is
 * asked while the box is ticked (useAccessAnswer: after a pause in typing,
 * dropped at once on any change, again after an identity change). A denial
 * blocks Create, with the reason at the box; the box is not unticked for the
 * user. "Unknown" blocks nothing. On platforms that grant permissions when a
 * namespace is created (Capsule tenants, Rancher projects) this check, made
 * before the namespace exists, may refuse wrongly: unticking the box is the
 * way through, and the policies can be added afterwards.
 *
 * Open in YAML with the box ticked needs a valid name (Deploy would put
 * policies without a namespace into the sidebar's one), and reads the
 * namespace first (fresh): Deploy applies to what is there, so an existing
 * one — or one that could not be checked — is asked about before leaving.
 */
import { computed, onScopeDispose, reactive, ref, shallowRef, watch } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { labelNameError, objectName } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { podSecurityChecks, podSecurityTargets } from '../createForm/podSecurity'
import {
  initialNamespace, namespaceDependents, openInYamlQuestion, policyDeniedText, type NamespaceCheck, type PolicyChoice,
} from '../createForm/namespaceKinds'
import type { Dependents } from '../createForm/dependents'
import type { CreateTarget } from '../createForm/createTargets'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useAccessAnswer } from './useCreateAccess'
import { useObjectRead } from './useObjectRead'
import type { CreatePageBinding } from './useCreatePage'

type Tab = 'main'

const NETWORK_POLICIES: CreateTarget = {
  group: 'networking.k8s.io', version: 'v1', kind: 'NetworkPolicy', namespaced: true, resource: 'networkpolicies',
}

export function useNamespaceForm(options: PageFormOptions) {
  const { clusterId } = options
  const dialogs = useActionDialogsStore()

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialNamespace() },
    ({ doc }) => ({
      anchors: () => [{ path: ['spec'], tab: 'main' }],
      handTargets: () => [...metaTargets<Tab>('main'), ...podSecurityTargets<Tab>('main')],
      // A namespace's name is a DNS label: it becomes part of every object's address.
      nameError: () => {
        const name = objectName(doc).trim()
        return name ? labelNameError(name) : 'Required'
      },
      checks: () => podSecurityChecks(doc),
    }),
  )
  const { doc } = form

  const choice = reactive<PolicyChoice>({ deny: false, allowSameNamespace: false })
  const name = computed(() => objectName(doc).trim())

  // The frame's create: the boxes are locked while it runs.
  const binding = shallowRef<CreatePageBinding | null>(null)
  const locked = computed(() => binding.value?.busy() ?? false)

  function setDeny(on: boolean): void {
    choice.deny = on
    // The second box lives under the first.
    if (!on) choice.allowSameNamespace = false
  }

  // ─── may the policies be created there ────────────────────────────────────
  const policyAccess = useAccessAnswer(
    clusterId, NETWORK_POLICIES, () => name.value, () => choice.deny && Boolean(name.value) && !labelNameError(name.value),
  )

  /** Why Create is blocked: the box is ticked and the policies would be refused. */
  const blockedReason = computed(() =>
    (choice.deny && policyAccess.answer.value.state === 'denied' ? policyDeniedText(name.value) : ''))

  // ─── Open in YAML ─────────────────────────────────────────────────────────
  // A Namespace is cluster-scoped: the namespace ref is never read.
  const reads = useObjectRead<true>(clusterId, form.namespace, () => true, () => true, { namespaced: false })
  let disposed = false
  onScopeDispose(() => { disposed = true })

  /** Why Open in YAML did not open, said at the box until the name or the box changes. */
  const yamlRefusal = ref('')
  watch([name, () => choice.deny], () => { yamlRefusal.value = '' })

  const setsLabels = () => {
    const labels = getAt(doc.object, ['metadata', 'labels'])
    return typeof labels === 'object' && labels !== null && Object.keys(labels).length > 0
  }

  /** The question before Open in YAML, about the namespace the policies (fixed at the click) are in. */
  async function confirmOpenInYaml(dependents: Dependents | null): Promise<boolean> {
    yamlRefusal.value = ''
    if (!dependents) return true
    const ns = dependents.objects[0].namespace
    if (!ns || labelNameError(ns)) {
      yamlRefusal.value = ns
        ? "Fix the namespace's name first: the policies are created in it."
        : 'Name the namespace first: the policies are created in it.'
      return false
    }
    const labelled = setsLabels()
    const entry = await reads.load('namespaces', ns, { fresh: true })
    // The page closed during the read: nothing to ask.
    if (disposed) return false
    const check: NamespaceCheck = entry?.status === 'missing' ? 'missing' : entry?.status === 'ready' ? 'exists' : 'unknown'
    const asked = openInYamlQuestion(check, ns, labelled)
    if (!asked) return true
    const answer = await dialogs.confirm({
      title: asked.title,
      message: asked.message,
      resourceNames: dependents.objects.map(dep => `${dep.kind} ${dep.name}`),
      confirmLabel: 'Open in YAML',
      warning: true,
    })
    return answer === 'confirm'
  }

  return {
    ...form,
    choice,
    locked,
    setDeny,
    blockedReason,
    yamlRefusal,
    dependents: () => namespaceDependents(choice, name.value),
    dirty: () => choice.deny,
    onIdentityChange: policyAccess.recheck,
    confirmOpenInYaml,
    bindFlow: (next: CreatePageBinding) => { binding.value = next },
  }
}

export type NamespaceForm = ReturnType<typeof useNamespaceForm>
