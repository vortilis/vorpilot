/**
 * NetworkCreatePages.test.ts — the Service and Ingress create pages mounted in
 * a router. Service: a fill from a Deployment (selector and ports; asking
 * before replacing what was entered), a type switch that would remove
 * something asks, a server error on a port lands on its field, the name rule
 * by cluster version. Ingress: a Service backend with a port picked by name
 * from the Service's ports, TLS from a Secret, a rule or a default backend
 * needed, the default class marked, a resource backend and a server error on
 * a backend's block. Both open from a direct link.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive, type Component } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { ConnectError, Code } from '@connectrpc/connect'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const DEPLOYMENT = {
  metadata: { name: 'web' },
  spec: {
    selector: { matchLabels: { app: 'web' } },
    template: { spec: { containers: [{ ports: [{ name: 'http', containerPort: 8080 }] }] } },
  },
}

const lists: Record<string, Record<string, unknown>[]> = {}
const objects: Record<string, Record<string, unknown>> = {}
/** Kinds the user may not list or get. */
const denied = new Set<string>()
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  listResources: vi.fn(async (request: { resourceType: string }) => {
    if (denied.has(request.resourceType)) throw new ConnectError('forbidden', Code.PermissionDenied)
    return { items: lists[request.resourceType] ?? [] }
  }),
  getResource: vi.fn(async (request: { resourceType: string; name: string }) => {
    if (denied.has(request.resourceType)) throw new ConnectError('forbidden', Code.PermissionDenied)
    const object = objects[`${request.resourceType}/${request.name}`]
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
const cluster = { version: 'v1.36.0' }
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => ({ context: 'prod', version: cluster.version }) }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a'] }) }))
const confirm = vi.fn(async () => 'cancel')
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
      setup: (props, { emit }) => () => render('div', { 'data-testid': `choice-${props.name}` },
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
    const known: Record<string, { group: string; kind: string }> = {
      services: { group: '', kind: 'Service' }, ingresses: { group: 'networking.k8s.io', kind: 'Ingress' },
    }
    const found = known[name]
    return found ? { name, group: found.group, version: 'v1', kind: found.kind, namespaced: true, verbs: ['create', 'get'] } : undefined
  },
  resolveCreateKey: (name: string) => discovery.getResource(name) ?? null,
})
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => discovery }))

import ServiceCreatePage from '../createPage/ServiceCreatePage.vue'
import IngressCreatePage from '../createPage/IngressCreatePage.vue'
import CreateView from '../../views/CreateView.vue'
import { parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function open(page: Component, kind: string, resource: string, group = '', version = 'v1'): Promise<VueWrapper> {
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

const button = (wrapper: VueWrapper, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
interface Sent {
  metadata: Record<string, unknown>
  spec: Record<string, unknown>
}
const sent = () => parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string) as Sent

async function name(wrapper: VueWrapper, value: string): Promise<void> {
  await wrapper.find('input[placeholder="my-app"]').setValue(value)
}

async function create(wrapper: VueWrapper, answer: ApplyManifestResponse): Promise<void> {
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'web', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
})

function refusal(kind: string, field: string, message: string): ApplyManifestResponse {
  return {
    success: false, status: 'FAILED', message: '',
    results: [{
      documentIndex: 0, apiVersion: 'v1', kind, name: 'web', namespace: 'team-a', status: 'FAILED',
      reason: 'Invalid', fieldErrors: [{ field, message, type: 'FieldValueInvalid' }],
    }],
  }
}

beforeEach(() => {
  scout.applyManifest = vi.fn()
  confirm.mockClear()
  cluster.version = 'v1.36.0'
  denied.clear()
  for (const key of Object.keys(lists)) delete lists[key]
  for (const key of Object.keys(objects)) delete objects[key]
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('ServiceCreatePage', () => {
  async function fillFromWeb(wrapper: VueWrapper): Promise<void> {
    await wrapper.find('[data-testid="service-fill"] [data-open]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="service-fill"] [data-option="deployments/web"]').trigger('click')
    await flushPromises()
  }

  it('fills the selector, ports and name from a Deployment', async () => {
    lists.deployments = [DEPLOYMENT]
    objects['deployments/web'] = DEPLOYMENT
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await wrapper.find('[data-testid="service-fill"] [data-open]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-option="deployments/web"]').text()).toBe('web (Deployment)')
    await fillFromWeb(wrapper)
    expect(confirm).not.toHaveBeenCalled()
    await create(wrapper, created('Service'))
    expect(sent()).toMatchObject({
      metadata: { name: 'web' },
      spec: { type: 'ClusterIP', selector: { app: 'web' }, ports: [{ name: 'http', port: 8080, targetPort: 'http' }] },
    })
  })

  it('asks before replacing ports already entered, and keeps them when told to', async () => {
    lists.deployments = [DEPLOYMENT]
    objects['deployments/web'] = DEPLOYMENT
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await wrapper.find('[data-testid="service-port"] input[placeholder="80"]').setValue('81')
    await fillFromWeb(wrapper)
    expect(confirm).toHaveBeenCalledTimes(1)
    await name(wrapper, 'web')
    await create(wrapper, created('Service'))
    expect(sent().spec.ports).toEqual([{ port: 81 }])
    expect(sent().spec.selector).toBeUndefined()
  })

  it('asks before a type switch removes the selector, then shows the external name', async () => {
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    const selector = () => wrapper.find('[data-testid="service-selector"]')
    await selector().findAll('button').find(b => b.text().includes('Add'))!.trigger('click')
    await selector().find('input[placeholder="app"]').setValue('app')
    await selector().find('input[placeholder="web"]').setValue('web')
    await wrapper.find('[data-testid="choice-Type"] [data-option="ExternalName"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.find('input[placeholder="db.example.com"]').exists()).toBe(false)
    confirm.mockResolvedValueOnce('confirm')
    await wrapper.find('[data-testid="choice-Type"] [data-option="ExternalName"]').trigger('click')
    await flushPromises()
    await wrapper.find('input[placeholder="db.example.com"]').setValue('db.example.com')
    await name(wrapper, 'db')
    await create(wrapper, created('Service'))
    expect(sent().spec).toEqual({ type: 'ExternalName', externalName: 'db.example.com' })
  })

  it('puts a server error on a port on its field', async () => {
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await name(wrapper, 'web')
    await wrapper.find('[data-testid="service-port"] input[placeholder="80"]').setValue('80')
    await create(wrapper, refusal('Service', 'spec.ports[0].port', 'must be between 1 and 65535'))
    expect(wrapper.find('[data-testid="service-port"]').text()).toContain('must be between 1 and 65535')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
  })

  it('says what a fill could not take, and asks only about what it replaces', async () => {
    const bare = { metadata: { name: 'job-runner' }, spec: { selector: { matchExpressions: [{ key: 'a', operator: 'Exists' }] }, template: { spec: { containers: [{}] } } } }
    lists.deployments = [bare]
    objects['deployments/job-runner'] = bare
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await wrapper.find('[data-testid="service-port"] input[placeholder="80"]').setValue('81')
    await wrapper.find('[data-testid="service-fill"] [data-open]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-option="deployments/job-runner"]').trigger('click')
    await flushPromises()
    // No ports in the workload: the ports typed stay, and nothing is asked.
    expect(confirm).not.toHaveBeenCalled()
    const note = wrapper.find('[data-testid="service-fill-note"]').text()
    expect(note).toContain('matchExpressions are not taken')
    expect(note).toContain('no selector labels')
    expect(note).toContain('declares no ports')
  })

  it('says which kinds could not be listed, and why a fill could not read', async () => {
    denied.add('statefulsets')
    lists.deployments = [DEPLOYMENT]
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await wrapper.find('[data-testid="service-fill"] [data-open]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain("You don't have permission to list some kinds here: StatefulSets.")
    denied.add('deployments')
    await wrapper.find('[data-option="deployments/web"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="service-fill-note"]').text()).toBe("You don't have permission to read this Deployment.")
  })

  it('opens from a direct link, like the Ingress page', async () => {
    for (const [resource, title] of [['services', 'Create Service'], ['ingresses', 'Create Ingress']]) {
      const router = createRouter({
        history: createMemoryHistory(),
        routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
      })
      const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
      mounted.push(wrapper)
      await router.push(`/c/prod/create/${resource}?ns=team-a`)
      await flushPromises()
      expect(wrapper.text()).toContain(title)
    }
  })

  it('takes a name starting with a digit only from 1.36', async () => {
    cluster.version = 'v1.35.2'
    const wrapper = await open(ServiceCreatePage, 'Service', 'services')
    await name(wrapper, '1web')
    await wrapper.find('[data-testid="service-port"] input[placeholder="80"]').setValue('80')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Must start with a letter on this cluster version')
  })
})

describe('IngressCreatePage', () => {
  const WEB = { metadata: { name: 'web' }, spec: { ports: [{ name: 'http', port: 80 }] } }

  /** The field whose label reads text (a label with its control in one parent). */
  function near(wrapper: VueWrapper, text: string) {
    const label = wrapper.findAll('label').find(l => l.text().replace('*', '').trim() === text)!
    return new DOMWrapper(label.element.parentElement!)
  }

  async function openList(wrapper: VueWrapper, label: string) {
    await near(wrapper, label).find('[data-open]').trigger('click')
    await flushPromises()
    return near(wrapper, label)
  }

  async function pick(wrapper: VueWrapper, label: string, option: string): Promise<void> {
    await (await openList(wrapper, label)).find(`[data-option="${option}"]`).trigger('click')
    await flushPromises()
  }

  it('sends a rule with a Service backend whose port is picked by name, and TLS from a Secret', async () => {
    lists.services = [WEB]
    lists.secrets = [{ metadata: { name: 'web-tls' } }]
    objects['services/web'] = WEB
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    await name(wrapper, 'web')
    await pick(wrapper, 'Service', 'web')
    const port = await openList(wrapper, 'Port')
    expect(port.find('[data-option="http"]').text()).toBe('http (80)')
    await port.find('[data-option="http"]').trigger('click')
    await wrapper.find('[data-testid="ingress-rule"] input[placeholder="app.example.com"]').setValue('app.example.com')
    await button(wrapper, 'Add TLS').trigger('click')
    await wrapper.find('[data-testid="ingress-tls"]').findAll('button').find(b => b.text().trim() === 'Add')!.trigger('click')
    await wrapper.find('[data-testid="ingress-tls"] input').setValue('app.example.com')
    await pick(wrapper, 'Certificate Secret', 'web-tls')
    await create(wrapper, created('Ingress'))
    expect(sent().spec).toEqual({
      rules: [{ host: 'app.example.com', http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: 'web', port: { name: 'http' } } } }] } }],
      tls: [{ hosts: ['app.example.com'], secretName: 'web-tls' }],
    })
  })

  it('needs a rule or a default backend before any call', async () => {
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    await name(wrapper, 'web')
    await wrapper.find('[aria-label="Remove rule 1"]').trigger('click')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Add a rule or a default backend')
  })

  it('marks the default class and says what an empty class means', async () => {
    lists.ingressclasses = [{ metadata: { name: 'nginx', annotations: { 'ingressclass.kubernetes.io/is-default-class': 'true' } } }, { metadata: { name: 'traefik' } }]
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    const classes = await openList(wrapper, 'Ingress class')
    expect(classes.find('[data-option="nginx"]').text()).toBe('nginx (default)')
    expect(wrapper.text()).toContain("Empty: the cluster's default class (nginx).")
  })

  it('keeps the class hint when classes cannot be listed', async () => {
    denied.add('ingressclasses')
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    await openList(wrapper, 'Ingress class')
    expect(wrapper.text()).toContain("You don't have permission to list these; type the name. Empty: the cluster's default class, if it has one.")
  })

  it('shows a bad TLS host on its list and does not call', async () => {
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    await name(wrapper, 'web')
    await button(wrapper, 'Add TLS').trigger('click')
    await wrapper.find('[data-testid="ingress-tls"]').findAll('button').find(b => b.text().trim() === 'Add')!.trigger('click')
    await wrapper.find('[data-testid="ingress-tls"] input').setValue('a..example.com')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="ingress-tls"]').text()).toContain('a..example.com: Lowercase letters')
  })

  it('takes a resource backend, and puts a server error on a backend on its block', async () => {
    const wrapper = await open(IngressCreatePage, 'Ingress', 'ingresses', 'networking.k8s.io')
    await name(wrapper, 'web')
    await wrapper.find('[data-testid="choice-Backend"] [data-option="resource"]').trigger('click')
    const [kind, resourceName] = wrapper.find('[data-testid="ingress-backend"]').findAll('input')
    await kind.setValue('StorageBucket')
    await resourceName.setValue('static')
    await create(wrapper, refusal('Ingress', 'spec.rules[0].http.paths[0].backend', 'resource or service backend is required'))
    expect(sent().spec).toEqual({
      rules: [{ http: { paths: [{ path: '/', pathType: 'Prefix', backend: { resource: { kind: 'StorageBucket', name: 'static' } } }] } }],
    })
    expect(wrapper.find('[data-testid="ingress-backend"]').text()).toContain('resource or service backend is required')
  })
})
