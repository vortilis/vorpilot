/**
 * useRoleForm.ts — the state of the Role and ClusterRole create page: the
 * shared form state (useCreateDoc, no schema: every field is drawn here) with
 * the role's rules over it (roleKinds.ts), what the cluster serves for the
 * rule pickers (discovery, and the table of rbacRules.ts), the risks of the
 * form (rbacRisks.ts) and the server's RBAC refusals in plain text
 * (rbacRefusal.ts).
 *
 * A ClusterRole page reads the cluster's ClusterRoles once (labels,
 * aggregation selectors, whether they grant full control): which of them an
 * aggregated role selects now, label suggestions for its selectors, and
 * which aggregating roles this one's labels pour its rules into; a selector
 * that takes in a full-control role is a risk of its own. That read is
 * silent: without it the page says it cannot check. A Role's risks count
 * only what its namespace gets. A switch that would drop rules, selectors or
 * a rule's fields, or "*" under a preset, asks first.
 */
import { computed } from 'vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { objectName } from '../createForm/objectNames'
import { addElement, removeElement } from '../createForm/formDoc'
import { requiredRbacNameError, rbacNameWarning } from '../createForm/rbacNames'
import {
  ANY_SUBRESOURCES, KNOWN_RESOURCES, SPECIAL_VERBS, rulesOf, servedFrom, type Served,
} from '../createForm/rbacRules'
import {
  aggregationRisks, clusterRoleFacts, namesText, selectedRoles, type ClusterRoleFacts, type Risk,
} from '../createForm/rbacRisks'
import { roleRefusalText } from '../createForm/rbacRefusal'
import { isEmptySelector } from '../createForm/labelSelectors'
import {
  RULES_PATH, SELECTORS_PATH, applyPreset, hasRuleContent, initialRole, labelsOf, newRule, presetDropsAll, roleChecks,
  roleKeep, roleRuleRisks, roleTargets, roleVariantOf, ruleKindDropsInput, selectorsOf, setRoleVariant, setRuleKind,
  VERB_PRESETS, type RoleKindName, type RoleVariant, type RuleKind, type VerbPreset,
} from '../createForm/roleKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useOneTimeList } from './useOneTimeList'
import type { ChipOption } from '../createForm/chipOption'

type Tab = 'main'

/** ClusterRoles read at most: enough for any cluster's aggregation, cut and said beyond. */
export const MAX_CLUSTER_ROLES = 200

export function useRoleForm(options: PageFormOptions) {
  const { clusterId } = options
  const kind = options.target.kind as RoleKindName
  const dialogs = useActionDialogsStore()
  const discovery = useDiscoveryStore()

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialRole(kind, options.namespace), withSchema: false },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...roleTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredRbacNameError(doc),
      checks: () => roleChecks(doc, kind),
      keep: path => roleKeep(path),
      refusal: general => general.map(message => roleRefusalText(message)),
    }),
  )
  const { doc } = form

  // ─── what the cluster serves ──────────────────────────────────────────────
  const served: Served = servedFrom(() => discovery.resources)

  /** The API groups discovery knows, core first, and "*". */
  const groupOptions = computed<ChipOption[]>(() => {
    const groups = new Set<string>()
    for (const resource of discovery.resources.values()) groups.add(resource.group)
    const named = [...groups].filter(group => group !== '').sort((a, b) => a.localeCompare(b))
    return [{ value: '' }, ...named.map(value => ({ value })), { value: '*', note: 'every group' }]
  })

  /**
   * The resources of the chosen groups ("*": all), with the known
   * subresources of those groups and the wildcards. In a Role the namespaced
   * ones come first: a cluster-scoped one is marked, a Role cannot grant it.
   */
  function resourceOptions(groups: readonly string[]): ChipOption[] {
    const every = groups.includes('*')
    const namespacedBy = new Map<string, boolean>()
    const note = (name: string, namespaced: boolean) => namespacedBy.set(name, (namespacedBy.get(name) ?? false) || namespaced)
    for (const resource of discovery.resources.values()) {
      if (every || groups.includes(resource.group)) note(resource.name, resource.namespaced)
    }
    for (const known of KNOWN_RESOURCES) {
      if (every || groups.includes(known.group)) note(known.offered ?? known.resource, known.namespaced)
    }
    const role = kind === 'Role'
    const named = [...namespacedBy].sort(([a, an], [b, bn]) => (role ? Number(bn) - Number(an) : 0) || a.localeCompare(b))
    return [
      { value: '*', note: 'every resource' },
      ...ANY_SUBRESOURCES.map(value => ({ value })),
      ...named.map(([value, namespaced]) => ({ value, note: namespaced ? undefined : 'cluster-wide' })),
    ]
  }

  const otherVerbOptions: ChipOption[] = SPECIAL_VERBS.map(value => ({ value }))

  // ─── the cluster's ClusterRoles (a ClusterRole page only) ─────────────────
  const clusterRoles = kind === 'ClusterRole'
    ? useOneTimeList<ClusterRoleFacts>(
      clusterId, form.namespace,
      { resourceType: 'rbac.authorization.k8s.io.clusterroles', namespaced: false, pageSize: 100, max: MAX_CLUSTER_ROLES, eager: true },
      clusterRoleFacts,
    )
    : null

  /** The roles read; null when they could not be; [] while they are being read (nothing said yet). */
  const rolesRead = computed<readonly ClusterRoleFacts[] | null>(() => {
    const status = clusterRoles?.status.value
    if (status === 'denied' || status === 'failed') return null
    return status === 'ready' ? clusterRoles!.items.value : []
  })

  /** Label key → value → how many ClusterRoles carry it: suggestions in the aggregation selectors. */
  const labelSuggestions = computed(() => {
    const out = new Map<string, Map<string, number>>()
    for (const role of rolesRead.value ?? []) {
      for (const [key, value] of Object.entries(role.labels)) {
        const values = out.get(key) ?? new Map<string, number>()
        values.set(value, (values.get(value) ?? 0) + 1)
        out.set(key, values)
      }
    }
    return out
  })

  // ─── variant, rules, selectors ────────────────────────────────────────────
  const variant = computed(() => (kind === 'ClusterRole' ? roleVariantOf(doc) : 'own'))

  async function chooseVariant(next: RoleVariant): Promise<void> {
    if (next === variant.value) return
    const losing = next === 'aggregated' ? hasRuleContent(doc) : selectorsOf(doc.object).length > 0
    if (losing) {
      const answer = await dialogs.confirm({
        title: next === 'aggregated' ? 'Remove the rules?' : 'Remove the selectors?',
        message: next === 'aggregated'
          ? 'An aggregated ClusterRole gets its rules from the ClusterRoles it selects.'
          : 'A ClusterRole with its own rules selects no other ClusterRoles.',
        resourceNames: [next === 'aggregated' ? 'Rules' : 'Selectors'],
        confirmLabel: 'Remove',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    setRoleVariant(doc, next)
  }

  /** A preset; asks before it takes "*" away. */
  async function choosePreset(index: number, preset: VerbPreset): Promise<void> {
    if (presetDropsAll(doc, index, preset)) {
      const verbs = VERB_PRESETS.find(p => p.value === preset)!.verbs.join(', ')
      const answer = await dialogs.confirm({
        title: `Replace all verbs with ${verbs}?`,
        message: 'The rule grants every verb now.',
        resourceNames: ['*'],
        confirmLabel: 'Replace',
      })
      if (answer !== 'confirm') return
    }
    applyPreset(doc, index, preset)
  }

  /** A rule's kind; asks before it drops what was entered. */
  async function chooseRuleKind(index: number, next: RuleKind): Promise<void> {
    if (ruleKindDropsInput(doc, index, next)) {
      const answer = await dialogs.confirm({
        title: next === 'urls' ? 'Remove the groups and resources?' : 'Remove the non-resource URLs?',
        message: next === 'urls'
          ? 'A rule about non-resource URLs names no API groups, resources or resource names.'
          : 'A rule about resources names no non-resource URLs.',
        resourceNames: [`Rule ${index + 1}`],
        confirmLabel: 'Remove',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    setRuleKind(doc, index, next)
  }

  const addRule = () => addElement(doc, RULES_PATH, newRule())
  const removeRule = (index: number) => removeElement(doc, RULES_PATH, index)
  const addSelector = () => addElement(doc, SELECTORS_PATH, {})
  const removeSelector = (index: number) => removeElement(doc, SELECTORS_PATH, index, { keepEmpty: true })

  /** "Selects 3 ClusterRoles now: a, b (full control), c"; null until the roles are read, or when they cannot be. */
  const selectsNow = computed(() => {
    const status = clusterRoles?.status.value
    if (variant.value !== 'aggregated' || status !== 'ready') return null
    const selected = selectedRoles(selectorsOf(doc.object), clusterRoles!.items.value, objectName(doc))
    if (selected.length === 0) return clusterRoles!.truncated.value ? null : 'Selects no ClusterRoles now.'
    const count = `${clusterRoles!.truncated.value ? 'at least ' : ''}${selected.length} ${selected.length === 1 ? 'ClusterRole' : 'ClusterRoles'}`
    const names = selected.map(role => (role.fullControl ? `${role.name} (full control)` : role.name))
    return `Selects ${count} now: ${namesText(names)}.`
  })

  // ─── risks ────────────────────────────────────────────────────────────────
  /** The ClusterRoles with full control an aggregated role selects now. */
  const collectsFullControl = computed(() => {
    if (variant.value !== 'aggregated' || clusterRoles?.status.value !== 'ready') return []
    return selectedRoles(selectorsOf(doc.object), clusterRoles.items.value, objectName(doc))
      .filter(role => role.fullControl).map(role => role.name)
  })

  const risks = computed<Risk[]>(() => {
    const rules = variant.value === 'own' ? rulesOf(doc.object) : null
    const out = rules ? roleRuleRisks(rules, kind, served) : []
    if (kind !== 'ClusterRole') return out
    // An empty selector already says "every ClusterRole, cluster-admin included".
    if (collectsFullControl.value.length > 0 && !selectorsOf(doc.object).some(isEmptySelector)) {
      out.push({ severity: 1, text: `Collects full control from: ${namesText(collectsFullControl.value)}` })
    }
    return [...out, ...aggregationRisks({
      labels: labelsOf(doc.object), name: objectName(doc), rules,
      selectors: variant.value === 'aggregated' ? selectorsOf(doc.object) : null,
      roles: rolesRead.value, truncated: clusterRoles?.truncated.value ?? false,
    })]
  })

  const nameWarning = computed(() => rbacNameWarning(objectName(doc)))

  return {
    ...form, kind, served, groupOptions, resourceOptions, otherVerbOptions, labelSuggestions, variant, chooseVariant,
    chooseRuleKind, choosePreset, addRule, removeRule, addSelector, removeSelector, selectsNow, risks, nameWarning,
  }
}

export type RoleForm = ReturnType<typeof useRoleForm>
