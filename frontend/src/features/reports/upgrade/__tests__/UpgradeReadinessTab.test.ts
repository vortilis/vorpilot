/**
 * UpgradeReadinessTab.test.ts — the Upgrade tab: checks on mount, shows the
 * first check running or failing, reads the target from ?target (falling back
 * and fixing the URL for one the report lacks, a kept report included), picks
 * a target without a new check, and shows the steps up to it, the target-free
 * findings, the add-ons' APIs apart, the counts, steps the platform does not
 * offer yet, the coverage, and the cases where there is nothing to pick.
 * Cards: blockers open, the rest folded, Expand all per section, evidence.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive, ref } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { UpgradeReport } from '@/services/adapters/types-upgrade'
import { sampleReport, thirdPartyComponent } from './upgradeFixtures'

const route = reactive({ params: { cluster: 'prod' }, query: {} as Record<string, string> })
const replace = vi.fn((to: { query: Record<string, string> }) => { route.query = to.query })
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace }) }))
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey: vi.fn() }) }))

const report = ref<UpgradeReport | null>(null)
const loading = ref(false)
const error = ref<string | null>(null)
const check = vi.fn(async () => {})
vi.mock('../useUpgradeReadiness', () => ({ useUpgradeReadiness: () => ({ report, loading, error, check }) }))
const saveFile = vi.fn(async () => true)
vi.mock('@/composables/useFileExport', () => ({ useFileExport: () => ({ saveFile }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ error: vi.fn(), success: vi.fn() }) }))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ getCluster: (id: string) => (id === 'prod' ? { name: 'Production', context: 'prod' } : undefined) }),
}))
const openExternal = vi.fn()
vi.mock('@/utils/openExternal', () => ({ openExternal: (url: string) => openExternal(url) }))

import UpgradeReadinessTab from '../UpgradeReadinessTab.vue'

// Each test's watchers end with it: no test leans on another's mount.
enableAutoUnmount(afterEach)

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  ChoiceMenu: {
    props: ['modelValue', 'options', 'name'],
    emits: ['update:modelValue'],
    template: `<div data-testid="target-menu" :data-value="modelValue">
      <button v-for="o in options" :key="o.value" :data-option="o.value" @click="$emit('update:modelValue', o.value)">{{ o.label }}</button>
    </div>`,
  },
  DropdownMenu: passthrough, DropdownMenuTrigger: passthrough, DropdownMenuContent: passthrough,
  DropdownMenuItem: { emits: ['click'], template: '<button v-bind="$attrs" @click="$emit(\'click\')"><slot /></button>' },
  MarkdownExportDialog: {
    name: 'MarkdownExportDialog',
    props: ['open', 'title', 'text', 'fileName'],
    emits: ['update:open'],
    template: '<div v-if="open" data-testid="export-dialog" :data-file="fileName">{{ text }}<button data-testid="export-close" @click="$emit(\'update:open\', false)" /></div>',
  },
}

function mountTab() {
  return mount(UpgradeReadinessTab, { global: { stubs } })
}

describe('UpgradeReadinessTab', () => {
  beforeEach(() => {
    report.value = null
    loading.value = false
    error.value = null
    route.query = {}
    replace.mockClear()
    check.mockClear()
  })

  it('checks on mount and shows the first check running', () => {
    loading.value = true
    const wrapper = mountTab()
    expect(check).toHaveBeenCalledWith()
    expect(wrapper.find('[data-testid="upgrade-loading"]').exists()).toBe(true)
  })

  it('offers Retry when the first check fails', async () => {
    error.value = 'cluster unreachable'
    const wrapper = mountTab()
    expect(wrapper.find('[data-testid="upgrade-error"]').text()).toContain('cluster unreachable')
    await wrapper.find('[data-testid="upgrade-error"] button').trigger('click')
    expect(check).toHaveBeenLastCalledWith(true)
  })

  it('shows the next minor by default: its step, the target-free findings, the add-ons apart, the counts', async () => {
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    expect(wrapper.find('[data-testid="target-menu"]').attributes('data-value')).toBe('1.32')
    expect(wrapper.find('[data-testid="upgrade-step-1.32"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upgrade-step-1.33"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="upgrade-general"] [data-severity]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="upgrade-addons"]').text()).toContain('Widget example.com/v1beta1')
    const summary = wrapper.find('[data-testid="upgrade-summary"]').text()
    expect(summary).toContain('1 blocker')
    expect(summary).toContain('2 warnings')
    expect(summary).toContain('2 more findings in later versions')
    expect(wrapper.find('[data-testid="upgrade-support"]').text()).toContain('Amazon EKS 1.32')
    expect(wrapper.find('[data-testid="upgrade-coverage"]').text()).toContain('No access')
    expect(replace).not.toHaveBeenCalled()
  })

  it('opens blockers and folds the rest; Expand all opens a section', async () => {
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    const step = wrapper.find('[data-testid="upgrade-step-1.32"]')
    const cards = () => step.findAll('[data-severity]')
    expect(cards().map(c => [c.attributes('data-severity'), c.attributes('data-open')])).toEqual([
      ['blocker', 'true'], ['warning', 'false'],
    ])
    expect(cards()[0].find('[data-testid="upgrade-finding-evidence"]').text()).toContain('WATCH 7')
    // An image reference without spaces wraps inside the card, not over the next one.
    expect(cards()[0].classes()).toEqual(expect.arrayContaining(['min-w-0', 'wrap-anywhere']))
    expect(cards()[1].find('[data-testid="upgrade-finding-body"]').exists()).toBe(false)

    await cards()[1].find('[data-testid="upgrade-finding-toggle"]').trigger('click')
    expect(cards()[1].attributes('data-open')).toBe('true')
    const toggleAll = step.find('[data-testid="upgrade-section-toggle-all"]')
    expect(toggleAll.text()).toBe('Collapse all')
    await toggleAll.trigger('click')
    expect(cards().map(c => c.attributes('data-open'))).toEqual(['false', 'false'])
    await toggleAll.trigger('click')
    expect(cards().map(c => c.attributes('data-open'))).toEqual(['true', 'true'])
  })

  it('keeps what the user opened when the target changes', async () => {
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    const warning = () => wrapper.find('[data-testid="upgrade-step-1.32"] [data-severity="warning"]')
    await warning().find('[data-testid="upgrade-finding-toggle"]').trigger('click')
    expect(warning().attributes('data-open')).toBe('true')
    await wrapper.find('[data-option="1.33"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="upgrade-step-1.33"]').exists()).toBe(true)
    expect(warning().attributes('data-open')).toBe('true')
  })

  it('reads the target from the link and marks a step the platform does not offer', async () => {
    route.query = { target: '1.34' }
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    expect(wrapper.findAll('[data-testid^="upgrade-step-"]')).toHaveLength(3)
    expect(wrapper.find('[data-testid="upgrade-step-1.34"]').text()).toContain('Not available on Amazon EKS yet')
  })

  it('falls back from a target the report lacks and fixes the URL, a kept report too', async () => {
    route.query = { target: '1.40' }
    report.value = sampleReport()
    mountTab()
    await flushPromises()
    expect(replace).toHaveBeenCalledWith({ query: { target: '1.32' } })
  })

  it('picks a target without a new check', async () => {
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    check.mockClear()
    await wrapper.find('[data-option="1.33"]').trigger('click')
    expect(replace).toHaveBeenCalledWith({ query: { target: '1.33' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="upgrade-step-1.33"]').exists()).toBe(true)
    expect(check).not.toHaveBeenCalled()
  })

  it('shows the components for the picked target, a version it could not read as unknown', async () => {
    report.value = sampleReport()
    const wrapper = mountTab()
    await flushPromises()
    const table = () => wrapper.find('[data-testid="upgrade-components"]')
    const coredns = () => table().find('[data-component="coredns"]')
    expect(table().text()).toContain('For 1.32')
    expect(coredns().text()).toContain('v1.11.1-eksbuild.3')
    expect(coredns().text()).toContain('EKS add-on')
    expect(coredns().text()).toContain('Runs')
    const proxy = table().find('[data-component="kube-proxy"]')
    expect(proxy.text()).toContain('unknown')
    expect(proxy.text()).toContain('The image is named by digest alone: its version is unknown.')
    expect(proxy.text()).toContain('By hand or another tool')
    expect(table().text()).toContain('Default now')

    await wrapper.find('[data-option="1.33"]').trigger('click')
    await flushPromises()
    expect(coredns().text()).toContain('Does not run')
    expect(coredns().text()).toContain('Update to v1.12.1-eksbuild.2 before the control plane upgrade to 1.33')
  })

  it('shows a third-party component: Not declared, where its version came from, its source opened outside', async () => {
    report.value = sampleReport({ components: [thirdPartyComponent()] })
    const wrapper = mountTab()
    await flushPromises()
    await wrapper.find('[data-option="1.33"]').trigger('click')
    await flushPromises()
    const table = wrapper.find('[data-testid="upgrade-components"]')
    expect(table.text()).not.toContain('Default now')
    const row = table.find('[data-component="cert-manager"]')
    expect(row.text()).toContain('v1.15.3')
    expect(row.text()).toContain('The version is the Helm chart\'s appVersion.')
    expect(row.text()).toContain('Not declared')
    expect(row.text()).toContain('Update to 1.17 (its newest patch) before the control plane upgrade to 1.33')
    const link = row.find('[data-testid="upgrade-component-source"]')
    expect(link.attributes('href')).toBe('https://cert-manager.io/docs/releases/')
    await link.trigger('click')
    expect(openExternal).toHaveBeenCalledWith('https://cert-manager.io/docs/releases/')

    // Only an https page is linked.
    report.value = sampleReport({ components: [{ ...thirdPartyComponent(), source: 'javascript:alert(1)' }] })
    await flushPromises()
    expect(wrapper.find('[data-testid="upgrade-component-source"]').exists()).toBe(false)
  })

  it('without a target the components show what is there, no status or action', () => {
    report.value = sampleReport({ steps: [] })
    const table = mountTab().find('[data-testid="upgrade-components"]')
    expect(table.exists()).toBe(true)
    expect(table.text()).not.toContain('Action')
    expect(table.text()).not.toContain('For ')
  })

  it('shows no components section without components or when the check does not apply', () => {
    report.value = sampleReport({ components: [] })
    expect(mountTab().find('[data-testid="upgrade-components-section"]').exists()).toBe(false)
    report.value = sampleReport({ notApplicable: 'OpenShift upgrades go through its own update channels and checks.' })
    expect(mountTab().find('[data-testid="upgrade-components-section"]').exists()).toBe(false)
  })

  it('rechecks on demand and keeps a failed recheck apart from the report', async () => {
    report.value = sampleReport()
    error.value = 'too many upgrade checks are running'
    const wrapper = mountTab()
    await wrapper.find('[data-testid="upgrade-recheck"]').trigger('click')
    expect(check).toHaveBeenLastCalledWith(true)
    expect(wrapper.find('[data-testid="upgrade-recheck-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upgrade-summary"]').exists()).toBe(true)
  })

  it('says when the check does not apply', () => {
    report.value = sampleReport({ notApplicable: 'OpenShift upgrades go through its own update channels and checks.' })
    const wrapper = mountTab()
    expect(wrapper.find('[data-testid="upgrade-not-applicable"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upgrade-summary"]').exists()).toBe(false)
  })

  it('says when no newer version is known', () => {
    report.value = sampleReport({ steps: [] })
    const wrapper = mountTab()
    expect(wrapper.find('[data-testid="upgrade-no-target"]').text()).toContain('2026-12-13')
    expect(wrapper.find('[data-testid="target-menu"]').exists()).toBe(false)
  })

  it('marks old built-in data', () => {
    report.value = sampleReport({ dataDate: '2020-01-01' })
    const wrapper = mountTab()
    expect(wrapper.find('[data-testid="upgrade-data-date"]').text()).toContain('may be out of date')
  })

  it('shows the whole report as Markdown, made when asked and dropped on close', async () => {
    report.value = sampleReport()
    route.query = { target: '1.33' }
    const wrapper = mountTab()
    await flushPromises()
    expect(wrapper.find('[data-testid="export-dialog"]').exists()).toBe(false)
    await wrapper.get('[data-testid="upgrade-export-view"]').trigger('click')
    const shown = wrapper.get('[data-testid="export-dialog"]')
    expect(shown.text()).toContain('# Upgrade readiness: Production')
    expect(shown.text()).toContain('## 1.32 → 1.33 (target)')
    expect(shown.text()).toContain('## 1.33 → 1.34')
    expect(shown.attributes('data-file')).toMatch(/^upgrade-readiness-Production-1\.31-\d{8}-\d{6}\.md$/)
    await wrapper.get('[data-testid="export-close"]').trigger('click')
    const dialog = wrapper.findComponent({ name: 'MarkdownExportDialog' })
    expect(dialog.props('open')).toBe(false)
    expect(dialog.props('text'), 'the text is dropped with the dialog').toBe('')
  })

  it('offers no export without a report, and closes it when the report goes', async () => {
    loading.value = true
    const wrapper = mountTab()
    expect(wrapper.find('[data-testid="upgrade-export"]').exists()).toBe(false)
    loading.value = false
    report.value = sampleReport()
    await flushPromises()
    await wrapper.get('[data-testid="upgrade-export-view"]').trigger('click')
    expect(wrapper.find('[data-testid="export-dialog"]').exists()).toBe(true)
    report.value = null
    await flushPromises()
    expect(wrapper.find('[data-testid="export-dialog"]').exists()).toBe(false)
  })

  it('saves the whole report as a Markdown file', async () => {
    report.value = sampleReport()
    saveFile.mockClear()
    const wrapper = mountTab()
    await flushPromises()
    await wrapper.get('[data-testid="upgrade-export-save"]').trigger('click')
    expect(saveFile).toHaveBeenCalledTimes(1)
    const [name, text, titles] = saveFile.mock.calls[0] as unknown as [string, () => string, { done: string }]
    expect(name).toMatch(/^upgrade-readiness-Production-1\.31-/)
    expect(text()).toContain('- Cluster: Production (`prod`)')
    expect(titles.done).toBe('Saved the report as Markdown')
  })

  it('dates the data by the older of the support data and the rules', () => {
    report.value = sampleReport({ rulesDate: '2020-01-01' })
    const wrapper = mountTab()
    const date = wrapper.find('[data-testid="upgrade-data-date"]').text()
    expect(date).toContain('Data as of 2020-01-01')
    expect(date).toContain('may be out of date')
  })
})
