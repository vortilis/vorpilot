/**
 * upgradeView.test.ts — the report seen for a target: targets oldest first, an
 * unknown or missing target falls back to the next minor, the steps stop at
 * the target with the rest counted as later, target-free findings always
 * count, old built-in data is marked, and a component's status and action
 * for the target.
 */
import { describe, expect, it } from 'vitest'
import type { UpgradeComponent } from '@/services/adapters/types-upgrade'
import {
  CHECK_TITLES, COMPONENT_STATUS_LABELS, componentAction, componentView, dataAsOf, isStale, openByDefault, resolveTarget, targetsOf, viewOf,
} from '../upgradeView'
import { finding, sampleComponents, sampleReport, thirdPartyComponent } from './upgradeFixtures'

describe('upgradeView', () => {
  it('lists the targets and resolves the requested one', () => {
    const report = sampleReport()
    expect(targetsOf(report)).toEqual(['1.32', '1.33', '1.34'])
    expect(resolveTarget(report, '1.33')).toBe('1.33')
    expect(resolveTarget(report, '1.40')).toBe('1.32')
    expect(resolveTarget(report, undefined)).toBe('1.32')
    expect(resolveTarget(sampleReport({ steps: [] }), '1.32')).toBeNull()
  })

  it('shows the steps up to the target, the add-ons apart, and counts the rest as later', () => {
    const view = viewOf(sampleReport(), '1.33')
    expect(view.steps.map((s) => s.step.to)).toEqual(['1.32', '1.33'])
    expect(view.steps[0].findings.map((f) => f.title)).toEqual(['blocker 1.32', 'warning 1.32 second'])
    expect(view.general).toHaveLength(1)
    expect(view.addons.map((f) => f.check)).toEqual(['addon-apis'])
    expect(view.counts).toEqual({ blocker: 1, warning: 2, info: 2 })
    expect(view.later).toBe(1)
  })

  it("puts an add-on API finding due before the upgrade (a provider's CRD) with the general findings", () => {
    const provider = finding('', 'info', { check: 'addon-apis', title: 'provider CRD', timing: 'before-control-plane' })
    const view = viewOf(sampleReport({ findings: [...sampleReport().findings, provider] }), '1.33')
    expect(view.general.map((f) => f.title)).toContain('provider CRD')
    expect(view.addons.map((f) => f.title)).not.toContain('provider CRD')
  })

  it('without a target shows only what does not depend on one', () => {
    const view = viewOf(sampleReport({ steps: [] }), null)
    expect(view.steps).toEqual([])
    expect(view.counts.warning).toBe(1)
    expect(view.counts.info).toBe(1)
  })

  it('opens blockers by default only', () => {
    expect(openByDefault(finding('1.32', 'blocker'))).toBe(true)
    expect(openByDefault(finding('1.32', 'warning'))).toBe(false)
    expect(openByDefault(finding('', 'info'))).toBe(false)
  })

  it('marks built-in data older than the limit', () => {
    expect(isStale('2026-12-13', new Date('2027-03-01T00:00:00Z'))).toBe(false)
    expect(isStale('2026-12-13', new Date('2027-05-01T00:00:00Z'))).toBe(true)
    expect(isStale('not a date', new Date())).toBe(false)
  })

  it('dates the built-in data by its older part', () => {
    expect(dataAsOf({ dataDate: '2026-12-13', rulesDate: '2026-11-02' })).toBe('2026-11-02')
    expect(dataAsOf({ dataDate: '2026-10-01', rulesDate: '2026-11-02' })).toBe('2026-10-01')
    expect(dataAsOf({ dataDate: '2026-12-13', rulesDate: '' })).toBe('2026-12-13')
  })

  it('titles the node, volume and component checks', () => {
    for (const check of ['kube-proxy-mode', 'node-runtime', 'node-cgroup', 'node-os', 'volume-plugins', 'components']) {
      expect(CHECK_TITLES[check]).toBeTruthy()
    }
  })

  it('reads a component for a target: the first step it does not run on, else the last update', () => {
    const [coredns, proxy] = sampleComponents()
    expect(componentView(coredns, '1.32')).toMatchObject({ status: 'ok', action: '' })
    expect(componentView(coredns, '1.34')).toMatchObject({
      status: 'incompatible', action: 'Update to v1.12.1-eksbuild.2 before the control plane upgrade to 1.33',
    })
    expect(componentView(proxy, '1.33')).toMatchObject({ status: 'unknown', action: '' })
    expect(componentView(coredns, null)).toMatchObject({ status: null, action: '' })

    const following: UpgradeComponent = {
      ...proxy, steps: [
        { to: '1.32', status: 'update', wanted: 'v1.32.0-eksbuild.2', timing: 'after-control-plane' },
        { to: '1.33', status: 'update', wanted: 'v1.33.0-eksbuild.2', timing: 'after-control-plane' },
      ],
    }
    expect(componentView(following, '1.33').action).toBe('Update to v1.33.0-eksbuild.2 after the control plane upgrade to 1.33')
    expect(componentAction({ to: '1.35', status: 'incompatible', wanted: 'v2.0.0', timing: 'after-control-plane' }))
      .toBe('Update to v2.0.0 right after the control plane upgrade to 1.35')
    expect(componentAction({ to: '1.35', status: 'incompatible', wanted: '', timing: '' })).toBe('')
  })

  it('reads a third-party component: not declared, worse than an update, better than does not run', () => {
    const cm = thirdPartyComponent()
    expect(componentView(cm, '1.34')).toMatchObject({
      status: 'not-declared', action: 'Update to 1.17 (its newest patch) before the control plane upgrade to 1.33',
    })
    const mixed: UpgradeComponent = {
      ...cm, steps: [
        { to: '1.32', status: 'update', wanted: '1.32', timing: 'after-control-plane' },
        { to: '1.33', status: 'not-declared', wanted: '', timing: '' },
        { to: '1.34', status: 'incompatible', wanted: '2.0', timing: 'before-control-plane' },
      ],
    }
    expect(componentView(mixed, '1.34')).toMatchObject({
      status: 'incompatible', action: 'Update to 2.0 (its newest patch) before the control plane upgrade to 1.34',
    })
    expect(COMPONENT_STATUS_LABELS['not-declared']).toBe('Not declared')
  })

  it('a version ahead of the cluster: the step with something to do speaks, else the last action', () => {
    const ahead: UpgradeComponent = {
      ...thirdPartyComponent(), steps: [
        { to: '1.30', status: 'not-declared', wanted: '', timing: '' },
        { to: '1.31', status: 'ok', wanted: '', timing: '' },
        { to: '1.36', status: 'not-declared', wanted: '1.21', timing: 'before-control-plane' },
      ],
    }
    expect(componentView(ahead, '1.30')).toMatchObject({ status: 'not-declared', action: '' })
    expect(componentView(ahead, '1.36')).toMatchObject({
      status: 'not-declared', action: 'Update to 1.21 (its newest patch) before the control plane upgrade to 1.36',
    })
    // cluster-autoscaler ahead of the first step, behind the last.
    const autoscaler: UpgradeComponent = {
      ...thirdPartyComponent(), steps: [
        { to: '1.35', status: 'not-declared', wanted: '', timing: '' },
        { to: '1.36', status: 'ok', wanted: '', timing: '' },
        { to: '1.37', status: 'update', wanted: '1.37', timing: 'after-control-plane' },
      ],
    }
    expect(componentView(autoscaler, '1.37')).toMatchObject({
      status: 'not-declared', action: 'Update to 1.37 (its newest patch) after the control plane upgrade to 1.37',
    })
    expect(componentAction({ to: '1.33', status: 'incompatible', wanted: 'v1.12.1-eksbuild.2', timing: '' }))
      .toBe('Update to v1.12.1-eksbuild.2 before the control plane upgrade to 1.33')
  })
})
