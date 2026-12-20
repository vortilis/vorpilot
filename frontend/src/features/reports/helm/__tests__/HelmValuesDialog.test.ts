/**
 * HelmValuesDialog.test.ts — the values dialog: subchart values block the
 * preview, the preview shows the parent-only warning with the global keys,
 * and Apply runs the upgrade with the edited values.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'
import HelmValuesDialog from '../HelmValuesDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
const previewHelmValues = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation, previewHelmValues }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
// Monaco does not run under jsdom: a textarea stands in for the editor.
vi.mock('@/components/CodeEditor.vue', () => ({
  default: defineComponent({
    props: ['modelValue'], emits: ['update:modelValue'],
    template: '<textarea data-testid="editor" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  }),
}))
vi.mock('@/components/ReadOnlyDiff.vue', () => ({
  default: defineComponent({ props: ['original', 'modified'], template: '<pre data-testid="diff">{{ modified }}</pre>' }),
}))
vi.mock('@/components/ReadOnlyCode.vue', () => ({
  default: defineComponent({ props: ['text'], template: '<pre data-testid="all-values">{{ text }}</pre>' }),
}))

const target = { cluster: 'c1', namespace: 'apps', name: 'web' }
const detail = {
  summary: { name: 'web', namespace: 'apps', revision: 2, status: 'deployed', chart: 'parent', chartVersion: '0.1.0', appVersion: '', updated: '', description: '' },
  userValuesYaml: 'one:\n  greeting: hello\nmessage: a\n',
  computedValuesYaml: 'one:\n  greeting: hello\n  replicas: 1\nmessage: a\n',
  manifest: 'kind: A',
  subcharts: [{ name: 'sub', alias: 'one', version: '0.2.0', repository: '', condition: 'one.enabled', enabled: true, valuesKey: 'one', defaultValuesYaml: '', userValuesYaml: '' }],
} as unknown as HelmReleaseDetail

function button(id: string): HTMLButtonElement {
  return document.querySelector(`[data-testid="${id}"]`) as HTMLButtonElement
}

async function edit(value: string) {
  const editor = document.querySelector('[data-testid="editor"]') as HTMLTextAreaElement
  editor.value = value
  editor.dispatchEvent(new Event('input'))
  await flushPromises()
}

describe('HelmValuesDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    planHelmOperation.mockReset().mockResolvedValue({
      currentRevision: 2, denied: [], permissionsUnknown: false, blockedReason: '', removed: [], kept: [], gitopsOwner: '',
      timeoutSeconds: 300, fullRenderUnavailable: '',
    })
    onDone.mockReset()
    runHelmOperation.mockReset()
    previewHelmValues.mockReset()
    document.body.innerHTML = ''
  })

  it('blocks the preview while subchart values change', async () => {
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    expect(button('helm-values-preview').disabled).toBe(true) // unchanged
    await edit('one:\n  greeting: hi\nmessage: a\n')
    expect(document.querySelector('[data-testid="helm-values-invalid"]')?.textContent).toContain('one')
    expect(button('helm-values-preview').disabled).toBe(true)
    await edit('one:\n  greeting: hello\nmessage: b\n')
    expect(document.querySelector('[data-testid="helm-values-invalid"]')).toBeNull()
    expect(button('helm-values-preview').disabled).toBe(false)
    wrapper.unmount()
  })

  it('previews with the parent-only warning, then applies the edited values', async () => {
    previewHelmValues.mockResolvedValueOnce({
      manifest: 'kind: B', parentOnly: true, globalChanges: ['global.region'], denied: [], permissionsUnknown: false, applyErrors: [],
      hooks: [], subchartVersions: [], disabledSubcharts: [], removedObjects: [],
    })
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: [] })
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail, onDone }, attachTo: document.body })
    await flushPromises()
    const next = 'one:\n  greeting: hello\nmessage: b\nglobal:\n  region: us\n'
    await edit(next)
    button('helm-values-preview').click()
    await flushPromises()
    expect(previewHelmValues).toHaveBeenCalledWith('c1', 'apps', 'web', next, false)
    expect(document.querySelector('[data-testid="helm-values-parent-only"]')?.textContent).toContain('global.region')
    expect(document.querySelector('[data-testid="diff"]')?.textContent).toBe('kind: B')
    button('helm-values-apply').click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'upgrade-values', valuesYaml: next })
    expect(document.body.textContent).toContain('New values applied.')
    expect(onDone).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('blocks Apply on missing permissions and refusals from the dry run', async () => {
    previewHelmValues.mockResolvedValueOnce({
      manifest: 'kind: B', parentOnly: false, globalChanges: [], permissionsUnknown: false,
      denied: [{ verb: 'create', group: 'networking.k8s.io', resource: 'ingresses', namespace: 'apps' }],
      applyErrors: ['Deployment web: field is immutable'], hooks: [], subchartVersions: [], disabledSubcharts: [], removedObjects: [],
    })
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    await edit('one:\n  greeting: hello\nmessage: b\n')
    button('helm-values-preview').click()
    await flushPromises()
    const blocked = document.querySelector('[data-testid="helm-preview-blocked"]')?.textContent ?? ''
    expect(blocked).toContain('create ingresses.networking.k8s.io in apps')
    expect(blocked).toContain('field is immutable')
    expect(button('helm-values-apply').disabled).toBe(true)
    wrapper.unmount()
  })

  it('renders in full: subchart values pass, a range-picked version is confirmed, the run carries it', async () => {
    previewHelmValues.mockResolvedValueOnce({
      manifest: 'kind: B', parentOnly: false, globalChanges: [], denied: [], permissionsUnknown: false, applyErrors: [], hooks: [],
      subchartVersions: [{ valuesKey: 'one', chart: 'sub', version: '0.3.1', installedVersion: '0.2.0', fromRange: true, range: '0.x', source: 'repo' }],
      disabledSubcharts: ['metrics'], removedObjects: [],
    })
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: [] })
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    button('helm-values-mode-full').click()
    await flushPromises()
    const next = 'one:\n  greeting: hi\nmessage: a\n'
    await edit(next)
    expect(document.querySelector('[data-testid="helm-values-invalid"]')).toBeNull()
    button('helm-values-preview').click()
    await flushPromises()
    expect(previewHelmValues).toHaveBeenCalledWith('c1', 'apps', 'web', next, true)
    const versions = document.querySelector('[data-testid="helm-subchart-versions"]')?.textContent ?? ''
    expect(versions).toContain('one (sub)')
    expect(versions).toContain('the cluster runs 0.2.0')
    expect(versions).toContain('metrics')
    expect(button('helm-values-apply').disabled).toBe(true) // the range pick is not confirmed yet
    ;(document.querySelector('[data-testid="helm-subchart-confirm"] button') as HTMLButtonElement).click()
    await flushPromises()
    button('helm-values-apply').click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'upgrade-values', fullRender: true, subchartVersions: { one: '0.3.1' } })
    wrapper.unmount()
  })

  it('shows every value read-only to copy keys from', async () => {
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    button('helm-values-view-all').click()
    await flushPromises()
    expect(document.querySelector('[data-testid="all-values"]')?.textContent).toContain('replicas: 1')
    expect(document.querySelector('[data-testid="editor"]')).toBeNull()
    button('helm-values-view-edit').click()
    await flushPromises()
    expect(document.querySelector('[data-testid="editor"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('keeps the full render off with the plan\'s reason', async () => {
    planHelmOperation.mockResolvedValueOnce({
      currentRevision: 2, denied: [], permissionsUnknown: false, blockedReason: '', removed: [], kept: [], gitopsOwner: '',
      timeoutSeconds: 300, fullRenderUnavailable: 'subchart one comes from file://one, which Helm keeps no copy of',
    })
    const wrapper = mount(HelmValuesDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    expect(button('helm-values-mode-full').disabled).toBe(true)
    expect(document.querySelector('[data-testid="helm-values-mode"]')?.textContent).toContain('file://one')
    wrapper.unmount()
  })
})
