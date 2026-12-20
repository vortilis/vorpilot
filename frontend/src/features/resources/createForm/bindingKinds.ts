/**
 * bindingKinds.ts — the RoleBinding and ClusterRoleBinding create page's
 * rules over the form's object: the new object, the role it binds (roleRef),
 * its subjects and their kinds, the checks before any call
 * (ValidateRoleBinding, ValidateClusterRoleBinding), what the subjects and
 * the bound role's rules say, the binding's name, and where a server error
 * lands. Pure.
 *
 * roleRef: a RoleBinding binds a Role of its namespace or a ClusterRole (then
 * only in its namespace); a ClusterRoleBinding only a ClusterRole. It cannot
 * be changed after the binding is created. Its apiGroup is written although
 * the server would default it, so the YAML says what is sent.
 *
 * Subjects: a ServiceAccount names its namespace (required in a
 * ClusterRoleBinding; in a RoleBinding an empty one means the binding's own —
 * the form writes it anyway, so the YAML is plain) and is a DNS subdomain; a
 * User or a Group is any name, with the rbac apiGroup written. An empty list
 * is taken by the server: the binding grants nothing then. A switch of kind
 * removes the other kind's fields, the element itself stays (its id keeps the
 * row's state).
 *
 * The groups and users every request carries (system:authenticated,
 * system:unauthenticated, system:anonymous, system:serviceaccounts[:ns])
 * widen who holds the role: they are risks of the third severity group, and
 * the two that need no sign-in at all ask the user to say they understand.
 */
import { getAt, type Path } from './objectPath'
import { removeField, writeValue, type FormDoc } from './formDoc'
import { pushTargets } from './fieldPatterns'
import { derivedName, subdomainNameError } from './objectNames'
import { rbacNameError } from './rbacNames'
import {
  isUrlRule, namespaceGrants, namespaceScope, notGrantedText, rulesOf, type PolicyRule, type Served,
} from './rbacRules'
import { ruleRisks, type Risk } from './rbacRisks'
import type { DocTarget } from '../composables/useCreateDoc'

export type BindingKindName = 'RoleBinding' | 'ClusterRoleBinding'
export type RoleRefKind = 'Role' | 'ClusterRole'
export type SubjectKind = 'ServiceAccount' | 'User' | 'Group'

const RBAC_GROUP = 'rbac.authorization.k8s.io'
export const ROLE_REF_PATH: Path = ['roleRef']
export const SUBJECTS_PATH: Path = ['subjects']
export const subjectPath = (index: number): Path => ['subjects', index]
/** The "I understand" checkbox's error: a key outside the object, so no field edit clears it. */
export const UNDERSTAND_KEY = 'ui.understand'

export const ROLE_REF_KINDS: readonly { value: RoleRefKind; label: string }[] = [
  { value: 'Role', label: 'Role' },
  { value: 'ClusterRole', label: 'ClusterRole' },
]
export const SUBJECT_KINDS: readonly { value: SubjectKind; label: string }[] = [
  { value: 'ServiceAccount', label: 'ServiceAccount' },
  { value: 'User', label: 'User' },
  { value: 'Group', label: 'Group' },
]

type Obj = Record<string, unknown>

function obj(value: unknown): Obj {
  return typeof value === 'object' && value !== null && !Array.isArray(value) ? value as Obj : {}
}

/** A ServiceAccount subject in a namespace (empty: chosen later). */
export function serviceAccountSubject(namespace: string): Obj {
  return namespace ? { kind: 'ServiceAccount', namespace } : { kind: 'ServiceAccount' }
}

/**
 * A new binding: a ClusterRole to bind (a RoleBinding most often grants a
 * built-in one in its namespace) and one ServiceAccount subject. A
 * ClusterRoleBinding takes no namespace, its subject the page's ?ns= if any.
 */
export function initialBinding(kind: BindingKindName, namespace: string): Obj {
  return {
    apiVersion: `${RBAC_GROUP}/v1`, kind,
    metadata: kind === 'RoleBinding' && namespace ? { namespace } : {},
    roleRef: { apiGroup: RBAC_GROUP, kind: 'ClusterRole' },
    subjects: [serviceAccountSubject(namespace)],
  }
}

// ─── roleRef ────────────────────────────────────────────────────────────────

export interface RoleRef {
  kind: RoleRefKind
  name: string
}

export function roleRefOf(object: Obj): RoleRef {
  const ref = obj(getAt(object, ROLE_REF_PATH))
  return { kind: ref.kind === 'Role' ? 'Role' : 'ClusterRole', name: typeof ref.name === 'string' ? ref.name.trim() : '' }
}

/** Chooses the kind of role: the name goes (a Role and a ClusterRole are not the same object). */
export function setRoleRefKind(doc: FormDoc, kind: RoleRefKind): void {
  writeValue(doc, [...ROLE_REF_PATH, 'kind'], kind)
  removeField(doc, [...ROLE_REF_PATH, 'name'])
}

/** A binding named after its role ("system:" dropped): "view-binding". */
export function bindingName(roleName: string): string {
  return derivedName(roleName.replace(/^system:/, ''), 'binding')
}

// ─── subjects ───────────────────────────────────────────────────────────────

export interface Subject {
  kind: SubjectKind
  name: string
  namespace: string
}

export function subjectsOf(object: Obj): Subject[] {
  const list = getAt(object, SUBJECTS_PATH)
  if (!Array.isArray(list)) return []
  return list.map(raw => {
    const s = obj(raw)
    const kind = s.kind === 'User' || s.kind === 'Group' ? s.kind : 'ServiceAccount'
    return {
      kind, name: typeof s.name === 'string' ? s.name.trim() : '', namespace: typeof s.namespace === 'string' ? s.namespace.trim() : '',
    }
  })
}

/** Switches a subject's kind; the other kind's fields go, the element stays. */
export function setSubjectKind(doc: FormDoc, index: number, kind: SubjectKind, namespace: string): void {
  const at = subjectPath(index)
  for (const field of ['name', 'namespace', 'apiGroup']) removeField(doc, [...at, field])
  writeValue(doc, [...at, 'kind'], kind)
  if (kind === 'ServiceAccount') {
    if (namespace) writeValue(doc, [...at, 'namespace'], namespace)
  } else {
    writeValue(doc, [...at, 'apiGroup'], RBAC_GROUP)
  }
}

/** A subject anyone can be, signed in or not. */
export function isAnonymousSubject(subject: Subject): boolean {
  return (subject.kind === 'Group' && subject.name === 'system:unauthenticated')
    || (subject.kind === 'User' && subject.name === 'system:anonymous')
}

/** What a subject widens: who holds the role through it, as a risk (group 3). */
export function subjectRisk(subject: Subject): Risk | null {
  if (isAnonymousSubject(subject)) return { severity: 3, text: 'Anyone who can reach the API server' }
  if (subject.kind !== 'Group') return null
  if (subject.name === 'system:authenticated') return { severity: 3, text: 'Everyone who can sign in, every ServiceAccount included' }
  if (subject.name === 'system:serviceaccounts') return { severity: 3, text: 'Every ServiceAccount, so every pod' }
  const ns = /^system:serviceaccounts:(.+)$/.exec(subject.name)
  return ns ? { severity: 3, text: `Every ServiceAccount of ${ns[1]}, so every pod there` } : null
}

/** A row's note: a ServiceAccount of another namespace gets the permissions in the binding's. */
export function subjectNote(subject: Subject, kind: BindingKindName, bindingNamespace: string): string | null {
  if (kind !== 'RoleBinding' || subject.kind !== 'ServiceAccount' || !subject.name || !subject.namespace) return null
  if (!bindingNamespace || subject.namespace === bindingNamespace) return null
  return `${subject.namespace}/${subject.name} gets these permissions in ${bindingNamespace}`
}

// ─── checks and targets ─────────────────────────────────────────────────────

/** The checks before any call, by field path (ValidateRoleBinding, ValidateClusterRoleBinding). */
export function bindingChecks(doc: FormDoc, kind: BindingKindName): Record<string, string> {
  const errors: Record<string, string> = {}
  // The kind is not checked here: the page offers a ClusterRoleBinding only a ClusterRole.
  const ref = roleRefOf(doc.object)
  const nameError = ref.name ? rbacNameError(ref.name) : 'Required'
  if (nameError) errors['roleRef.name'] = nameError
  subjectsOf(doc.object).forEach((subject, index) => {
    const at = `subjects[${index}]`
    if (!subject.name) errors[`${at}.name`] = 'Required'
    else if (subject.kind === 'ServiceAccount') {
      const bad = subdomainNameError(subject.name)
      if (bad) errors[`${at}.name`] = bad
    }
    if (subject.kind === 'ServiceAccount' && kind === 'ClusterRoleBinding' && !subject.namespace) errors[`${at}.namespace`] = 'Required'
  })
  return errors
}

// Only what a field shows: a cause on a kind or an apiGroup lands on roleRef
// or on the subject's row, named there ("apiGroup: …"), not on a key nothing shows.
const BINDING_FIELDS = ['', 'name']
const SUBJECT_FIELDS = ['', '*', '*.name', '*.namespace']

/** Every field the page draws: the role and the subjects. */
export function bindingTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, ROLE_REF_PATH, BINDING_FIELDS, tab)
  pushTargets(out, object, SUBJECTS_PATH, SUBJECT_FIELDS, tab)
  return out
}

// ─── the bound role ─────────────────────────────────────────────────────────

/** A role as the page reads it: its rules, and whether a controller aggregates them. */
export interface RoleFacts {
  rules: PolicyRule[]
  aggregated: boolean
}

export function roleFacts(object: Obj): RoleFacts {
  return {
    rules: rulesOf(object),
    aggregated: object.aggregationRule !== undefined && object.aggregationRule !== null,
  }
}

const FULL_CONTROL = 'Full control of these resources'

/** Every verb on every resource of every group: cluster-admin's own rule. */
function isEverything(rule: PolicyRule): boolean {
  return rule.verbs.includes('*') && rule.resources.includes('*') && rule.apiGroups.includes('*')
}

/**
 * What binding the role grants, as risks: in a RoleBinding only what its
 * namespace gets, and a rule of everything (cluster-admin) named as full
 * control of the namespace; an aggregated role grows later.
 */
export function boundRoleRisks(facts: RoleFacts, kind: BindingKindName, served: Served): Risk[] {
  const rules = kind === 'RoleBinding' ? facts.rules.flatMap(rule => namespaceGrants(rule, served)) : facts.rules
  const everything = kind === 'RoleBinding' && rules.some(isEverything)
  const risks = ruleRisks(rules).map(risk => (everything && risk.text === FULL_CONTROL
    ? { ...risk, text: 'Full control of this namespace, its permissions included' }
    : risk))
  if (facts.aggregated) risks.push({ severity: 3, text: 'Grows when other ClusterRoles join it' })
  return risks
}

/** What a RoleBinding to a ClusterRole does not grant: cluster-wide parts and non-resource URLs. */
export function notGrantedInNamespace(facts: RoleFacts, served: Served): string[] {
  const out: string[] = []
  const urls = facts.rules.filter(isUrlRule).flatMap(rule => rule.nonResourceURLs)
  for (const rule of facts.rules) {
    for (const part of namespaceScope(rule, served).notGranted) {
      if (part.inHint) continue
      const text = notGrantedText(part, 'a RoleBinding')
      if (!out.includes(text)) out.push(text)
    }
  }
  if (urls.length > 0) out.push(`Non-resource URLs (${[...new Set(urls)].join(', ')}) are not granted by a RoleBinding`)
  return out
}

/** The unusual parts a RoleBinding to a ClusterRole grants (the namespace itself, binding ClusterRoles in it). */
export function namespaceHints(facts: RoleFacts, served: Served): string[] {
  return [...new Set(facts.rules.flatMap(rule => namespaceScope(rule, served).hints))]
}
