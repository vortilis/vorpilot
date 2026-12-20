/**
 * HelmChartUpgradeDialog.test.ts — the chart upgrade dialog: it starts on
 * the version asked for, previews it with the dropped values and the chart
 * defaults' change, applies the upgrade with the source and version, shows
 * the helm commands (repo add for a server source), waits for the checkbox
 * on a grave delete and lists the changed defaults, and says when no source
 * holds the chart.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'
import HelmChartUpgradeDialog from '../HelmChartUpgradeDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
const previewHelmChartUpgrade = vi.fn()
const listHelmSources = vi.fn()
const getHelmChartVersions = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation, previewHelmChartUpgrade, listHelmSources, getHelmChartVersions }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey: vi.fn() }) }))
vi.mock('@/components/CodeEditor.vue', () => ({
  default: defineComponent({
    props: ['modelValue'], emits: ['update:modelValue'],
    template: '<textarea data-testid="editor" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  }),
}))
vi.mock('@/components/ReadOnlyDiff.vue', () => ({
  default: defineComponent({ props: ['original', 'modified'], template: '<pre data-testid="diff">{{ modified }}</pre>' }),
}))

const target = { cluster: 'c1', namespace: 'apps', name: 'web' }
const detail = {
  summary: { name: 'web', namespace: 'apps', revision: 4, status: 'deployed', chart: 'cert-manager', chartVersion: 'v1.20.1', appVersion: 'v1.20.1', updated: '', description: '' },
  userValuesYaml: 'crds:\n  enabled: true\n',
  manifest: 'kind: A',
  subcharts: [],
} as unknown as HelmReleaseDetail

const versions = [
  { version: 'v1.21.3', appVersion: 'v1.21.3', changelog: '', newer: true },
  { version: 'v1.21.0', appVersion: 'v1.21.0', changelog: '', newer: true },
  { version: 'v1.20.1', appVersion: 'v1.20.1', changelog: '', newer: false },
]

function button(id: string): HTMLButtonElement {
  return document.querySelector(`[data-testid="${id}"]`) as HTMLButtonElement
}

describe('HelmChartUpgradeDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    planHelmOperation.mockReset().mockResolvedValue({ currentRevision: 4, denied: [], permissionsUnknown: false, blockedReason: '', removed: [], kept: [], gitopsOwner: '', timeoutSeconds: 300, fullRenderUnavailable: '' })
    listHelmSources.mockReset().mockResolvedValue({
      outboundEnabled: true, sources: [{ name: 'jetstack', kind: 'http', url: 'https://charts.jetstack.io', origin: 'server' }],
    })
    getHelmChartVersions.mockReset().mockResolvedValue([{ source: 'jetstack', error: '', versions }])
    previewHelmChartUpgrade.mockReset()
    runHelmOperation.mockReset()
    onDone.mockReset()
    document.body.innerHTML = ''
  })

  it('previews the asked version, then applies it with the source', async () => {
    previewHelmChartUpgrade.mockResolvedValueOnce({
      manifest: 'kind: B', defaultValuesFrom: 'a: 1\n', defaultValuesTo: 'b: 1\n', droppedValues: ['installCRDs'],
      appVersion: 'v1.21.0', denied: [], permissionsUnknown: false, applyErrors: [],
      hooks: [{
        name: 'startupapicheck', kind: 'Job', namespace: 'apps', path: '', events: ['post-install', 'post-upgrade'],
        weight: 1, deletePolicies: [], lastRun: { started: '', completed: '', phase: '' },
      }],
      chartDigest: 'sha256:abc', revision: 4, removedObjects: [], changedDefaults: [], moreChangedDefaults: 0,
    })
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: [] })
    const wrapper = mount(HelmChartUpgradeDialog, {
      props: { open: true, target, detail, initial: { source: 'jetstack', version: 'v1.21.0' }, onDone }, attachTo: document.body,
    })
    await flushPromises()
    expect(getHelmChartVersions).toHaveBeenCalledWith('cert-manager', 'v1.20.1', { home: '', sources: [] }, expect.any(AbortSignal))
    expect(document.body.textContent).toContain('helm repo add jetstack https://charts.jetstack.io')
    expect(document.body.textContent).toContain('helm upgrade web jetstack/cert-manager --version v1.21.0 -n apps -f values.yaml --reset-values --wait --timeout 300s')

    button('helm-upgrade-preview').click()
    await flushPromises()
    expect(previewHelmChartUpgrade).toHaveBeenCalledWith('c1', 'apps', 'web', 'jetstack', 'v1.21.0', detail.userValuesYaml)
    expect(document.querySelector('[data-testid="helm-upgrade-dropped"]')?.textContent).toContain('installCRDs')
    const hooks = document.querySelector('[data-testid="helm-preview-hooks"]')?.textContent ?? ''
    expect(hooks).toContain('This upgrade runs 1 hook')
    expect(hooks).toContain('post-upgrade')
    expect(hooks).not.toContain('post-install')
    expect(hooks).toContain('Job startupapicheck')
    expect(hooks).toContain('in apps')
    expect(document.querySelector('[data-testid="diff"]')?.textContent).toBe('kind: B')
    button('helm-upgrade-view-defaults').click()
    await flushPromises()
    expect(document.querySelector('[data-testid="diff"]')?.textContent).toBe('b: 1\n')

    button('helm-upgrade-apply').click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({
      kind: 'upgrade-chart', source: 'jetstack', chartVersion: 'v1.21.0', valuesYaml: detail.userValuesYaml,
      expectedRevision: 4, chartDigest: 'sha256:abc',
    })
    expect(document.body.textContent).toContain('Upgraded to cert-manager-v1.21.0.')
    expect(onDone).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('starts on the newest newer version and blocks Apply on refusals', async () => {
    previewHelmChartUpgrade.mockResolvedValueOnce({
      manifest: 'kind: B', defaultValuesFrom: '', defaultValuesTo: '', droppedValues: [], appVersion: '',
      denied: [], permissionsUnknown: false, applyErrors: ['CustomResourceDefinition certificates: forbidden'], hooks: [],
      removedObjects: [], changedDefaults: [], moreChangedDefaults: 0,
    })
    const wrapper = mount(HelmChartUpgradeDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    button('helm-upgrade-preview').click()
    await flushPromises()
    expect(previewHelmChartUpgrade.mock.calls[0][4]).toBe('v1.21.3')
    expect(document.querySelector('[data-testid="helm-preview-blocked"]')?.textContent).toContain('forbidden')
    expect(button('helm-upgrade-apply').disabled).toBe(true)
    wrapper.unmount()
  })

  it('waits for the checkbox on a grave delete and lists the changed defaults', async () => {
    const ns = { apiVersion: 'v1', kind: 'Namespace', namespace: '', name: 'extra', source: '', subchart: '', resourceType: 'namespaces' }
    previewHelmChartUpgrade.mockResolvedValueOnce({
      manifest: 'kind: B', defaultValuesFrom: '', defaultValuesTo: '', droppedValues: [], appVersion: '',
      denied: [], permissionsUnknown: false, applyErrors: [], hooks: [], chartDigest: 'sha256:abc', revision: 4,
      removedObjects: [{
        resource: ns, unreadable: false, crdObjects: 0, crdObjectsAtLeast: false, crdObjectsUnknown: false,
        namespacePods: 1, namespacePvcs: 0, namespaceUnknown: false, releaseNamespace: false, volumeLoss: '',
      }],
      changedDefaults: [{ path: 'extra.enabled', from: 'true', to: 'false' }], moreChangedDefaults: 2,
    })
    const wrapper = mount(HelmChartUpgradeDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    button('helm-upgrade-preview').click()
    await flushPromises()
    const defaults = document.querySelector('[data-testid="helm-changed-defaults"]')?.textContent ?? ''
    expect(defaults).toContain('extra.enabled')
    expect(defaults).toContain('2')
    expect(document.querySelector('[data-testid="helm-removed-cascade"]')?.textContent).toContain('1 pod')
    expect(button('helm-upgrade-apply').disabled).toBe(true)
    ;(document.querySelector('[data-testid="helm-removed-confirm"] button') as HTMLButtonElement).click()
    await flushPromises()
    expect(button('helm-upgrade-apply').disabled).toBe(false)
    wrapper.unmount()
  })

  it('offers no source whose chart of that name is another project\'s', async () => {
    getHelmChartVersions.mockResolvedValueOnce([{ source: 'jetstack', error: '', foreign: true, versions }])
    const wrapper = mount(HelmChartUpgradeDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-upgrade-no-source"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('says when no source holds the chart, naming the ones not read', async () => {
    getHelmChartVersions.mockResolvedValueOnce([{ source: 'jetstack', error: 'did not answer in time', versions: [] }])
    const wrapper = mount(HelmChartUpgradeDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-upgrade-no-source"]')).not.toBeNull()
    expect(document.querySelector('[data-testid="helm-upgrade-source-errors"]')?.textContent).toContain('jetstack (did not answer in time)')
    expect(button('helm-upgrade-preview').disabled).toBe(true)
    wrapper.unmount()
  })

  it('keeps the version choice when another source could not be read, and says nothing of it', async () => {
    getHelmChartVersions.mockResolvedValueOnce([
      { source: 'bitnami', error: 'asks for credentials (401)', versions: [] },
      { source: 'jetstack', error: '', versions },
    ])
    const wrapper = mount(HelmChartUpgradeDialog, { props: { open: true, target, detail }, attachTo: document.body })
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-upgrade-source-errors"]')).toBeNull()
    expect(document.body.textContent).toContain('From jetstack')
    expect(button('helm-upgrade-preview').disabled).toBe(false)
    wrapper.unmount()
  })
})
