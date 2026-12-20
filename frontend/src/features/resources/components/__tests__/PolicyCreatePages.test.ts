/**
 * PolicyCreatePages.test.ts — the NetworkPolicy and PodDisruptionBudget create
 * pages mounted in a router. NetworkPolicy: pods filled from a Deployment
 * (the policy named after it, the pods counted, another policy on them
 * named), ingress denied; egress denied, DNS warned about and "Allow DNS";
 * a peer of pods in a namespace named by name, filled from that namespace's
 * lists (no fill until one namespace is named; no name from a peer's fill);
 * an IP block with an exception and a server error on its peer; server
 * errors on a port, a range end, a condition and the directions; "Allow all"
 * asking before it replaces rules; a condition's trailing comma kept and
 * Exists dropping its values; no pods selected warned; a bare address and no
 * direction refused before any call. PodDisruptionBudget: the policy for
 * pods that are not ready by version and schema; a
 * fill from a Deployment only offering Deployments and StatefulSets, its
 * example by replicas and, after a change by hand, by the pods now; no
 * eviction possible, another budget on the pods, pods of a DaemonSet with
 * Max unavailable, every pod covered; "cannot be both set" above the budget.
 * Both pages open from a direct link.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive, type Component } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const objects: Record<string, Record<string, unknown>> = {}
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  listResources: vi.fn(async (request: { namespace: string; resourceType: string }) => ({
    items: lists[`${request.namespace}/${request.resourceType}`] ?? lists[request.resourceType] ?? [],
  })),
  getResource: vi.fn(async (request: { namespace: string; resourceType: string; name: string }) => {
    const object = objects[`${request.namespace}/${request.resourceType}/${request.name}`] ?? objects[`${request.resourceType}/${request.name}`]
    if (!object) throw new Error('not found')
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
const cluster = { context: 'prod', version: 'v1.35.0' }
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => cluster }),
}))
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
vi.mock('@/components/SearchSelect.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      inheritAttrs: false,
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, open: Boolean },
      emits: ['update:modelValue', 'update:open'],
      setup: (props, { emit, attrs }) => () => render('div', { 'data-testid': attrs['data-testid'] }, [
        render('button', { 'data-open': '', onClick: () => emit('update:open', true) }, 'open'),
        ...(props.options as { value: string; label?: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label ?? option.value)),
      ]),
    }),
  }
})

const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  getResource: (name: string) => {
    const known: Record<string, { group: string; version: string; kind: string }> = {
      networkpolicies: { group: 'networking.k8s.io', version: 'v1', kind: 'NetworkPolicy' },
      poddisruptionbudgets: { group: 'policy', version: 'v1', kind: 'PodDisruptionBudget' },
    }
    const found = known[name]
    return found ? { name, ...found, namespaced: true, verbs: ['create', 'get'] } : null
  },
  resolveCreateKey: (name: string) => discovery.getResource(name),
})
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => discovery }))

import NetworkPolicyCreatePage from '../createPage/NetworkPolicyCreatePage.vue'
import PdbCreatePage from '../createPage/PdbCreatePage.vue'
import CreateView from '../../views/CreateView.vue'
import { parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function open(page: Component, kind: string, resource: string, group: string, version: string): Promise<VueWrapper> {
  const Host = defineComponent({
    render: () => h(page, {
      clusterId: 'prod', startNamespace: 'team-a',
      target: { group, version, kind, namespaced: true, resource },
    }),
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/c/:cluster/create/:resourceType', component: Host }, { path: '/:rest(.*)*', component: { render: () => null } }],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(`/c/prod/create/${resource}?ns=team-a`)
  await flushPromises()
  return wrapper
}

const openPolicy = () => open(NetworkPolicyCreatePage, 'NetworkPolicy', 'networkpolicies', 'networking.k8s.io', 'v1')
const openPdb = () => open(PdbCreatePage, 'PodDisruptionBudget', 'poddisruptionbudgets', 'policy', 'v1')

/** Past the selector's delay, and every answer in. */
async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(300)
  await flushPromises()
}

const button = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const sent = () => parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string) as { metadata: Record<string, unknown>; spec: Record<string, unknown> }
const choose = async (wrapper: VueWrapper | DOMWrapper<Element>, name: string, option: string) => {
  await wrapper.find(`[data-testid="choice-${name}"] [data-option="${option}"]`).trigger('click')
  await flushPromises()
}
const labelled = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('label').find(l => l.text().replace('*', '').trim() === text)!
/** A DocField by its label (the label sits in a header row of the field's block). */
const field = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => new DOMWrapper(labelled(wrapper, text).element.parentElement!.parentElement!)
const typeInto = async (wrapper: VueWrapper | DOMWrapper<Element>, label: string, text: string) => {
  await field(wrapper, label).find('input').setValue(text)
  await flushPromises()
}

async function fill(wrapper: VueWrapper | DOMWrapper<Element>, testId: string, option: string): Promise<void> {
  await wrapper.find(`[data-testid="${testId}"] [data-open]`).trigger('click')
  await flushPromises()
  await wrapper.find(`[data-testid="${testId}"] [data-option="${option}"]`).trigger('click')
  await flushPromises()
}

async function create(wrapper: VueWrapper, answer: ApplyManifestResponse): Promise<void> {
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'x', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
})

function refusal(kind: string, field: string, message: string, more: [string, string][] = []): ApplyManifestResponse {
  return {
    success: false, status: 'FAILED', message: '',
    results: [{
      documentIndex: 0, apiVersion: 'v1', kind, name: 'x', namespace: 'team-a', status: 'FAILED',
      reason: 'Invalid',
      fieldErrors: [[field, message], ...more].map(([f, m]) => ({ field: f, message: m, type: 'FieldValueInvalid' })),
    }],
  }
}

/** A policy/v1 schema whose spec has unhealthyPodEvictionPolicy. */
const PDB_SCHEMA = {
  schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec: { $ref: '#/components/schemas/Spec' } } }),
  definitionsJson: JSON.stringify({
    Spec: {
      type: 'object',
      properties: {
        selector: { type: 'object' }, minAvailable: { type: 'string' }, maxUnavailable: { type: 'string' },
        unhealthyPodEvictionPolicy: { type: 'string' },
      },
    },
  }),
}

const DEPLOYMENT = {
  metadata: { name: 'web' },
  spec: {
    replicas: 3,
    selector: { matchLabels: { app: 'web' } },
    template: { spec: { containers: [{ ports: [{ containerPort: 8080, name: 'http' }] }] } },
  },
}

const pod = (name: string, ownerKind = 'ReplicaSet', ready = true) => ({
  metadata: { name, labels: { app: 'web' }, ownerReferences: [{ kind: ownerKind, name: 'owner', controller: true }] },
  status: { conditions: [{ type: 'Ready', status: ready ? 'True' : 'False' }] },
})

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  cluster.version = 'v1.35.0'
  scout.getResourceSchema = vi.fn(async () => { throw new Error('Unimplemented') })
  scout.applyManifest = vi.fn()
  scout.getResource.mockClear()
  confirm.mockClear()
  for (const key of Object.keys(lists)) delete lists[key]
  for (const key of Object.keys(objects)) delete objects[key]
  lists.deployments = [{ metadata: { name: 'web' } }]
  lists.daemonsets = [{ metadata: { name: 'log-shipper' } }]
  objects['deployments/web'] = DEPLOYMENT
  lists.pods = [pod('web-1'), pod('web-2'), pod('web-3')]
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.useRealTimers()
})

describe('NetworkPolicyCreatePage', () => {
  it('fills the pods from a Deployment, counts them, names other policies on them, and denies ingress', async () => {
    lists.networkpolicies = [
      { metadata: { name: 'default-deny' }, spec: { policyTypes: ['Ingress'] } },
      { metadata: { name: 'api-only' }, spec: { podSelector: { matchLabels: { app: 'api' } } } },
    ]
    const wrapper = await openPolicy()
    await fill(wrapper, 'policy-fill', 'deployments/web')
    await settle()
    expect(wrapper.find('[data-testid="policy-pods-count"]').text()).toBe('Selects 3 pods now.')
    expect(wrapper.find('[data-testid="policy-also"]').text()).toContain('Also applies to these pods: default-deny.')
    expect((field(wrapper, 'Name').find('input').element as HTMLInputElement).value).toBe('web-policy')
    expect(wrapper.find('[data-testid="choice-Ingress"]').attributes('data-value')).toBe('deny')
    await create(wrapper, created('NetworkPolicy'))
    expect(sent().metadata.name).toBe('web-policy')
    expect(sent().spec).toEqual({ podSelector: { matchLabels: { app: 'web' } }, policyTypes: ['Ingress'] })
  })

  it('warns that denied egress stops DNS, and "Allow DNS" lets it through', async () => {
    const wrapper = await openPolicy()
    expect(wrapper.find('[data-testid="policy-dns"]').exists()).toBe(false)
    await choose(wrapper, 'Egress', 'deny')
    expect(wrapper.find('[data-testid="policy-dns"]').text()).toContain('no rule lets DNS through')
    await button(wrapper, 'Allow DNS').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="policy-dns"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="choice-Egress"]').attributes('data-value')).toBe('allow')
    await typeInto(wrapper, 'Name', 'dns')
    await create(wrapper, created('NetworkPolicy'))
    expect(sent().spec).toEqual({
      podSelector: {}, policyTypes: ['Ingress', 'Egress'],
      egress: [{ ports: [{ protocol: 'UDP', port: 53 }, { protocol: 'TCP', port: 53 }] }],
    })
  })

  it('fills pods in a namespace named by name from that namespace, keeping the policy\'s name', async () => {
    lists['team-b/deployments'] = [{ metadata: { name: 'client' } }]
    objects['team-b/deployments/client'] = { spec: { selector: { matchLabels: { role: 'client' } } } }
    const wrapper = await openPolicy()
    await choose(wrapper, 'Ingress', 'allow')
    const peer = wrapper.find('[data-testid="policy-peer"]')
    await choose(peer, 'Peer', 'podsInNamespaces')
    expect(wrapper.find('[data-testid="peer-fill"]').exists()).toBe(false)
    await button(wrapper.find('[data-testid="policy-peer"]'), 'Namespaces by name').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="policy-peer"] input[placeholder="values, comma-separated"]').setValue('team-b')
    await flushPromises()
    await fill(wrapper, 'peer-fill', 'deployments/client')
    expect(scout.getResource).toHaveBeenCalledWith(expect.objectContaining({ namespace: 'team-b', name: 'client' }), expect.anything())
    expect((field(wrapper, 'Name').find('input').element as HTMLInputElement).value).toBe('')
    await typeInto(wrapper, 'Name', 'from-client')
    await create(wrapper, created('NetworkPolicy'))
    expect(sent().spec.ingress).toEqual([{
      from: [{
        podSelector: { matchLabels: { role: 'client' } },
        namespaceSelector: { matchExpressions: [{ key: 'kubernetes.io/metadata.name', operator: 'In', values: ['team-b'] }] },
      }],
    }])
  })

  it('sends an IP block with an exception, and puts a server error on its peer', async () => {
    const wrapper = await openPolicy()
    await choose(wrapper, 'Ingress', 'allow')
    await choose(wrapper.find('[data-testid="policy-peer"]'), 'Peer', 'ipBlock')
    await typeInto(wrapper, 'CIDR', '10.42.0.0/16')
    await button(field(wrapper, 'Except'), 'Add').trigger('click')
    await flushPromises()
    await field(wrapper, 'Except').find('input').setValue('10.42.0.7/32')
    await typeInto(wrapper, 'Name', 'block')
    await create(wrapper, refusal('NetworkPolicy', 'spec.ingress[0].from[0]', 'Forbidden: may not specify more than 1 peer'))
    expect(sent().spec.ingress).toEqual([{ from: [{ ipBlock: { cidr: '10.42.0.0/16', except: ['10.42.0.7/32'] } }] }])
    expect(wrapper.find('[data-testid="policy-peer"] [data-testid="path-error"]').text()).toContain('may not specify more than 1 peer')
  })

  it('puts server errors on the port, the range end, the condition and the directions', async () => {
    const wrapper = await openPolicy()
    await typeInto(wrapper, 'Name', 'p')
    await button(wrapper, 'Add condition').trigger('click')
    await flushPromises()
    await wrapper.find('input[placeholder="key"]').setValue('tier')
    await wrapper.find('input[placeholder="values, comma-separated"]').setValue('a,b')
    await choose(wrapper, 'Ingress', 'allow')
    await button(wrapper, 'Add a port').trigger('click')
    await flushPromises()
    await typeInto(wrapper, 'Port', '80')
    await typeInto(wrapper, 'To port', '90')
    await create(wrapper, refusal('NetworkPolicy', 'spec.ingress[0].ports[0].port', 'must be a valid port', [
      ['spec.ingress[0].ports[0].endPort', 'must be greater than or equal to port'],
      ['spec.podSelector.matchExpressions[0].values[1]', 'a valid label must be …'],
      ['spec.policyTypes[0]', 'Unsupported value: "Ingres"'],
    ]))
    expect(field(wrapper, 'Port').text()).toContain('must be a valid port')
    expect(field(wrapper, 'To port').text()).toContain('must be greater than or equal to port')
    const errors = wrapper.findAll('[data-testid="path-error"]').map(e => e.text())
    expect(errors).toContain('1: a valid label must be …')
    expect(errors).toContain('0: Unsupported value: "Ingres"')
  })

  it('asks before "Allow all" replaces rules, and keeps them when told not to', async () => {
    const wrapper = await openPolicy()
    await choose(wrapper, 'Ingress', 'allow')
    confirm.mockResolvedValueOnce('cancel')
    await button(wrapper.find('[data-testid="policy-ingress"]'), 'Allow all').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="policy-peer"]').exists()).toBe(true)
    await button(wrapper.find('[data-testid="policy-ingress"]'), 'Allow all').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="policy-peer"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="policy-anywhere"]').text()).toBe('From anywhere.')
  })

  it('keeps a trailing comma while values are typed, and Exists drops the values', async () => {
    const wrapper = await openPolicy()
    await typeInto(wrapper, 'Name', 'p')
    await button(wrapper, 'Add condition').trigger('click')
    await flushPromises()
    await wrapper.find('input[placeholder="key"]').setValue('tier')
    await wrapper.find('input[placeholder="values, comma-separated"]').setValue('a,')
    await flushPromises()
    expect((wrapper.find('input[placeholder="values, comma-separated"]').element as HTMLInputElement).value).toBe('a,')
    await choose(wrapper, 'Operator', 'Exists')
    expect(wrapper.find('input[placeholder="values, comma-separated"]').exists()).toBe(false)
    await create(wrapper, created('NetworkPolicy'))
    expect(sent().spec.podSelector).toEqual({ matchExpressions: [{ key: 'tier', operator: 'Exists' }] })
  })

  it('warns when the selector selects no pods', async () => {
    lists.pods = []
    const wrapper = await openPolicy()
    await settle()
    const count = wrapper.find('[data-testid="policy-pods-count"]')
    expect(count.text()).toBe('Selects no pods now.')
    expect(count.classes()).toContain('text-status-warning')
  })

  it('refuses a bare address and no direction before any call', async () => {
    const wrapper = await openPolicy()
    await typeInto(wrapper, 'Name', 'p')
    await choose(wrapper, 'Ingress', 'allow')
    await choose(wrapper.find('[data-testid="policy-peer"]'), 'Peer', 'ipBlock')
    await typeInto(wrapper, 'CIDR', '10.0.0.1')
    await create(wrapper, created('NetworkPolicy'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(field(wrapper, 'CIDR').text()).toContain('Add a prefix length: 10.0.0.1/32')
    await choose(wrapper, 'Ingress', 'open')
    expect(confirm).toHaveBeenCalledTimes(1)
    await create(wrapper, created('NetworkPolicy'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Choose at least one direction')
  })
})

describe('PdbCreatePage', () => {
  it('fills from a Deployment (Deployments and StatefulSets only), shows the example by replicas, and sends the budget', async () => {
    const wrapper = await openPdb()
    expect(wrapper.find('[data-testid="pdb-all"]').exists()).toBe(true)
    await wrapper.find('[data-testid="pdb-fill"] [data-open]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-option="daemonsets/log-shipper"]').exists()).toBe(false)
    await fill(wrapper, 'pdb-fill', 'deployments/web')
    await settle()
    expect(wrapper.find('[data-testid="pdb-all"]').exists()).toBe(false)
    expect((field(wrapper, 'Name').find('input').element as HTMLInputElement).value).toBe('web-pdb')
    await typeInto(wrapper, 'Min available', '2')
    expect(wrapper.find('[data-testid="pdb-example"]').text()).toBe('With 3 replicas: at least 2 stay up, 1 can be evicted at a time.')
    expect(wrapper.find('[data-testid="pdb-warning"]').exists()).toBe(false)
    await create(wrapper, created('PodDisruptionBudget'))
    expect(sent().spec).toEqual({ selector: { matchLabels: { app: 'web' } }, minAvailable: 2 })
  })

  it('goes by the pods now after the selector is changed by hand', async () => {
    const wrapper = await openPdb()
    await fill(wrapper, 'pdb-fill', 'deployments/web')
    await typeInto(wrapper, 'Min available', '50%')
    expect(wrapper.find('[data-testid="pdb-example"]').text()).toMatch(/^With 3 replicas/)
    const labels = field(wrapper, 'Match labels').findAll('input')
    await labels[1].setValue('web2')
    await settle()
    expect(wrapper.find('[data-testid="pdb-example"]').text()).toBe('Now 3 pods: at least 2 stay up, 1 can be evicted at a time.')
  })

  it('warns when no pod can be evicted and when another budget covers the pods', async () => {
    lists.poddisruptionbudgets = [
      { metadata: { name: 'old' }, spec: { selector: { matchLabels: { app: 'web' } } } },
      { metadata: { name: 'none' }, spec: {} },
    ]
    const wrapper = await openPdb()
    await fill(wrapper, 'pdb-fill', 'deployments/web')
    await settle()
    await typeInto(wrapper, 'Min available', '70%')
    const warnings = wrapper.findAll('[data-testid="pdb-warning"]').map(w => w.text())
    expect(warnings).toEqual([
      'With 3 ready pods now, no pod can be evicted: draining a node will wait.',
      'PodDisruptionBudget old already covers some of these pods: evictions of them will fail.',
    ])
  })

  it('says pods of a DaemonSet cannot be scaled when Max unavailable is used', async () => {
    lists.pods = [pod('log-shipper-1', 'DaemonSet'), pod('log-shipper-2', 'DaemonSet')]
    const wrapper = await openPdb()
    await choose(wrapper, 'Budget', 'maxUnavailable')
    await typeInto(wrapper, 'Max unavailable', '1')
    await settle()
    expect(wrapper.findAll('[data-testid="pdb-warning"]').map(w => w.text()))
      .toContain('Some of these pods have no scalable owner: use a whole number in Min available.')
  })

  it('offers the policy for pods that are not ready from 1.27, when the schema has it', async () => {
    scout.getResourceSchema = vi.fn(async () => PDB_SCHEMA as never)
    let wrapper = await openPdb()
    expect(labelled(wrapper, 'Pods that are not ready')).toBeTruthy()
    await typeInto(wrapper, 'Name', 'b')
    await typeInto(wrapper, 'Min available', '1')
    await choose(wrapper, 'Pods that are not ready', 'AlwaysAllow')
    await create(wrapper, created('PodDisruptionBudget'))
    expect(sent().spec).toEqual({ selector: {}, minAvailable: 1, unhealthyPodEvictionPolicy: 'AlwaysAllow' })
    mounted.splice(0).forEach(w => w.unmount())
    cluster.version = 'v1.26.9'
    wrapper = await openPdb()
    expect(labelled(wrapper, 'Pods that are not ready')).toBeUndefined()
    cluster.version = 'v1.35.0'
    scout.getResourceSchema = vi.fn(async () => { throw new Error('Unimplemented') })
    mounted.splice(0).forEach(w => w.unmount())
    wrapper = await openPdb()
    expect(labelled(wrapper, 'Pods that are not ready')).toBeUndefined()
  })

  it('refuses an empty budget before the call, and shows "cannot be both set" above the budget', async () => {
    const wrapper = await openPdb()
    await typeInto(wrapper, 'Name', 'budget')
    await create(wrapper, created('PodDisruptionBudget'))
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(field(wrapper, 'Min available').text()).toContain('Required')
    await typeInto(wrapper, 'Min available', '1')
    await create(wrapper, refusal('PodDisruptionBudget', 'spec', 'Invalid value: minAvailable and maxUnavailable cannot be both set'))
    expect(wrapper.find('[data-testid="pdb-budget"] [data-testid="path-error"]').text()).toContain('cannot be both set')
  })
})

describe('the policy pages from a link', () => {
  it.each([
    ['networkpolicies', 'Create NetworkPolicy'],
    ['poddisruptionbudgets', 'Create PodDisruptionBudget'],
  ])('/create/%s opens its page', async (resource, title) => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
    })
    const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
    mounted.push(wrapper)
    await router.push(`/c/prod/create/${resource}?ns=team-a`)
    await flushPromises()
    expect(wrapper.find('h1').text()).toBe(title)
  })
})
