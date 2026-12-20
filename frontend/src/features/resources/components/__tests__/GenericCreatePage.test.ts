/**
 * GenericCreatePage.test.ts — the generic create page through the create
 * view, over the real discovery store: a kind without a form of its own opens
 * it from a link; without a schema the frame's fields remain; a Namespace's
 * name is a DNS label and it gets no namespace (nor does a PriorityClass,
 * whose required value is checked before any call); a CRD's required fields
 * are seeded, the ones only YAML can set listed and Open in YAML leads; what
 * the schema seeds is never something entered, before or after the page is
 * bound to its create; a schema that comes during a create waits for its end;
 * a refusal stays on the page, an edit drops only its field's error, a cause
 * under the root lands on its field; an older hub's UPDATED answer is not a
 * create; a create replaces the page with the object's, by the kind's key.
 * Cancel goes back to the list it came from (once, however often pressed),
 * else to the list by key with the sidebar's namespace. A bare plural several
 * groups serve offers each; a kind not served or not created by hand leaves
 * for its list or, without one, the cluster's start page.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, effectScope, h, reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView, type Router } from 'vue-router'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import type { ApplyManifestResponse, ResourceSchemaResponse } from '@/services/adapters/types'

type Snapshot = (snapshot: Record<string, unknown>) => void
const snaps: Snapshot[] = []
const scout = {
  watchKubernetesApiDiscovery: vi.fn((_req: unknown, cb: Snapshot) => {
    snaps.push(cb)
    return () => {}
  }),
  getResourceSchema: vi.fn(),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => scout }))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportSubscribe: vi.fn(), reportEvent: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))
const notify = { success: vi.fn(), error: vi.fn(), info: vi.fn() }
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => notify }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => ({ context: 'prod', version: 'v1.30.0' }) }),
}))
const context = reactive({ namespace: 'team-a' as string | null, namespaces: ['team-a', 'team-b'] })
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
const confirm = vi.fn(async () => 'cancel')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))

import CreateView from '../../views/CreateView.vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useGenericForm } from '../../composables/useGenericForm'
import { parseManifest } from '@/lib/manifestYaml'
import { trackPreviousRoute } from '@/router/previousRoute'

const VERBS = ['create', 'get', 'list']
const resource = (group: string, name: string, kind: string, namespaced: boolean, verbs = VERBS) =>
  ({ group, version: 'v1', name, kind, namespaced, verbs })
const WIDGETS_A = resource('a.example.com', 'widgets', 'Widget', true)
const WIDGETS_B = resource('b.example.com', 'widgets', 'Widget', true)
const RESOURCES = [
  resource('', 'resourcequotas', 'ResourceQuota', true),
  resource('', 'namespaces', 'Namespace', false),
  resource('scheduling.k8s.io', 'priorityclasses', 'PriorityClass', false),
  resource('', 'nodes', 'Node', false),
  resource('authentication.k8s.io', 'tokenreviews', 'TokenReview', false, ['create']),
  WIDGETS_A, WIDGETS_B,
]

const WIDGET_SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({
    type: 'object',
    properties: {
      apiVersion: { type: 'string' }, kind: { type: 'string' }, metadata: { type: 'object' },
      spec: {
        type: 'object', required: ['size', 'mode', 'extra'],
        properties: {
          size: { type: 'integer' },
          mode: { type: 'string', default: 'fast' },
          extra: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
        },
      },
    },
  }),
  definitionsJson: '{}',
}
const PRIORITY_SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({
    type: 'object', required: ['value'],
    properties: { apiVersion: { type: 'string' }, kind: { type: 'string' }, metadata: { type: 'object' }, value: { type: 'integer' } },
  }),
  definitionsJson: '{}',
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

const mounted: VueWrapper[] = []
let pinia: Pinia

function discover(resources: object[] = RESOURCES): void {
  snaps[snaps.length - 1]({ clusterId: 'prod', resources, resourceCount: resources.length })
}

function makeRouter(): Router {
  const blank = { render: () => null }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/c/:cluster/create/:resourceType', name: 'cluster-create', component: CreateView },
      { path: '/c/:cluster/:resourceType/:name', name: 'resource-detail', component: blank },
      { path: '/c/:cluster/:resourceType', name: 'resource-list', component: blank },
      { path: '/c/:cluster', name: 'cluster', component: blank },
      { path: '/:rest(.*)*', component: blank },
    ],
  })
  trackPreviousRoute(router)
  return router
}

async function open(path: string, router = makeRouter()): Promise<{ wrapper: VueWrapper; router: Router }> {
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router, pinia] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(path)
  await flushPromises()
  return { wrapper, router }
}

const button = (wrapper: VueWrapper, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
/** The input of a field by its label. */
function field(wrapper: VueWrapper, label: string) {
  const found = wrapper.findAll('label').find(l => l.text().replace(' *', '').trim() === label)!
  return wrapper.find(`[id="${found.attributes('for')}"]`)
}
const name = (wrapper: VueWrapper, value: string) => wrapper.find('input[placeholder="my-app"]').setValue(value)
const errors = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="doc-field-error"]').map(e => e.text())
const sent = (call = 0) => parseManifest(scout.applyManifest.mock.calls[call][0].manifest as string) as Record<string, unknown>

const answer = (action: string, kind = 'Widget'): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'w', namespace: 'team-a', status: 'SUCCESS', action }],
})
const refusal = (...causes: [string, string][]): ApplyManifestResponse => ({
  success: false, status: 'FAILED', message: '',
  results: [{
    documentIndex: 0, apiVersion: 'a.example.com/v1', kind: 'Widget', name: 'w', namespace: 'team-a', status: 'FAILED',
    reason: 'Invalid', fieldErrors: causes.map(([path, message]) => ({ field: path, message, type: 'FieldValueInvalid' })),
  }],
})

beforeEach(async () => {
  pinia = createPinia()
  setActivePinia(pinia)
  snaps.length = 0
  await useDiscoveryStore().subscribeToCluster('prod')
  discover()
  context.namespace = 'team-a'
  scout.applyManifest = vi.fn()
  scout.getResourceSchema = vi.fn(async (request: { kind: string }) => {
    if (request.kind === 'Widget') return WIDGET_SCHEMA
    if (request.kind === 'PriorityClass') return PRIORITY_SCHEMA
    throw new Error('Unimplemented')
  })
  confirm.mockClear()
  for (const spy of Object.values(notify)) spy.mockClear()
  window.history.replaceState(null, '')
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('the generic page', () => {
  it('opens from a link for a kind without a form of its own; without a schema the frame’s fields remain', async () => {
    const { wrapper } = await open('/c/prod/create/resourcequotas?ns=team-a')
    expect(wrapper.text()).toContain('Create ResourceQuota')
    expect(wrapper.find('[data-testid="create-namespace"]').text()).toContain('team-a')
    expect(wrapper.text()).toContain('Annotations')
    expect(wrapper.find('[data-testid="generic-schema-note"]').text())
      .toBe('This form sets the name, labels and annotations. If ResourceQuota needs more, open it in YAML and add the rest.')
  })

  it('starts in the sidebar’s namespace without ?ns=; any other kind’s name is a DNS subdomain', async () => {
    context.namespace = 'team-b'
    scout.applyManifest.mockResolvedValue(answer('CREATED', 'ResourceQuota'))
    const { wrapper } = await open('/c/prod/create/resourcequotas')
    expect(wrapper.find('[data-testid="create-namespace"]').text()).toContain('team-b')
    await name(wrapper, 'Bad_Name')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(errors(wrapper)[0]).toMatch(/^Lowercase letters, digits, "-" and "."/)
    await name(wrapper, 'quota.team-b')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(sent()).toMatchObject({ metadata: { name: 'quota.team-b', namespace: 'team-b' } })
  })

  it('a Namespace: a DNS label, no namespace even with ?ns=; a create replaces the page with the object’s', async () => {
    scout.applyManifest.mockResolvedValue(answer('CREATED', 'Namespace'))
    const { wrapper, router } = await open('/c/prod/create/namespaces?ns=team-a')
    expect(wrapper.find('[data-testid="create-namespace"]').exists()).toBe(false)
    await name(wrapper, 'team.b')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(errors(wrapper)[0]).toMatch(/^Lowercase letters, digits and "-"/)

    await name(wrapper, 'team-b')
    const replace = vi.spyOn(router, 'replace')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(sent()).toEqual({ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'team-b' } })
    expect(replace).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/namespaces/team-b')
  })

  it('a PriorityClass: its required value is checked before any call, and the preview holds no namespace', async () => {
    const { wrapper } = await open('/c/prod/create/priorityclasses?ns=team-a')
    await name(wrapper, 'high')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(errors(wrapper)).toEqual(['Required'])
    await field(wrapper, 'value').setValue('1000')
    await button(wrapper, 'Preview').trigger('click')
    const preview = wrapper.find('[data-testid="create-preview"]').text()
    expect(preview).toContain('value: 1000')
    expect(preview).not.toContain('namespace')
  })

  it('a CRD: required fields seeded, those only YAML can set listed, Open in YAML leads', async () => {
    const { wrapper } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    expect(wrapper.text()).toContain('a.example.com/v1')
    expect((field(wrapper, 'mode').element as HTMLInputElement).value).toBe('fast')
    expect(wrapper.find('[data-testid="generic-yaml-only"]').text()).toBe('Set in YAML: spec.extra')
    expect(button(wrapper, 'Open in YAML').classes()).toContain('bg-primary')
    expect(button(wrapper, 'Create').classes()).not.toContain('bg-primary')
  })

  it('what the schema seeds is not something entered: an untouched page leaves without asking', async () => {
    const { wrapper, router } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    await router.push('/c/prod/a.example.com.widgets')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
    expect(router.currentRoute.value.path).toBe('/c/prod/a.example.com.widgets')
    wrapper.unmount()
  })

  it('a name typed before the schema and erased leaves without asking; one kept asks', async () => {
    const schema = deferred<ResourceSchemaResponse>()
    scout.getResourceSchema = vi.fn(() => schema.promise)
    const { wrapper, router } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    await name(wrapper, 'w')
    schema.resolve(WIDGET_SCHEMA)
    await flushPromises()
    await name(wrapper, '')
    await router.push('/c/prod/a.example.com.widgets')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()

    const again = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    await name(again.wrapper, 'w')
    await again.router.push('/c/prod/a.example.com.widgets')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(again.router.currentRoute.value.path).toBe('/c/prod/create/a.example.com.widgets')
  })

  it('seeds that come before the page is bound reach it when it binds', async () => {
    const scope = effectScope()
    const form = scope.run(() => useGenericForm({ clusterId: 'prod', namespace: 'team-a', target: { ...WIDGETS_A, resource: 'widgets' } }))!
    await flushPromises()
    const seeded = vi.fn()
    form.bindFlow({ busy: () => false, seeded })
    expect(seeded).toHaveBeenCalledWith({ spec: { mode: 'fast', extra: {} } })
    scope.stop()
  })

  it('a schema that comes during a create is applied after it', async () => {
    const schema = deferred<ResourceSchemaResponse>()
    scout.getResourceSchema = vi.fn(() => schema.promise)
    const dryRun = deferred<ApplyManifestResponse>()
    scout.applyManifest.mockReturnValueOnce(dryRun.promise)
    const { wrapper } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    await name(wrapper, 'w')
    await button(wrapper, 'Create').trigger('click')
    schema.resolve(WIDGET_SCHEMA)
    await flushPromises()
    expect(wrapper.findAll('label').some(l => l.text().startsWith('mode'))).toBe(false)
    expect(sent()).not.toHaveProperty('spec')
    dryRun.resolve(refusal(['spec', 'Required value']))
    await flushPromises()
    expect((field(wrapper, 'mode').element as HTMLInputElement).value).toBe('fast')
  })

  it('a refusal stays on the page; an edit drops only its field’s error; a cause under the root lands on its field', async () => {
    scout.applyManifest.mockResolvedValue(refusal(['metadata.name', 'Invalid name'], ['spec.size', 'Too big']))
    const { wrapper } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
    await name(wrapper, 'w')
    await field(wrapper, 'size').setValue('3')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).toHaveBeenCalledTimes(1)
    expect(errors(wrapper)).toEqual(['Invalid name', 'Too big'])
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
    await name(wrapper, 'w2')
    expect(errors(wrapper)).toEqual(['Too big'])
  })

  it('reports an older hub’s UPDATED answer instead of taking it for a create', async () => {
    scout.applyManifest.mockResolvedValue(answer('UPDATED', 'ResourceQuota'))
    const { wrapper, router } = await open('/c/prod/create/resourcequotas?ns=team-a')
    const replace = vi.spyOn(router, 'replace')
    await name(wrapper, 'q')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-errors"]').text()).toContain('does not support creating')
    expect(replace).not.toHaveBeenCalled()
  })
})

describe('Cancel', () => {
  it('goes back to the list it came from, once', async () => {
    const router = makeRouter()
    await router.push('/c/prod/resourcequotas?ns=team-a&filter=web')
    const { wrapper } = await open('/c/prod/create/resourcequotas?ns=team-a', router)
    window.history.replaceState({ back: '/c/prod/resourcequotas?ns=team-a&filter=web' }, '')
    const back = vi.spyOn(router, 'back')
    const push = vi.spyOn(router, 'push')
    await button(wrapper, 'Cancel').trigger('click')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(back).toHaveBeenCalledTimes(1)
    expect(push).not.toHaveBeenCalled()
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/resourcequotas?ns=team-a&filter=web')
  })

  it('works again after the user chose to stay, or after another guard stopped the way back', async () => {
    const router = makeRouter()
    await router.push('/c/prod/resourcequotas?ns=team-a')
    const { wrapper } = await open('/c/prod/create/resourcequotas?ns=team-a', router)
    window.history.replaceState({ back: '/c/prod/resourcequotas?ns=team-a' }, '')
    await name(wrapper, 'q')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.path).toBe('/c/prod/create/resourcequotas')

    confirm.mockResolvedValueOnce('confirm')
    const stop = router.beforeEach(() => false)
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(2)
    expect(router.currentRoute.value.path).toBe('/c/prod/create/resourcequotas')

    stop()
    confirm.mockResolvedValueOnce('confirm')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(3) // still something entered: asked again
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/resourcequotas?ns=team-a')
  })

  it('an address typed after an object’s page keeps that page’s back: not taken for the list', async () => {
    const router = makeRouter()
    await router.push('/c/prod/resourcequotas?ns=team-a')
    await router.push('/c/prod/resourcequotas/q1?ns=team-a')
    const { wrapper } = await open('/c/prod/create/resourcequotas?ns=team-a', router)
    // What the router writes for a typed address: the previous entry's back.
    window.history.replaceState({ back: '/c/prod/resourcequotas?ns=team-a' }, '')
    context.namespace = 'team-b'
    const back = vi.spyOn(router, 'back')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(back).not.toHaveBeenCalled()
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/resourcequotas?ns=team-b')
  })

  it('otherwise opens the list by the kind’s key with the sidebar’s namespace', async () => {
    for (const back of [undefined, '/c/prod/a.example.com.widgets/w1', '/c/other/a.example.com.widgets', '/c/prod/b.example.com.widgets']) {
      const { wrapper, router } = await open('/c/prod/create/a.example.com.widgets?ns=team-a')
      window.history.replaceState(back ? { back } : null, '')
      context.namespace = 'team-b'
      await button(wrapper, 'Cancel').trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.fullPath, String(back)).toBe('/c/prod/a.example.com.widgets?ns=team-b')
      context.namespace = 'team-a'
    }
  })

  it('on a cluster-scoped kind keeps the sidebar’s namespace', async () => {
    const { wrapper, router } = await open('/c/prod/create/namespaces')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/namespaces?ns=team-a')
  })
})

describe('the ways out of the create view', () => {
  it('a bare plural several groups serve offers each, with Kind and apiVersion; a link opens its page', async () => {
    const { wrapper, router } = await open('/c/prod/create/widgets?ns=team-a')
    const links = wrapper.findAll('[data-testid="create-choice"] a')
    expect(links.map(link => link.text().replace(/\s+/g, ' '))).toEqual(['Widget a.example.com/v1', 'Widget b.example.com/v1'])
    const replace = vi.spyOn(router, 'replace')
    await links[1].trigger('click')
    expect(replace).toHaveBeenCalledTimes(1)
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/create/b.example.com.widgets?ns=team-a')
    expect(wrapper.text()).toContain('b.example.com/v1')
  })

  it('one creatable group among several opens it at once', async () => {
    discover([WIDGETS_A, { ...WIDGETS_B, verbs: ['list'] }])
    const { router } = await open('/c/prod/create/widgets?ns=team-a')
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/create/a.example.com.widgets?ns=team-a')
  })

  it('a kind not served or not created by hand leaves for its list, or the cluster’s start page without one', async () => {
    context.namespace = 'team-b'
    const cases: [string, string, string][] = [
      ['/c/prod/create/gadgets?ns=team-a', 'No gadgets in this cluster', '/c/prod/gadgets?ns=team-a'],
      ['/c/prod/create/nodes', 'Node objects are not created by hand', '/c/prod/nodes?ns=team-b'],
      ['/c/prod/create/tokenreviews', 'TokenReview objects are not created by hand', '/c/prod?ns=team-b'],
    ]
    for (const [path, text, to] of cases) {
      const { router } = await open(path)
      expect(notify.info).toHaveBeenLastCalledWith(text)
      expect(router.currentRoute.value.fullPath).toBe(to)
    }
  })
})
