/**
 * BindingCreatePage.test.ts — the RoleBinding and ClusterRoleBinding create
 * page mounted in a router. A RoleBinding: a ClusterRole and a ServiceAccount
 * picked from their lists, the name following the role, the role's rules and
 * what a RoleBinding does not grant of it, sent in the namespace; the
 * subject's namespace following the binding's until picked on the row; a
 * ServiceAccount of another namespace noted. A ClusterRoleBinding: no
 * namespace though opened with ?ns=, a Group typed, a ServiceAccount's
 * namespace required. A role not there warned, one not readable a risk; the
 * server's "not found" on the role's field and its escalation in plain text.
 * Subjects anyone can be: Create, Cmd+Enter and Preview stop until "I
 * understand" is ticked, Open in YAML does not; a change of them asks again;
 * the checkbox goes with them. A Role of the namespace bound; a server cause
 * on a subject's apiGroup on its row; no subject warned; a full-control role
 * and everyone signed in both in the collapsed summary; a sidebar switch
 * alone asks nothing on leaving. User names suggested from the cluster's
 * bindings, and the namespace's once one is chosen. Both open from a direct
 * link.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive, type Component } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ConnectError, Code } from '@connectrpc/connect'
import type { ApiResource, ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const objects: Record<string, Record<string, unknown> | 'denied' | 'failed'> = {}
// One sidebar for the page: a test switches its namespace.
const context = reactive({ namespace: 'team-a', namespaces: ['team-a', 'team-b', 'ci'] })
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  // Keyed by namespace exactly ("/x" for a cluster-scoped read): a ClusterRole read with a namespace finds nothing.
  listResources: vi.fn(async (request: { namespace: string; resourceType: string }) => ({
    items: lists[`${request.namespace}/${request.resourceType}`] ?? [],
  })),
  getResource: vi.fn(async (request: { namespace: string; resourceType: string; name: string }) => {
    const object = objects[`${request.namespace}/${request.resourceType}/${request.name}`]
    if (object === 'denied') throw new ConnectError('forbidden', Code.PermissionDenied)
    if (object === 'failed') throw new Error('boom')
    if (!object) throw new ConnectError('not found', Code.NotFound)
    return { object }
  }),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }) }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => ({ isLive: true, getCluster: () => ({ version: 'v1.35.0' }) }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
const confirm = vi.fn(async () => 'confirm')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
type KeyHandler = (event: KeyboardEvent) => boolean | 'pass'
const layers: { handlers: Map<string, KeyHandler> }[] = []
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: (layer: { handlers: Map<string, KeyHandler> }) => { layers.push(layer) }, unregisterLayer: () => {} }),
}))
// Menus open in portals; rows of buttons stand in for them, and a text box for typing.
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
vi.mock('@/components/SearchSelect.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      inheritAttrs: false,
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, open: Boolean },
      emits: ['update:modelValue', 'update:open'],
      setup: (props, { emit, attrs }) => () => render('div', { 'data-testid': attrs['data-testid'], 'data-value': props.modelValue }, [
        render('button', { 'data-open': '', onClick: () => emit('update:open', true) }, 'open'),
        render('input', { 'data-typed': '', onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value) }),
        ...(props.options as { value: string; label?: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label ?? option.value)),
      ]),
    }),
  }
})

const RBAC = 'rbac.authorization.k8s.io'
const api = (group: string, name: string, kind: string, namespaced: boolean): ApiResource =>
  ({ group, version: 'v1', kind, name, namespaced, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] })
const RESOURCES = [
  api('', 'pods', 'Pod', true), api('', 'nodes', 'Node', false), api('', 'namespaces', 'Namespace', false),
  api(RBAC, 'rolebindings', 'RoleBinding', true), api(RBAC, 'clusterrolebindings', 'ClusterRoleBinding', false),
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

import BindingCreatePage from '../createPage/BindingCreatePage.vue'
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

function open(kind: 'RoleBinding' | 'ClusterRoleBinding', startNamespace = 'team-a'): Promise<VueWrapper> {
  const resource = kind === 'RoleBinding' ? 'rolebindings' : 'clusterrolebindings'
  const Host = defineComponent({
    render: () => h(BindingCreatePage, {
      clusterId: 'prod', startNamespace,
      target: { group: RBAC, version: 'v1', kind, namespaced: kind === 'RoleBinding', resource },
    }),
  })
  return routed(Host, `/c/prod/create/${resource}${startNamespace ? `?ns=${startNamespace}` : ''}`)
}

/** A ServiceAccount subject's name picker (the row's second field). */
const SUBJECT_NAME = '[data-testid="binding-subject"] .grid > div:last-child'
const button = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const sent = () => parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string) as Record<string, unknown>
const nameInput = (wrapper: VueWrapper) => wrapper.find('input[placeholder="my-app"]').element as HTMLInputElement

/** Opens a select (ObjectPicker reads its list then) and picks an option. */
async function pick(wrapper: VueWrapper | DOMWrapper<Element>, selector: string, option: string): Promise<void> {
  await wrapper.find(`${selector} [data-open]`).trigger('click')
  await flushPromises()
  await wrapper.find(`${selector} [data-option="${option}"]`).trigger('click')
  await flushPromises()
}

async function type(wrapper: VueWrapper | DOMWrapper<Element>, selector: string, text: string): Promise<void> {
  await wrapper.find(`${selector} [data-typed]`).setValue(text)
  await wrapper.find(`${selector} [data-typed]`).trigger('change')
  await flushPromises()
}

async function create(wrapper: VueWrapper, answer: ApplyManifestResponse): Promise<void> {
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: `${RBAC}/v1`, kind, name: 'x', namespace: '', status: 'SUCCESS', action: 'CREATED' }],
})
const failed = (kind: string, errorMessage: string): ApplyManifestResponse => ({
  success: false, status: 'FAILED', message: '',
  results: [{ documentIndex: 0, apiVersion: `${RBAC}/v1`, kind, name: 'x', namespace: '', status: 'FAILED', reason: 'Forbidden', errorMessage }],
})

const VIEW = {
  metadata: { name: 'view' },
  rules: [
    { apiGroups: [''], resources: ['pods', 'nodes', 'namespaces'], verbs: ['get', 'list'] },
    { nonResourceURLs: ['/metrics'], verbs: ['get'] },
  ],
}

beforeEach(() => {
  scout.applyManifest.mockReset()
  confirm.mockClear()
  layers.splice(0)
  for (const key of Object.keys(lists)) delete lists[key]
  for (const key of Object.keys(objects)) delete objects[key]
  context.namespace = 'team-a'
  lists[`/${RBAC}.clusterroles`] = [{ metadata: { name: 'view' } }, { metadata: { name: 'edit' } }]
  lists['team-a/serviceaccounts'] = [{ metadata: { name: 'robot' } }]
  objects[`/${RBAC}.clusterroles/view`] = VIEW
})
afterEach(() => mounted.splice(0).forEach(wrapper => wrapper.unmount()))

describe('BindingCreatePage — RoleBinding', () => {
  it('binds a ClusterRole to a ServiceAccount picked from lists, named after the role, and says what it does not grant', async () => {
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'view')
    expect(nameInput(wrapper).value).toBe('view-binding')
    expect(wrapper.findAll('[data-testid="rule-summary"]').map(r => r.text())).toEqual([
      'get, list on pods, nodes, namespaces (core)', 'get on /metrics',
    ])
    expect(wrapper.findAll('[data-testid="binding-role-hint"]').map(p => p.text())).toEqual([
      'Grants these permissions in this namespace only.', 'Applies to this namespace itself (get, update, patch, delete)',
    ])
    expect(wrapper.findAll('[data-testid="binding-role-warning"]').map(p => p.text())).toEqual([
      "nodes is cluster-wide: a RoleBinding can't grant it", 'list on namespaces is cluster-wide',
      'Non-resource URLs (/metrics) are not granted by a RoleBinding',
    ])
    await pick(wrapper, SUBJECT_NAME, 'robot')
    await create(wrapper, created('RoleBinding'))
    expect(sent()).toMatchObject({
      kind: 'RoleBinding', metadata: { name: 'view-binding', namespace: 'team-a' },
      roleRef: { apiGroup: RBAC, kind: 'ClusterRole', name: 'view' },
      subjects: [{ kind: 'ServiceAccount', name: 'robot', namespace: 'team-a' }],
    })
  })

  it('moves a subject with the binding’s namespace until one is picked on the row', async () => {
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="create-namespace"]', 'team-b')
    expect(wrapper.find('[data-testid="subject-namespace"]').attributes('data-value')).toBe('team-b')
    await pick(wrapper, '[data-testid="subject-namespace"]', 'ci')
    await pick(wrapper, '[data-testid="create-namespace"]', 'team-a')
    expect(wrapper.find('[data-testid="subject-namespace"]').attributes('data-value')).toBe('ci')
    await type(wrapper, SUBJECT_NAME, 'robot')
    expect(wrapper.find('[data-testid="subject-note"]').text()).toBe('ci/robot gets these permissions in team-a')
  })

  it('warns about a role that is not there, and says a role it cannot read is not checked', async () => {
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'view')
    await type(wrapper, '[data-testid="binding-role"]', 'nope')
    expect(wrapper.find('[data-testid="binding-role-warning"]').text()).toContain('This role is not here')
    // Said once: the picker, whose list is read, does not repeat it.
    expect(wrapper.find('[data-testid="binding-role"]').text()).not.toContain('it may not exist yet')
    objects[`/${RBAC}.clusterroles/secret-role`] = 'denied'
    await type(wrapper, '[data-testid="binding-role"]', 'secret-role')
    expect(wrapper.find('[data-testid="binding-role-hint"]').text()).toBe("Can't read this role: its permissions are not checked.")
    expect(wrapper.find('[data-testid="risk-line"]').text()).toBe("Can't read this role: its permissions are not checked")
    objects[`/${RBAC}.clusterroles/broken`] = 'failed'
    await type(wrapper, '[data-testid="binding-role"]', 'broken')
    expect(wrapper.find('[data-testid="binding-role-hint"]').text()).toBe("Can't read this role: its permissions are not checked.")
    expect(wrapper.find('[data-testid="binding-role-warning"]').exists()).toBe(false)
  })

  it('shows the first ten rules of a long role and "+N" for the rest', async () => {
    objects[`/${RBAC}.clusterroles/edit`] = {
      metadata: { name: 'edit' },
      rules: Array.from({ length: 13 }, (_, i) => ({ apiGroups: [''], resources: [`r${i}`], verbs: ['get'] })),
    }
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'edit')
    expect(wrapper.findAll('[data-testid="rule-summary"]')).toHaveLength(10)
    await wrapper.find('[data-testid="binding-rules-more"]').trigger('click')
    expect(wrapper.findAll('[data-testid="rule-summary"]')).toHaveLength(13)
    expect(wrapper.find('[data-testid="binding-rules-more"]').text()).toBe('Less')
  })

  it('binds a Role of its namespace, read there, with no ClusterRole notes', async () => {
    lists[`team-a/${RBAC}.roles`] = [{ metadata: { name: 'reader' } }]
    objects[`team-a/${RBAC}.roles/reader`] = { metadata: { name: 'reader' }, rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get'] }] }
    const wrapper = await open('RoleBinding')
    await wrapper.find('[data-testid="choice-Role kind"] [data-option="Role"]').trigger('click')
    await flushPromises()
    await pick(wrapper, '[data-testid="binding-role"]', 'reader')
    expect(wrapper.findAll('[data-testid="rule-summary"]').map(r => r.text())).toEqual(['get on pods (core)'])
    expect(wrapper.find('[data-testid="binding-role-hint"]').exists()).toBe(false)
    await pick(wrapper, SUBJECT_NAME, 'robot')
    await create(wrapper, created('RoleBinding'))
    expect(sent()).toMatchObject({ roleRef: { apiGroup: RBAC, kind: 'Role', name: 'reader' } })
  })

  it('puts a server cause on a subject’s apiGroup on its row', async () => {
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'view')
    await pick(wrapper, SUBJECT_NAME, 'robot')
    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: `${RBAC}/v1`, kind: 'RoleBinding', name: 'x', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'subjects[0].apiGroup', message: 'Unsupported value', type: 'FieldValueNotSupported' }],
      }],
    })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="binding-subject"] [data-testid="path-error"]').text()).toBe('apiGroup: Unsupported value')
  })

  it('warns when no subject is left', async () => {
    const wrapper = await open('RoleBinding')
    await wrapper.find('[aria-label="Remove subject 1"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="binding-no-subjects"]').text()).toBe('Grants nothing until a subject is added.')
  })

  it('does not ask before leaving after only a sidebar namespace switch', async () => {
    const wrapper = await open('RoleBinding')
    context.namespace = 'team-b'
    await flushPromises()
    expect(wrapper.find('[data-testid="subject-namespace"]').attributes('data-value')).toBe('team-b')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
  })

  it('reads the namespace’s bindings for names once a namespace is chosen', async () => {
    context.namespace = ''
    lists[`team-b/${RBAC}.rolebindings`] = [{ subjects: [{ kind: 'User', name: 'bob' }] }]
    const wrapper = await open('RoleBinding', '')
    await wrapper.find('[data-testid="choice-Subject kind"] [data-option="User"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="subject-name"] [data-option]')).toHaveLength(0)
    await pick(wrapper, '[data-testid="create-namespace"]', 'team-b')
    expect(wrapper.findAll('[data-testid="subject-name"] [data-option]').map(b => b.text())).toEqual(['bob'])
  })

  it('puts the server’s "not found" on the role, and says an escalation plainly', async () => {
    const wrapper = await open('RoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'edit')
    await pick(wrapper, SUBJECT_NAME, 'robot')
    // As the server words it (k3s 1.35): the binding's resource, the role's name.
    await create(wrapper, failed('RoleBinding', 'failed to create resource: rolebindings.rbac.authorization.k8s.io "edit" not found'))
    expect(wrapper.find('[data-testid="binding-role"]').text()).toContain('This role is not here')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
    scout.applyManifest.mockReset()
    await create(wrapper, failed('RoleBinding', 'failed to create resource: rolebindings.rbac.authorization.k8s.io "edit-binding" is forbidden: '
      + 'user "jane" (groups=["dev"]) is attempting to grant RBAC permissions not currently held:\n{APIGroups:[""], Resources:["secrets"], Verbs:["get"]}'))
    expect(wrapper.find('[data-testid="create-errors"]').text()).toBe(
      'Refused: jane can grant only permissions its RBAC roles give it, or it needs permission to bind this role. Missing:\n• get on secrets (core)',
    )
  })

  it('suggests User names from the cluster’s bindings, not system ones first', async () => {
    lists[`/${RBAC}.clusterrolebindings`] = [{ subjects: [{ kind: 'User', name: 'system:kube-proxy' }, { kind: 'Group', name: 'devs' }] }]
    lists[`team-a/${RBAC}.rolebindings`] = [{ subjects: [{ kind: 'User', name: 'jane' }] }]
    const wrapper = await open('RoleBinding')
    await wrapper.find('[data-testid="choice-Subject kind"] [data-option="User"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="subject-name"] [data-option]').map(b => b.text())).toEqual(['jane', 'system:kube-proxy'])
  })
})

describe('BindingCreatePage — ClusterRoleBinding', () => {
  it('sends no namespace though opened with ?ns=, and takes a typed Group', async () => {
    const wrapper = await open('ClusterRoleBinding')
    expect(wrapper.find('[data-testid="subject-namespace"]').attributes('data-value')).toBe('team-a')
    await pick(wrapper, '[data-testid="binding-role"]', 'view')
    await wrapper.find('[data-testid="choice-Subject kind"] [data-option="Group"]').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="subject-name"]', 'devs')
    await create(wrapper, created('ClusterRoleBinding'))
    const object = sent()
    expect(object.metadata).toEqual({ name: 'view-binding' })
    expect(object.subjects).toEqual([{ kind: 'Group', apiGroup: RBAC, name: 'devs' }])
  })

  it('needs a ServiceAccount’s namespace and the role before any call', async () => {
    const wrapper = await open('ClusterRoleBinding')
    await wrapper.find('[data-testid="subject-namespace"] [data-typed]').setValue('x')
    await type(wrapper, '[data-testid="subject-namespace"]', '')
    await create(wrapper, created('ClusterRoleBinding'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="binding-role"]').text()).toContain('Required')
    expect(wrapper.find('[data-testid="binding-subject"]').text()).toContain('Required')
  })
})

describe('BindingCreatePage — subjects anyone can be', () => {
  async function anonymousBinding(): Promise<VueWrapper> {
    const wrapper = await open('ClusterRoleBinding')
    await pick(wrapper, '[data-testid="binding-role"]', 'view')
    await wrapper.find('[data-testid="choice-Subject kind"] [data-option="Group"]').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="subject-name"]', 'system:unauthenticated')
    return wrapper
  }

  it('stops Create, Cmd+Enter and Preview until "I understand" is ticked', async () => {
    const wrapper = await anonymousBinding()
    expect(wrapper.find('[data-testid="subject-risk"]').text()).toBe('Anyone who can reach the API server')
    await create(wrapper, created('ClusterRoleBinding'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="binding-understand"]').text()).toContain('Tick this')
    const onKey = layers.at(-1)!.handlers.get('*')!
    onKey(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    await button(wrapper, 'Preview').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-preview"]').exists()).toBe(false)
    await wrapper.find('[data-testid="understand"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="binding-understand"]').text()).not.toContain('Tick this')
    scout.applyManifest.mockResolvedValue(created('ClusterRoleBinding'))
    onKey(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    // The dry run and the create.
    expect(scout.applyManifest).toHaveBeenCalledTimes(2)
  })

  it('lets Open in YAML through without the tick', async () => {
    const wrapper = await anonymousBinding()
    await button(wrapper, 'Open in YAML').trigger('click')
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.path).toBe('/c/prod/deploy')
  })

  it('shows both a full-control role and everyone signed in, collapsed', async () => {
    objects[`/${RBAC}.clusterroles/cluster-admin`] = {
      metadata: { name: 'cluster-admin' },
      rules: [{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }, { nonResourceURLs: ['*'], verbs: ['*'] }],
    }
    const wrapper = await open('ClusterRoleBinding')
    await type(wrapper, '[data-testid="binding-role"]', 'cluster-admin')
    await wrapper.find('[data-testid="choice-Subject kind"] [data-option="Group"]').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="subject-name"]', 'system:authenticated')
    expect(wrapper.findAll('[data-testid="risk-line"]').map(l => l.text())).toEqual([
      'Full control of these resources', 'Lets the holder raise their own permissions', 'Everyone who can sign in, every ServiceAccount included',
      'Can read every Secret value', 'Can relax Pod Security of a namespace',
    ])
  })

  it('asks again when the subjects anyone can be change', async () => {
    const wrapper = await anonymousBinding()
    await wrapper.find('[data-testid="understand"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="add-subject"]').trigger('click')
    await flushPromises()
    const rows = wrapper.findAll('[data-testid="binding-subject"]')
    await rows[1].find('[data-testid="choice-Subject kind"] [data-option="User"]').trigger('click')
    await flushPromises()
    await type(rows[1], '[data-testid="subject-name"]', 'system:anonymous')
    await create(wrapper, created('ClusterRoleBinding'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="binding-understand"]').text()).toContain('Tick this')
  })

  it('asks again when the role changes', async () => {
    const wrapper = await anonymousBinding()
    await wrapper.find('[data-testid="understand"]').trigger('click')
    await flushPromises()
    await pick(wrapper, '[data-testid="binding-role"]', 'edit')
    await create(wrapper, created('ClusterRoleBinding'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
  })

  it('drops the checkbox, ticked or not, when no such subject is left', async () => {
    const wrapper = await anonymousBinding()
    await wrapper.find('[data-testid="understand"]').trigger('click')
    await type(wrapper, '[data-testid="subject-name"]', 'devs')
    expect(wrapper.find('[data-testid="binding-understand"]').exists()).toBe(false)
    await type(wrapper, '[data-testid="subject-name"]', 'system:unauthenticated')
    await create(wrapper, created('ClusterRoleBinding'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
  })
})

describe('the binding pages from a link', () => {
  it.each([
    ['rolebindings', 'Create RoleBinding'],
    ['clusterrolebindings', 'Create ClusterRoleBinding'],
  ])('/create/%s opens its page', async (resource, title) => {
    const wrapper = await routed(CreateView, `/c/prod/create/${resource}?ns=team-a`)
    expect(wrapper.find('h1').text()).toBe(title)
  })
})
