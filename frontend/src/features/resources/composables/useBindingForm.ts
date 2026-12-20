/**
 * useBindingForm.ts — the state of the RoleBinding and ClusterRoleBinding
 * create page: the shared form state (useCreateDoc, no schema: every field is
 * drawn here) with the binding's rules over it (bindingKinds.ts), the bound
 * role read and what it grants (rbacRisks.ts), the subjects, and the server's
 * RBAC refusals in plain text (rbacRefusal.ts).
 *
 * The role is read while it is named (useObjectRead.follow: a Role of the
 * binding's namespace, a ClusterRole without one; by group and resource,
 * since OpenShift serves "roles" in another group too). Not there is said
 * only when the server answers NotFound; a role that cannot be read is a risk
 * of its own, its permissions unchecked.
 *
 * The binding's name follows the role's until the user types another. A
 * ServiceAccount subject's namespace follows a RoleBinding's until the user
 * picks one for that row. User and Group names are suggested from the
 * cluster's bindings, read once when such a row first appears, silently.
 *
 * Subjects anyone can be (system:unauthenticated, system:anonymous) need the
 * "I understand" checkbox: a check of the kind, so Create, Cmd/Ctrl+Enter and
 * Preview all stop on it; Open in YAML does not. It is unticked, and its
 * error dropped, whenever the set of such subjects or the role changes (none
 * left included).
 */
import { computed, nextTick, ref, toRaw, watch } from 'vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { objectName } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { addElement, removeElement, writeValue } from '../createForm/formDoc'
import { requiredRbacNameError, rbacNameWarning } from '../createForm/rbacNames'
import { servedFrom, type Served } from '../createForm/rbacRules'
import { type Risk } from '../createForm/rbacRisks'
import { isRoleNotFound, roleRefusalText } from '../createForm/rbacRefusal'
import {
  SUBJECTS_PATH, UNDERSTAND_KEY, bindingChecks, bindingName, bindingTargets, boundRoleRisks,
  initialBinding, isAnonymousSubject, namespaceHints, notGrantedInNamespace, roleFacts, roleRefOf, serviceAccountSubject,
  setRoleRefKind, setSubjectKind, subjectPath, subjectRisk, subjectsOf, type BindingKindName, type RoleFacts,
  type RoleRefKind, type SubjectKind,
} from '../createForm/bindingKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useObjectRead } from './useObjectRead'
import { useOneTimeList } from './useOneTimeList'
import { PICKERS, usePickerList } from './usePickerList'

type Tab = 'main'

const ROLES = 'rbac.authorization.k8s.io.roles'
const CLUSTER_ROLES = 'rbac.authorization.k8s.io.clusterroles'
/** Bindings read at most for the name suggestions. */
const MAX_BINDINGS = 200
/** The element id of the "I understand" checkbox's block, to bring it into view. */
export const UNDERSTAND_ID = 'binding-understand'

/** A User or Group a binding names. */
interface SubjectName {
  kind: 'User' | 'Group'
  name: string
}

function subjectNamesOf(item: Record<string, unknown>): SubjectName[] {
  const list = Array.isArray(item.subjects) ? item.subjects : []
  return list.flatMap(raw => {
    const s = (raw ?? {}) as { kind?: unknown; name?: unknown }
    return (s.kind === 'User' || s.kind === 'Group') && typeof s.name === 'string' && s.name ? [{ kind: s.kind, name: s.name }] : []
  })
}

export interface BindingFormOptions extends PageFormOptions {
  /** A ClusterRoleBinding's first ServiceAccount: the page's ?ns=, if any. */
  subjectNamespace: string
}

export function useBindingForm(options: BindingFormOptions) {
  const { clusterId } = options
  const kind = options.target.kind as BindingKindName
  const discovery = useDiscoveryStore()
  const served: Served = servedFrom(() => discovery.resources)
  const understood = ref(false)

  const startNamespace = kind === 'RoleBinding' ? options.namespace : options.subjectNamespace
  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialBinding(kind, startNamespace), withSchema: false },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...bindingTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredRbacNameError(doc),
      checks: () => {
        const errors = bindingChecks(doc, kind)
        if (anonymous.value && !understood.value) errors[UNDERSTAND_KEY] = 'Tick this to create a binding anyone can use'
        return errors
      },
      refusal: (general, errors) => general.filter(message => {
        if (!isRoleNotFound(message, roleRefOf(doc.object).name)) return true
        errors['roleRef.name'] = 'This role is not here'
        return false
      }).map(message => roleRefusalText(message, true)),
    }),
  )
  const { doc } = form

  // ─── the role ─────────────────────────────────────────────────────────────
  const role = computed(() => roleRefOf(doc.object))
  const pickers = {
    Role: usePickerList(clusterId, form.namespace, PICKERS.roles),
    ClusterRole: usePickerList(clusterId, form.namespace, PICKERS.clusterRoles),
  }
  const roleReads = useObjectRead<RoleFacts | null>(clusterId, form.namespace, (_, object) => roleFacts(object), () => null)
  const clusterRoleReads = useObjectRead<RoleFacts | null>(
    clusterId, form.namespace, (_, object) => roleFacts(object), () => null, { namespaced: false },
  )
  roleReads.follow(() => (role.value.kind === 'Role' && role.value.name ? [{ resourceType: ROLES, name: role.value.name }] : []))
  clusterRoleReads.follow(() => (role.value.kind === 'ClusterRole' && role.value.name
    ? [{ resourceType: CLUSTER_ROLES, name: role.value.name }] : []))
  const roleEntry = computed(() => {
    const { kind: refKind, name } = role.value
    if (!name) return undefined
    return refKind === 'Role' ? roleReads.entry(ROLES, name) : clusterRoleReads.entry(CLUSTER_ROLES, name)
  })
  const facts = computed(() => (roleEntry.value?.status === 'ready' ? roleEntry.value.value : null))
  const roleUnread = computed(() => roleEntry.value?.status === 'denied' || roleEntry.value?.status === 'failed')

  function chooseRoleKind(next: RoleRefKind): void {
    if (next !== role.value.kind) setRoleRefKind(doc, next)
  }

  /** What is said under the role: where it applies, what it does not grant here, that it is not there. */
  const roleNotes = computed(() => {
    const hints: string[] = []
    const warnings: string[] = []
    if (roleEntry.value?.status === 'missing') {
      warnings.push('This role is not here: the server refuses the binding unless you may bind it.')
    }
    if (roleUnread.value) hints.push("Can't read this role: its permissions are not checked.")
    const known = facts.value
    if (known && kind === 'RoleBinding' && role.value.kind === 'ClusterRole') {
      hints.push('Grants these permissions in this namespace only.', ...namespaceHints(known, served))
      warnings.push(...notGrantedInNamespace(known, served))
    }
    return { hints, warnings }
  })

  // The name follows the role's until the user types another.
  let followed = ''
  watch(() => role.value.name, name => {
    const current = objectName(doc).trim()
    if (current && current !== followed) return
    const next = name ? bindingName(name) : ''
    writeValue(doc, ['metadata', 'name'], next || undefined)
    followed = next
  })

  // ─── subjects ─────────────────────────────────────────────────────────────
  const subjects = computed(() => subjectsOf(doc.object))
  const anonymous = computed(() => subjects.value.some(isAnonymousSubject))

  /** The namespace a new ServiceAccount subject starts in. */
  const subjectDefaultNamespace = () => (kind === 'RoleBinding' ? form.namespace.value : options.subjectNamespace)

  /** Subjects whose namespace the user picked: they no longer follow the binding's. */
  const pickedNamespace = new WeakSet<object>()
  function subjectAt(index: number): object | null {
    const element = getAt(doc.object, subjectPath(index))
    return typeof element === 'object' && element !== null ? toRaw(element) : null
  }
  function markNamespacePicked(index: number): void {
    const element = subjectAt(index)
    if (element) pickedNamespace.add(element)
  }
  if (kind === 'RoleBinding') {
    watch(form.namespace, (next, previous) => {
      subjects.value.forEach((subject, index) => {
        const element = subjectAt(index)
        if (subject.kind !== 'ServiceAccount' || !element || pickedNamespace.has(element)) return
        if (subject.namespace === previous || !subject.namespace) writeValue(doc, [...subjectPath(index), 'namespace'], next || undefined)
      })
    })
  }

  /** A copy without the ServiceAccount namespaces that follow the binding's: a sidebar switch is not an entry. */
  function dropFollowed(copy: Record<string, unknown>): void {
    if (kind !== 'RoleBinding' || !Array.isArray(copy.subjects)) return
    copy.subjects.forEach((raw, index) => {
      const element = subjectAt(index)
      const subject = raw as Record<string, unknown>
      if (subject?.kind === 'ServiceAccount' && element && !pickedNamespace.has(element)) delete subject.namespace
    })
  }

  function addSubject(): void {
    addElement(doc, SUBJECTS_PATH, serviceAccountSubject(subjectDefaultNamespace()))
  }
  const removeSubject = (index: number) => removeElement(doc, SUBJECTS_PATH, index)
  function chooseSubjectKind(index: number, next: SubjectKind): void {
    if (subjects.value[index]?.kind === next) return
    // The row starts over: back in the binding's namespace, following it again.
    const element = subjectAt(index)
    if (element) pickedNamespace.delete(element)
    setSubjectKind(doc, index, next, subjectDefaultNamespace())
  }

  // User and Group names the cluster's bindings use, read when such a row first appears.
  const listSpec = { pageSize: 100, max: MAX_BINDINGS }
  const clusterBindings = useOneTimeList<SubjectName[]>(
    clusterId, form.namespace, { resourceType: 'rbac.authorization.k8s.io.clusterrolebindings', namespaced: false, ...listSpec },
    subjectNamesOf,
  )
  const namespaceBindings = kind === 'RoleBinding'
    ? useOneTimeList<SubjectName[]>(
      clusterId, form.namespace, { resourceType: 'rbac.authorization.k8s.io.rolebindings', namespaced: true, ...listSpec },
      subjectNamesOf,
    )
    : null
  const wantsNames = computed(() => subjects.value.some(subject => subject.kind !== 'ServiceAccount'))
  // Again after a drop (namespace, identity): the lists go back to idle. The
  // namespace itself too: without one the namespace's list stays idle, and
  // nothing else changes when one is set.
  watch([wantsNames, clusterBindings.status, () => namespaceBindings?.status.value, form.namespace], ([wanted]) => {
    if (!wanted) return
    clusterBindings.open()
    namespaceBindings?.open()
  }, { immediate: true })

  /** Names of one kind the bindings use; those not starting with "system:" first. */
  function nameSuggestions(subjectKind: 'User' | 'Group'): string[] {
    const names = new Set<string>()
    for (const list of [clusterBindings.items.value, namespaceBindings?.items.value ?? []]) {
      for (const found of list.flat()) if (found.kind === subjectKind) names.add(found.name)
    }
    const system = (name: string) => (name.startsWith('system:') ? 1 : 0)
    return [...names].sort((a, b) => system(a) - system(b) || a.localeCompare(b))
  }

  // ─── "I understand" ───────────────────────────────────────────────────────
  function setUnderstood(next: boolean): void {
    understood.value = next
    if (next) delete doc.errors[UNDERSTAND_KEY]
  }
  /** The subjects anyone can be: what the tick was given for (another row removed does not change it). */
  const anonymousSet = computed(() => subjects.value.filter(isAnonymousSubject)
    .map(subject => `${subject.kind}:${subject.name}`).sort().join('\n'))
  // Any change of that set, or of the role ("these permissions"), asks again;
  // none left drops the checkbox and its error.
  watch([anonymousSet, () => `${role.value.kind}/${role.value.name}`], () => {
    understood.value = false
    delete doc.errors[UNDERSTAND_KEY]
  })

  /**
   * After failed checks: the checkbox is far from the field it is about, so
   * when it is the only error it is brought into view (other errors sit above
   * it, nearer the top).
   */
  function showFirstError(): void {
    if (!doc.errors[UNDERSTAND_KEY] || Object.keys(doc.errors).length > 1) return
    void nextTick(() => document.getElementById(UNDERSTAND_ID)?.scrollIntoView({ block: 'center' }))
  }

  // ─── risks ────────────────────────────────────────────────────────────────
  const risks = computed<Risk[]>(() => {
    const out: Risk[] = facts.value ? boundRoleRisks(facts.value, kind, served) : []
    if (roleUnread.value) out.push({ severity: 1, text: "Can't read this role: its permissions are not checked" })
    for (const subject of subjects.value) {
      const risk = subjectRisk(subject)
      if (risk) out.push(risk)
    }
    return out
  })

  const nameWarning = computed(() => rbacNameWarning(objectName(doc)))
  const noSubjects = computed(() => subjects.value.length === 0)

  return {
    ...form, kind, role, pickers, facts, roleNotes, chooseRoleKind, subjects, anonymous, understood,
    setUnderstood, showFirstError, dropFollowed, addSubject, removeSubject, chooseSubjectKind, markNamespacePicked, nameSuggestions,
    risks, nameWarning, noSubjects,
  }
}

export type BindingForm = ReturnType<typeof useBindingForm>
