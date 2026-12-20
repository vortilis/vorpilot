/**
 * roleKinds.ts — the Role and ClusterRole create page's rules over the form's
 * object: the new object, a rule's kind (resources or non-resource URLs) and
 * a ClusterRole's variant (its own rules or aggregated from other
 * ClusterRoles), the verbs' presets, the "Also grant to view / edit / admin"
 * labels, the checks before any call (ValidatePolicyRule,
 * ValidateClusterRole), the notes under a rule, and where a server error
 * lands. Pure.
 *
 * What is chosen is read from the object; a rule switched to URLs before any
 * is typed is read from its shown mark. A switch removes the fields of the
 * other choice. Non-resource URLs belong to a ClusterRole only: the server
 * refuses them in a Role. An aggregated ClusterRole holds no rules of its
 * own (the controller writes them), and its empty selector stays in the
 * object: {} selects every ClusterRole.
 *
 * The labels are written through the Labels field's rows (readRows,
 * writeRows), so its draft and the object never disagree whichever is
 * edited first.
 */
import { getAt, type Path } from './objectPath'
import {
  hideField, isShown, nextRowId, readRows, removeField, showField, writeRows, writeValue, type FormDoc,
} from './formDoc'
import { pushTargets, prefixed } from './fieldPatterns'
import { SELECTOR_FIELDS, selectorErrors } from './labelSelectors'
import {
  STANDARD_VERBS, URL_VERBS, isUrlRule, literalWarnings, namespaceGrants, namespaceScope, notGrantedText,
  resourceNameNotes, ruleOf, unservedWarnings, urlWarnings, verbWarnings, type PolicyRule, type Served,
} from './rbacRules'
import { aggregateLabel, ruleRisks, type BuiltInAggregator, type Risk } from './rbacRisks'
import type { DocTarget } from '../composables/useCreateDoc'

export type RoleKindName = 'Role' | 'ClusterRole'
export type RuleKind = 'resources' | 'urls'
export type RoleVariant = 'own' | 'aggregated'

export const RULE_KINDS: readonly { value: RuleKind; label: string }[] = [
  { value: 'resources', label: 'Resources' },
  { value: 'urls', label: 'Non-resource URLs' },
]
export const ROLE_VARIANTS: readonly { value: RoleVariant; label: string }[] = [
  { value: 'own', label: 'Own rules' },
  { value: 'aggregated', label: 'Aggregated from other ClusterRoles' },
]

export const RULES_PATH: Path = ['rules']
export const AGGREGATION_PATH: Path = ['aggregationRule']
export const SELECTORS_PATH: Path = ['aggregationRule', 'clusterRoleSelectors']
export const LABELS_PATH: Path = ['metadata', 'labels']
export const rulePath = (index: number): Path => ['rules', index]

type Obj = Record<string, unknown>

/** A new rule: about resources of the core group. */
export function newRule(): Obj {
  return { apiGroups: [''] }
}

/** A new role with one rule; a ClusterRole never takes a namespace (a table's ?ns= included). */
export function initialRole(kind: RoleKindName, namespace: string): Obj {
  return {
    apiVersion: 'rbac.authorization.k8s.io/v1', kind,
    metadata: kind === 'Role' && namespace ? { namespace } : {},
    rules: [newRule()],
  }
}

// ─── a rule's kind ──────────────────────────────────────────────────────────

export function ruleKindOf(doc: FormDoc, index: number): RuleKind {
  const at = rulePath(index)
  if (getAt(doc.object, [...at, 'nonResourceURLs']) !== undefined) return 'urls'
  return isShown(doc, [...at, 'nonResourceURLs']) ? 'urls' : 'resources'
}

/** The verbs a kind of rule offers as checkboxes. */
export function verbsOf(kind: RuleKind): readonly string[] {
  return kind === 'urls' ? URL_VERBS : STANDARD_VERBS
}

/** Whether switching a rule to kind would drop what was entered (the core group a new rule starts with does not count). */
export function ruleKindDropsInput(doc: FormDoc, index: number, kind: RuleKind): boolean {
  if (kind === ruleKindOf(doc, index)) return false
  const rule = ruleOf(getAt(doc.object, rulePath(index)))
  if (kind === 'resources') return rule.nonResourceURLs.length > 0
  const groupsTyped = rule.apiGroups.length > 1 || (rule.apiGroups.length === 1 && rule.apiGroups[0] !== '')
  return groupsTyped || rule.resources.length > 0 || rule.resourceNames.length > 0
}

/** Switches a rule's kind: the other kind's fields go, and its verbs the new kind does not know. */
export function setRuleKind(doc: FormDoc, index: number, kind: RuleKind): void {
  const at = rulePath(index)
  if (kind === 'urls') {
    for (const field of ['apiGroups', 'resources', 'resourceNames']) removeField(doc, [...at, field])
    showField(doc, [...at, 'nonResourceURLs'])
  } else {
    removeField(doc, [...at, 'nonResourceURLs'])
    hideField(doc, [...at, 'nonResourceURLs'])
    writeValue(doc, [...at, 'apiGroups'], [''])
  }
  const verbs = getAt(doc.object, [...at, 'verbs'])
  if (Array.isArray(verbs)) {
    const kept = verbs.filter(verb => verb === '*' || verbsOf(kind).includes(String(verb)))
    writeValue(doc, [...at, 'verbs'], kept.length > 0 ? kept : undefined)
  }
}

// ─── verbs ──────────────────────────────────────────────────────────────────

export type VerbPreset = 'read' | 'edit' | 'all'
export const VERB_PRESETS: readonly { value: VerbPreset; label: string; verbs: readonly string[] }[] = [
  { value: 'read', label: 'Read', verbs: ['get', 'list', 'watch'] },
  // As the built-in edit: deletecollection included.
  { value: 'edit', label: 'Edit', verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection'] },
  { value: 'all', label: 'All', verbs: ['*'] },
]

export function verbsAt(doc: FormDoc, index: number): string[] {
  return ruleOf(getAt(doc.object, rulePath(index))).verbs
}

function writeVerbs(doc: FormDoc, index: number, verbs: string[]): void {
  writeValue(doc, [...rulePath(index), 'verbs'], verbs.length > 0 ? verbs : undefined)
}

export function toggleVerb(doc: FormDoc, index: number, verb: string, on: boolean): void {
  const verbs = verbsAt(doc, index).filter(v => v !== verb)
  writeVerbs(doc, index, on ? [...verbs, verb] : verbs)
}

/**
 * A preset replaces the checkbox verbs ("*" among them); typed verbs (escalate,
 * bind…) stay, except under All, which covers them.
 */
export function applyPreset(doc: FormDoc, index: number, preset: VerbPreset): void {
  const chosen = VERB_PRESETS.find(p => p.value === preset)!.verbs
  if (preset === 'all') {
    writeVerbs(doc, index, ['*'])
    return
  }
  const typed = verbsAt(doc, index).filter(verb => verb !== '*' && !(STANDARD_VERBS as readonly string[]).includes(verb))
  writeVerbs(doc, index, [...chosen, ...typed])
}

/** Whether a preset would take away "*" (the page asks first). */
export function presetDropsAll(doc: FormDoc, index: number, preset: VerbPreset): boolean {
  return preset !== 'all' && verbsAt(doc, index).includes('*')
}

// ─── a ClusterRole's variant ────────────────────────────────────────────────

export function roleVariantOf(doc: FormDoc): RoleVariant {
  return getAt(doc.object, AGGREGATION_PATH) !== undefined ? 'aggregated' : 'own'
}

/** Whether the rules hold anything a switch to Aggregated would remove. */
export function hasRuleContent(doc: FormDoc): boolean {
  const rules = getAt(doc.object, RULES_PATH)
  return Array.isArray(rules) && rules.some(raw => {
    const rule = ruleOf(raw)
    return rule.verbs.length + rule.resources.length + rule.resourceNames.length + rule.nonResourceURLs.length > 0
  })
}

/** Switches a ClusterRole's variant: the rules or the aggregation go. */
export function setRoleVariant(doc: FormDoc, variant: RoleVariant): void {
  if (variant === 'aggregated') {
    removeField(doc, RULES_PATH)
    writeValue(doc, AGGREGATION_PATH, { clusterRoleSelectors: [] })
  } else {
    removeField(doc, AGGREGATION_PATH)
    writeValue(doc, RULES_PATH, [newRule()])
  }
}

export function selectorsOf(object: Obj): unknown[] {
  const list = getAt(object, SELECTORS_PATH)
  return Array.isArray(list) ? list : []
}

// ─── "Also grant to view / edit / admin" ────────────────────────────────────

/** The labels of the object, as strings. */
export function labelsOf(object: Obj): Record<string, string> {
  const labels = getAt(object, LABELS_PATH)
  const out: Record<string, string> = {}
  if (typeof labels === 'object' && labels !== null && !Array.isArray(labels)) {
    for (const [key, value] of Object.entries(labels)) out[key] = String(value ?? '')
  }
  return out
}

export function grantsTo(doc: FormDoc, role: BuiltInAggregator): boolean {
  return labelsOf(doc.object)[aggregateLabel(role)] === 'true'
}

/** Sets or takes away a built-in role's aggregation label, through the Labels rows. */
export function setGrantTo(doc: FormDoc, role: BuiltInAggregator, on: boolean): void {
  const key = aggregateLabel(role)
  const rows = readRows(doc, LABELS_PATH).filter(row => row.key.trim() !== key)
  writeRows(doc, LABELS_PATH, on ? [...rows, { id: nextRowId(), key, value: 'true' }] : rows)
}

// ─── checks and targets ─────────────────────────────────────────────────────

/** The checks before any call, by field path (ValidatePolicyRule, ValidateClusterRole). */
export function roleChecks(doc: FormDoc, kind: RoleKindName): Record<string, string> {
  const errors: Record<string, string> = {}
  if (kind === 'ClusterRole' && roleVariantOf(doc) === 'aggregated') {
    const selectors = selectorsOf(doc.object)
    if (selectors.length === 0) errors['aggregationRule.clusterRoleSelectors'] = 'Add at least one selector'
    selectors.forEach((selector, index) => Object.assign(errors, selectorErrors(selector, `aggregationRule.clusterRoleSelectors[${index}]`)))
    return errors
  }
  const rules = getAt(doc.object, RULES_PATH)
  if (!Array.isArray(rules)) return errors
  rules.forEach((raw, index) => {
    const rule = ruleOf(raw)
    const at = `rules[${index}]`
    if (rule.verbs.length === 0) errors[`${at}.verbs`] = 'Required'
    if (ruleKindOf(doc, index) === 'urls') {
      if (kind === 'Role') errors[`${at}.nonResourceURLs`] = 'Only a ClusterRole takes non-resource URLs'
      else if (rule.nonResourceURLs.length === 0) errors[`${at}.nonResourceURLs`] = 'Required'
      return
    }
    if (rule.apiGroups.length === 0) errors[`${at}.apiGroups`] = 'Required'
    if (rule.resources.length === 0) errors[`${at}.resources`] = 'Required'
  })
  return errors
}

const RULE_FIELDS = ['', '*', '*.verbs', '*.apiGroups', '*.resources', '*.resourceNames', '*.nonResourceURLs']
const AGGREGATION_FIELDS = ['', 'clusterRoleSelectors', ...prefixed('clusterRoleSelectors.*', SELECTOR_FIELDS)]

/** Every field the page draws: the rules and their fields, the aggregation and its selectors. */
export function roleTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, RULES_PATH, RULE_FIELDS, tab)
  pushTargets(out, object, AGGREGATION_PATH, AGGREGATION_FIELDS, tab)
  return out
}

/**
 * The aggregation stays even empty, so the YAML shows what the check asks
 * for; an empty selector stays as every list element does ({} selects every
 * ClusterRole).
 */
export function roleKeep(path: Path): boolean {
  const text = path.join('.')
  return text === 'aggregationRule' || text === 'aggregationRule.clusterRoleSelectors'
}

// ─── notes under a rule ─────────────────────────────────────────────────────

/** The risks of rules as the role grants them: in a Role only what its namespace gets. */
export function roleRuleRisks(rules: readonly PolicyRule[], roleKind: RoleKindName, served: Served): Risk[] {
  return ruleRisks(roleKind === 'Role' ? rules.flatMap(rule => namespaceGrants(rule, served)) : rules)
}

export interface RuleNotes {
  hints: string[]
  warnings: string[]
}

/** What the page says under a rule: what it grants unusually, and what will not work as it reads. */
export function ruleNotes(rule: PolicyRule, kind: RuleKind, roleKind: RoleKindName, served: Served): RuleNotes {
  if (kind === 'urls' || isUrlRule(rule)) return { hints: [], warnings: urlWarnings(rule) }
  const names = resourceNameNotes(rule)
  const notes: RuleNotes = {
    hints: names.hint ? [names.hint] : [],
    warnings: [...literalWarnings(rule), ...unservedWarnings(rule, served), ...verbWarnings(rule, served), ...names.warnings],
  }
  if (roleKind === 'Role') {
    const scope = namespaceScope(rule, served)
    notes.hints.push(...scope.hints)
    for (const part of scope.notGranted) if (!part.inHint) notes.warnings.push(notGrantedText(part, 'a Role'))
  }
  return notes
}
