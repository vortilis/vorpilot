/**
 * cloudTargets.ts — the files Add from cloud and a sync write new clusters
 * into, as the person chooses between them (Go's cloudTargetPath).
 */
import type { WizardTarget } from './cloudWizardStore'

export const CLOUD_TARGETS: { value: WizardTarget; path: string; detail: string }[] = [
  { value: 'own', path: '~/.kube/vorpilot-discovery-vendors.yaml', detail: 'a file of its own, added to the files VorPilot uses' },
  { value: 'default', path: '~/.kube/config', detail: 'the default kubeconfig, where kubectl looks first' },
]
