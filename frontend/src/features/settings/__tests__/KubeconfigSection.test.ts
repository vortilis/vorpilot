/**
 * KubeconfigSection.test.ts — Desktop's choice of kubeconfig files: several
 * selected in the order picked (numbered), saved as that list on Apply; names
 * shared by the selected files named with the file that wins, Apply still
 * allowed; nothing selected falls back to the system default; a removed
 * custom file leaves the selection; a refused Apply shows Go's error.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import KubeconfigSection from '../KubeconfigSection.vue'

const GetKubeconfigSettings = vi.fn()
const KubeconfigConflicts = vi.fn()
const SetKubeconfigPaths = vi.fn()
const BrowseKubeconfigFile = vi.fn()
const AddCustomKubeconfigPath = vi.fn()
const RemoveCustomKubeconfigPath = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetKubeconfigSettings: () => GetKubeconfigSettings(),
  KubeconfigConflicts: (paths: string[]) => KubeconfigConflicts(paths),
  SetKubeconfigPaths: (paths: string[]) => SetKubeconfigPaths(paths),
  BrowseKubeconfigFile: () => BrowseKubeconfigFile(),
  AddCustomKubeconfigPath: (path: string) => AddCustomKubeconfigPath(path),
  RemoveCustomKubeconfigPath: (path: string) => RemoveCustomKubeconfigPath(path),
}))

const reloadApp = vi.fn()
vi.mock('@/composables/usePlatform', () => ({
  reloadApp: () => reloadApp(),
}))

const CONFIG = '/home/u/.kube/config'
const STAGING = '/home/u/.kube/staging.yaml'
const CUSTOM = '/work/k3s.yaml'

function settings(currentPaths: string[]) {
  return {
    currentPaths,
    defaultPath: CONFIG,
    envValue: '',
    files: [
      { path: CONFIG, name: 'config', exists: true, custom: false },
      { path: STAGING, name: 'staging.yaml', exists: true, custom: false },
      { path: CUSTOM, name: 'k3s.yaml', exists: true, custom: true },
    ],
  }
}

function el(id: string): HTMLElement | null {
  return document.querySelector(`[data-testid="${id}"]`)
}

async function toggle(name: string) {
  el(`kubeconfig-check-${name}`)!.click()
  await flushPromises()
}

function applyButton(): HTMLButtonElement {
  return el('kubeconfig-apply') as HTMLButtonElement
}

describe('KubeconfigSection', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    GetKubeconfigSettings.mockReset().mockResolvedValue(settings([]))
    KubeconfigConflicts.mockReset().mockResolvedValue([])
    SetKubeconfigPaths.mockReset().mockResolvedValue(undefined)
    BrowseKubeconfigFile.mockReset().mockResolvedValue('')
    AddCustomKubeconfigPath.mockReset().mockResolvedValue(undefined)
    RemoveCustomKubeconfigPath.mockReset().mockResolvedValue(undefined)
    reloadApp.mockReset().mockResolvedValue(undefined)
  })

  it('with nothing selected names the system default, and Apply waits for a change', async () => {
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()
    expect(el('kubeconfig-selection-hint')!.textContent).toContain(CONFIG)
    expect(document.querySelectorAll('[data-testid="kubeconfig-file"]')).toHaveLength(3)
    expect(applyButton().disabled).toBe(true)
    wrapper.unmount()
  })

  it('saves several files in the order they were picked, numbered, and restarts', async () => {
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()

    await toggle('staging.yaml')
    expect(el('kubeconfig-position-staging.yaml')).toBeNull() // one file: no numbers
    await toggle('config')
    expect(el('kubeconfig-position-staging.yaml')!.textContent!.trim()).toBe('1')
    expect(el('kubeconfig-position-config')!.textContent!.trim()).toBe('2')
    expect(KubeconfigConflicts).toHaveBeenLastCalledWith([STAGING, CONFIG])

    applyButton().click()
    await flushPromises()
    expect(SetKubeconfigPaths).toHaveBeenCalledWith([STAGING, CONFIG])
    expect(reloadApp).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('unchecking a file keeps the others in their order', async () => {
    GetKubeconfigSettings.mockResolvedValue(settings([CONFIG, STAGING, CUSTOM]))
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()
    expect(applyButton().disabled).toBe(true)

    await toggle('staging.yaml')
    expect(el('kubeconfig-position-config')!.textContent!.trim()).toBe('1')
    expect(el('kubeconfig-position-k3s.yaml')!.textContent!.trim()).toBe('2')
    expect(applyButton().disabled).toBe(false)

    // Checked again, it goes last.
    await toggle('staging.yaml')
    expect(el('kubeconfig-position-staging.yaml')!.textContent!.trim()).toBe('3')
    applyButton().click()
    await flushPromises()
    expect(SetKubeconfigPaths).toHaveBeenCalledWith([CONFIG, CUSTOM, STAGING])
    wrapper.unmount()
  })

  it('names shared names with the file that wins, and still allows Apply', async () => {
    KubeconfigConflicts.mockResolvedValue([
      { kind: 'context', name: 'default', files: [CUSTOM, CONFIG] },
      { kind: 'user', name: 'admin', files: [CUSTOM, CONFIG, STAGING] },
    ])
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()
    expect(el('kubeconfig-conflicts')).toBeNull()

    await toggle('k3s.yaml')
    expect(KubeconfigConflicts).not.toHaveBeenCalled() // one file: nothing to share
    await toggle('config')
    const items = Array.from(document.querySelectorAll('[data-testid="kubeconfig-conflict"]')).map(e => e.textContent!.replace(/\s+/g, ' ').trim())
    expect(items).toEqual([
      'context default: k3s.yaml wins over config',
      'user admin: k3s.yaml wins over config, staging.yaml',
    ])
    expect(applyButton().disabled).toBe(false)

    // Back to one file: the warning goes.
    await toggle('config')
    expect(el('kubeconfig-conflicts')).toBeNull()
    wrapper.unmount()
  })

  it('drops the answer to an older selection', async () => {
    let answerOld: (v: unknown) => void = () => {}
    KubeconfigConflicts
      .mockImplementationOnce(() => new Promise(resolve => { answerOld = resolve }))
      .mockResolvedValueOnce([])
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()

    await toggle('config')
    await toggle('staging.yaml') // asks, answer pending
    await toggle('k3s.yaml') // asks again, answered: no conflicts
    answerOld([{ kind: 'cluster', name: 'default', files: [CONFIG, STAGING] }])
    await flushPromises()
    expect(el('kubeconfig-conflicts')).toBeNull()
    wrapper.unmount()
  })

  it('Browse adds the file to the list and selects it last', async () => {
    const ADDED = '/work/new.yaml'
    GetKubeconfigSettings.mockResolvedValueOnce(settings([CONFIG]))
    GetKubeconfigSettings.mockResolvedValueOnce({
      ...settings([CONFIG]),
      files: [...settings([CONFIG]).files, { path: ADDED, name: 'new.yaml', exists: true, custom: true }],
    })
    BrowseKubeconfigFile.mockResolvedValue(ADDED)
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()

    el('kubeconfig-browse')!.click()
    await flushPromises()
    expect(AddCustomKubeconfigPath).toHaveBeenCalledWith(ADDED)
    expect(el('kubeconfig-position-new.yaml')!.textContent!.trim()).toBe('2')
    wrapper.unmount()
  })

  it('a removed custom file leaves the selection', async () => {
    GetKubeconfigSettings.mockResolvedValueOnce(settings([CUSTOM, CONFIG]))
    GetKubeconfigSettings.mockResolvedValueOnce({
      ...settings([CONFIG]),
      files: settings([]).files.filter(f => f.path !== CUSTOM),
    })
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()

    el('kubeconfig-remove-k3s.yaml')!.click()
    await flushPromises()
    expect(RemoveCustomKubeconfigPath).toHaveBeenCalledWith(CUSTOM)
    expect(el('kubeconfig-check-k3s.yaml')).toBeNull()
    // The saved selection lost it too, so nothing is left to apply.
    expect(applyButton().disabled).toBe(true)
    wrapper.unmount()
  })

  it('a refused Apply shows the error and does not restart', async () => {
    SetKubeconfigPaths.mockRejectedValue('file not found: /home/u/.kube/staging.yaml')
    const wrapper = mount(KubeconfigSection, { attachTo: document.body })
    await flushPromises()

    await toggle('staging.yaml')
    applyButton().click()
    await flushPromises()
    expect(el('kubeconfig-error')!.textContent).toContain('file not found')
    expect(reloadApp).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
