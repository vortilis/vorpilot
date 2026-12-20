/**
 * RoleCreatePage.test.ts — the Role and ClusterRole create page mounted in a
 * router. A Role: a rule from chips (core preset, a resource picked, "core"
 * typed meaning ""), the Read preset, sent in its namespace; verbs required
 * before any call; a cluster-scoped resource warned; risks summed up above
 * Create, collapsed to one line per group and expanded by "+N"; a server
 * error on a rule's verbs; an escalation refusal in plain text. A
 * ClusterRole: opened with ?ns= yet sent without a namespace; a rule about
 * non-resource URLs; aggregated — no selector refused, an empty one kept,
 * warned and counted against the ClusterRoles read; "Also grant to view"
 * writing the label and naming the aggregating roles it joins. Both open
 * from a direct link.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive, type Component } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import type { ApiResource, ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  listResources: vi.fn(async (request: { resourceType: string }) => ({ items: lists[request.resourceType] ?? [] })),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }) }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => ({ isLive: true, getCluster: () => ({ version: 'v1.35.0' }) }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a', 'team-b'] }) }))
const confirm = vi.fn(async () => 'confirm')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))
// Menus open in portals; rows of buttons stand in for them.
vi.mock('@/components/ChoiceMenu.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, name: { type: String, required: true } },
      emits: ['update:modelValue'],
      setup: (props, { emit }) => () => render('div', { 'data-testid': `choice-${props.name}`, 'data-value': props.modelValue },
        (props.options as { value: string; label: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label))),
    }),
  }
})

const RBAC = 'rbac.authorization.k8s.io'
const api = (group: string, name: string, kind: string, namespaced: boolean): ApiResource =>
  ({ group, version: 'v1', kind, name, namespaced, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] })
const RESOURCES = [
  api('', 'pods', 'Pod', true), api('', 'secrets', 'Secret', true), api('', 'nodes', 'Node', false),
  api('apps', 'deployments', 'Deployment', true), api(RBAC, 'roles', 'Role', true), api(RBAC, 'clusterroles', 'ClusterRole', false),
]
const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  resources: new Map(RESOURCES.map(r => [r.group ? `${r.group}.${r.name}` : r.name, r])),
  getResource: (name: string) => RESOURCES.find(r => r.name === name || `${r.group}.${r.name}` === name) ?? null,
  resolveCreateKey: (name: string) => discovery.getResource(name),
})
vi.mock('@/stores/discoveryStore', async importOriginal => ({
  ...(await importOriginal<typeof import('@/stores/discoveryStore')>()),
  useDiscoveryStore: () => discovery,
}))

import RoleCreatePage from '../createPage/RoleCreatePage.vue'
import CreateView from '../../views/CreateView.vue'
import { parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function routed(component: Component, path: string): Promise<VueWrapper> {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/c/:cluster/create/:resourceType', component }, { path: '/:rest(.*)*', component: { render: () => null } }],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(path)
  await flushPromises()
  return wrapper
}

function open(kind: 'Role' | 'ClusterRole'): Promise<VueWrapper> {
  const resource = kind === 'Role' ? 'roles' : 'clusterroles'
  const Host = defineComponent({
    render: () => h(RoleCreatePage, {
      clusterId: 'prod', startNamespace: 'team-a',
      target: { group: RBAC, version: 'v1', kind, namespaced: kind === 'Role', resource },
    }),
  })
  return routed(Host, `/c/prod/create/${resource}?ns=team-a`)
}

const button = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const sent = () => parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string) as Record<string, unknown>
const body = () => new DOMWrapper(document.body)

async function typeName(wrapper: VueWrapper, name: string): Promise<void> {
  await wrapper.find('input[placeholder="my-app"]').setValue(name)
  await flushPromises()
}

/** Opens a chip field's search and picks an option, or takes the typed text. */
async function addChip(wrapper: VueWrapper, testId: string, value: string, typed = false): Promise<void> {
  await wrapper.find(`[data-testid="${testId}"] [data-testid="chip-add"]`).trigger('click')
  await flushPromises()
  if (typed) {
    await body().find('[cmdk-input], input[placeholder="Search or type…"]').setValue(value)
    await flushPromises()
    await body().find('[data-testid="search-select-typed"]').trigger('click')
  } else {
    const item = body().findAll('[role="option"]').find(option => option.find('.font-mono').text() === value)!
    await item.trigger('click')
  }
  await flushPromises()
  await wrapper.find(`[data-testid="${testId}"] [data-testid="chip-add"]`).trigger('click')
  await flushPromises()
}

const chips = (wrapper: VueWrapper, testId: string) => wrapper.findAll(`[data-testid="${testId}"] [data-testid="chip"]`).map(c => c.text())

async function create(wrapper: VueWrapper, answer: ApplyManifestResponse): Promise<void> {
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: `${RBAC}/v1`, kind, name: 'x', namespace: '', status: 'SUCCESS', action: 'CREATED' }],
})

function failed(kind: string, extra: Record<string, unknown>): ApplyManifestResponse {
  return {
    success: false, status: 'FAILED', message: '',
    results: [{ documentIndex: 0, apiVersion: `${RBAC}/v1`, kind, name: 'x', namespace: '', status: 'FAILED', ...extra }],
  }
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  scout.applyManifest.mockReset()
  confirm.mockClear()
  for (const key of Object.keys(lists)) delete lists[key]
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  vi.useRealTimers()
})

describe('RoleCreatePage — Role', () => {
  it('builds a rule from chips and a preset, and sends it in the namespace', async () => {
    const wrapper = await open('Role')
    await typeName(wrapper, 'pod-reader')
    expect(chips(wrapper, 'rule-groups')).toEqual(['core'])
    await addChip(wrapper, 'rule-resources', 'pods')
    await button(wrapper, 'Read').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="rule-summary"]').text()).toBe('get, list, watch on pods (core)')
    await create(wrapper, created('Role'))
    expect(sent()).toMatchObject({
      kind: 'Role', metadata: { name: 'pod-reader', namespace: 'team-a' },
      rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get', 'list', 'watch'] }],
    })
  })

  it('takes "Core" typed as the core group', async () => {
    const wrapper = await open('Role')
    await wrapper.find('[data-testid="rule-groups"] [aria-label="Remove core"]').trigger('click')
    await flushPromises()
    expect(chips(wrapper, 'rule-groups')).toEqual([])
    await addChip(wrapper, 'rule-groups', 'Core', true)
    expect(chips(wrapper, 'rule-groups')).toEqual(['core'])
    await addChip(wrapper, 'rule-resources', 'pods')
    await button(wrapper, 'Read').trigger('click')
    await typeName(wrapper, 'r')
    await create(wrapper, created('Role'))
    expect((sent().rules as object[])[0]).toMatchObject({ apiGroups: [''] })
  })

  it('keeps the chip search open and focused after a pick, for the next value', async () => {
    const wrapper = await open('Role')
    await wrapper.find('[data-testid="rule-resources"] [data-testid="chip-add"]').trigger('click')
    await flushPromises()
    const pods = body().findAll('[role="option"]').find(option => option.find('.font-mono').text() === 'pods')!
    // A browser moves the focus to what is clicked; jsdom does not.
    ;(pods.element as HTMLElement).focus()
    await pods.trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(body().find('input[placeholder="Search or type…"]').element)
    expect(chips(wrapper, 'rule-resources')).toEqual(['pods'])
  })

  it('needs verbs and resources before any call', async () => {
    const wrapper = await open('Role')
    await typeName(wrapper, 'r')
    await create(wrapper, created('Role'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="rule-resources"]').text()).toContain('Required')
    expect(wrapper.find('[data-testid="verbs-error"]').text()).toBe('Required')
  })

  it('warns that a Role cannot grant a cluster-scoped resource', async () => {
    const wrapper = await open('Role')
    await addChip(wrapper, 'rule-resources', 'nodes')
    await button(wrapper, 'Read').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="rule-warning"]').text()).toBe("nodes is cluster-wide: a Role can't grant it")
    // What a Role can't grant is no risk.
    expect(wrapper.find('[data-testid="risk-summary"]').exists()).toBe(false)
  })

  it('sums up the risks above Create, one line per group, "+N" for all', async () => {
    const wrapper = await open('Role')
    await addChip(wrapper, 'rule-resources', 'secrets')
    await addChip(wrapper, 'rule-resources', 'pods')
    await button(wrapper, 'All').trigger('click')
    await flushPromises()
    const lines = () => wrapper.findAll('[data-testid="risk-line"]').map(l => l.text())
    expect(lines()).toEqual(['Can read every Secret value'])
    await wrapper.find('[data-testid="risk-more"]').trigger('click')
    expect(lines()).toEqual(['Can read every Secret value', 'Can run pods as any ServiceAccount here', 'Can change what pods run'])
  })

  it('puts a server error on the rule’s verbs, and says an escalation refusal plainly', async () => {
    const wrapper = await open('Role')
    await typeName(wrapper, 'r')
    await addChip(wrapper, 'rule-resources', 'pods')
    await button(wrapper, 'Read').trigger('click')
    await create(wrapper, failed('Role', {
      reason: 'Invalid', fieldErrors: [{ field: 'rules[0].verbs[0]', message: 'Unsupported value', type: 'FieldValueInvalid' }],
    }))
    expect(wrapper.find('[data-testid="policy-rule"]').text()).toContain('Unsupported value')
    scout.applyManifest.mockReset()
    await create(wrapper, failed('Role', {
      reason: 'Forbidden',
      errorMessage: 'failed to create resource: roles.rbac.authorization.k8s.io "r" is forbidden: user "jane@example.com" (groups=["dev"]) '
        + 'is attempting to grant RBAC permissions not currently held:\n{APIGroups:[""], Resources:["pods"], Verbs:["get" "list" "watch"]}',
    }))
    expect(wrapper.find('[data-testid="create-errors"]').text()).toBe(
      'Refused: jane@example.com can grant only permissions its RBAC roles give it. Missing:\n• get, list, watch on pods (core)',
    )
  })
})

describe('RoleCreatePage — ClusterRole', () => {
  const VIEW = `${RBAC}/aggregate-to-view`
  const EDIT = `${RBAC}/aggregate-to-edit`
  const roles = () => {
    lists[`${RBAC}.clusterroles`] = [
      { metadata: { name: 'cluster-admin' }, rules: [{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }] },
      { metadata: { name: 'view', labels: { [EDIT]: 'true' } }, aggregationRule: { clusterRoleSelectors: [{ matchLabels: { [VIEW]: 'true' } }] } },
      { metadata: { name: 'edit' }, aggregationRule: { clusterRoleSelectors: [{ matchLabels: { [EDIT]: 'true' } }] } },
    ]
  }

  it('sends no namespace though opened with ?ns=, and takes non-resource URLs', async () => {
    const wrapper = await open('ClusterRole')
    await typeName(wrapper, 'metrics-reader')
    await wrapper.find('[data-testid="choice-Rule kind"] [data-option="urls"]').trigger('click')
    await flushPromises()
    await addChip(wrapper, 'rule-urls', '/metrics')
    await wrapper.find('[data-testid="verb-get"]').trigger('click')
    await flushPromises()
    await create(wrapper, created('ClusterRole'))
    const object = sent()
    expect(object.metadata).toEqual({ name: 'metrics-reader' })
    expect(object.rules).toEqual([{ nonResourceURLs: ['/metrics'], verbs: ['get'] }])
  })

  it('aggregates: no selector refused, an empty one kept, warned and counted', async () => {
    roles()
    const wrapper = await open('ClusterRole')
    await typeName(wrapper, 'collector')
    await wrapper.find('[data-testid="choice-Rules"] [data-option="aggregated"]').trigger('click')
    await flushPromises()
    await create(wrapper, created('ClusterRole'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="role-aggregation"]').text()).toContain('Add at least one selector')
    await wrapper.find('[data-testid="add-selector"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="selector-empty"]').text()).toContain('every ClusterRole, cluster-admin included')
    expect(wrapper.find('[data-testid="selects-now"]').text()).toBe('Selects 3 ClusterRoles now: cluster-admin (full control), view, edit.')
    expect(wrapper.findAll('[data-testid="risk-line"]')[0].text()).toBe('Collects every ClusterRole, cluster-admin included')
    await create(wrapper, created('ClusterRole'))
    expect(sent()).toMatchObject({ aggregationRule: { clusterRoleSelectors: [{}] } })
    expect(sent()).not.toHaveProperty('rules')
  })

  it('says a selector that takes in a full-control role', async () => {
    roles()
    lists[`${RBAC}.clusterroles`][0].metadata = { name: 'cluster-admin', labels: { 'kubernetes.io/bootstrapping': 'rbac-defaults' } }
    const wrapper = await open('ClusterRole')
    await wrapper.find('[data-testid="choice-Rules"] [data-option="aggregated"]').trigger('click')
    await wrapper.find('[data-testid="add-selector"]').trigger('click')
    await flushPromises()
    const doc = (wrapper.findComponent(RoleCreatePage).vm as unknown as { $: { setupState: { form: { doc: { object: Record<string, unknown> } } } } })
      .$.setupState.form.doc
    ;(doc.object.aggregationRule as { clusterRoleSelectors: unknown[] }).clusterRoleSelectors[0] = { matchLabels: { 'kubernetes.io/bootstrapping': 'rbac-defaults' } }
    await flushPromises()
    expect(wrapper.findAll('[data-testid="risk-line"]')[0].text()).toBe('Collects full control from: cluster-admin')
  })

  it('asks before switching a filled rule to non-resource URLs', async () => {
    const wrapper = await open('ClusterRole')
    await addChip(wrapper, 'rule-resources', 'pods')
    confirm.mockResolvedValueOnce('cancel')
    await wrapper.find('[data-testid="choice-Rule kind"] [data-option="urls"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(chips(wrapper, 'rule-resources')).toEqual(['pods'])
  })

  it('"Also grant to view" writes the label and names the roles it joins', async () => {
    roles()
    const wrapper = await open('ClusterRole')
    await wrapper.find('[data-testid="grant-view"]').trigger('click')
    await flushPromises()
    const lines = wrapper.findAll('[data-testid="risk-line"]').map(l => l.text())
    expect(lines).toEqual(['These labels add the rules to: view, edit'])
    await typeName(wrapper, 'widgets-view')
    await addChip(wrapper, 'rule-resources', 'pods')
    await button(wrapper, 'Read').trigger('click')
    await create(wrapper, created('ClusterRole'))
    expect((sent().metadata as { labels: object }).labels).toEqual({ [VIEW]: 'true' })
  })

  it('says an aggregation refusal plainly', async () => {
    const wrapper = await open('ClusterRole')
    await typeName(wrapper, 'c')
    await wrapper.find('[data-testid="choice-Rules"] [data-option="aggregated"]').trigger('click')
    await wrapper.find('[data-testid="add-selector"]').trigger('click')
    await flushPromises()
    await create(wrapper, failed('ClusterRole', {
      reason: 'Forbidden',
      errorMessage: 'failed to create resource: clusterroles.rbac.authorization.k8s.io "c" is forbidden: must have cluster-admin privileges to use the aggregationRule',
    }))
    expect(wrapper.find('[data-testid="create-errors"]').text()).toBe('Refused: creating an aggregated ClusterRole needs full cluster admin permissions.')
  })
})

describe('the role pages from a link', () => {
  it.each([
    ['roles', 'Create Role'],
    ['clusterroles', 'Create ClusterRole'],
  ])('/create/%s opens its page', async (resource, title) => {
    const wrapper = await routed(CreateView, `/c/prod/create/${resource}?ns=team-a`)
    expect(wrapper.find('h1').text()).toBe(title)
  })
})
