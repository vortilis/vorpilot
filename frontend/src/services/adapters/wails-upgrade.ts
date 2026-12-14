/**
 * wails-upgrade.ts — UpgradeService for WailsAdapter: the Go binding already
 * answers in the shared shape (desktop/backend/upgrade.go); this narrows its
 * generated class to the shared type.
 */
import { CheckUpgradeReadiness } from '../../../wailsjs/go/backend/ScoutBackend'
import type { UpgradeReport } from './types-upgrade'

export async function checkUpgradeReadiness(clusterId: string): Promise<UpgradeReport> {
  return (await CheckUpgradeReadiness(clusterId)) as unknown as UpgradeReport
}
