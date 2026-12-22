/**
 * serviceAccountKinds.ts — the ServiceAccount create page's rules: the new
 * object, whether pods mount its API token, its image pull Secrets, and the
 * cloud identity its pods take (an annotation the cloud's webhook reads).
 * Pure.
 *
 * The API checks nothing of a ServiceAccount but its name. automount left out
 * means "mount" (the pod may still say otherwise). The deprecated `secrets`
 * list is left to Other fields.
 *
 * The identity is one annotation per cloud, written through the Annotations
 * rows (setMapKey), so a value typed there shows here and the
 * other way round. The cloud is guessed from the cluster's version (EKS and
 * GKE add their own suffix; AKS adds none).
 */
import { getAt, type Path } from './objectPath'
import { setMapKey, writeValue, type FormDoc } from './formDoc'
import { pushTargets } from './fieldPatterns'
import type { DocTarget } from '../composables/useCreateDoc'
import type { Owned } from './schemaView'

export const AUTOMOUNT_PATH: Path = ['automountServiceAccountToken']
export const PULL_SECRETS_PATH: Path = ['imagePullSecrets']
const ANNOTATIONS_PATH: Path = ['metadata', 'annotations']

/** What the hand-made sections own at the root (Other fields hang there). */
export const SERVICE_ACCOUNT_OWNED: Owned = { automountServiceAccountToken: true, imagePullSecrets: true }

export function initialServiceAccount(namespace: string): Record<string, unknown> {
  return { apiVersion: 'v1', kind: 'ServiceAccount', metadata: namespace ? { namespace } : {} }
}

// ─── the API token ──────────────────────────────────────────────────────────

export type Automount = 'default' | 'yes' | 'no'

export const AUTOMOUNT_CHOICES: readonly { value: Automount; label: string }[] = [
  { value: 'default', label: 'Default (yes)' },
  { value: 'yes', label: 'Yes' },
  { value: 'no', label: 'No' },
]

export function automountOf(object: Record<string, unknown>): Automount {
  const value = getAt(object, AUTOMOUNT_PATH)
  return value === true ? 'yes' : value === false ? 'no' : 'default'
}

export function setAutomount(doc: FormDoc, next: Automount): void {
  writeValue(doc, AUTOMOUNT_PATH, next === 'default' ? undefined : next === 'yes')
}

// ─── image pull Secrets ─────────────────────────────────────────────────────

export function pullSecretsOf(object: Record<string, unknown>): unknown[] {
  const list = getAt(object, PULL_SECRETS_PATH)
  return Array.isArray(list) ? list : []
}

/** The checks before any call: a pull Secret row needs its name. */
export function serviceAccountChecks(doc: FormDoc): Record<string, string> {
  const errors: Record<string, string> = {}
  pullSecretsOf(doc.object).forEach((entry, index) => {
    const name = (entry as { name?: unknown } | null)?.name
    if (typeof name !== 'string' || !name.trim()) errors[`imagePullSecrets[${index}].name`] = 'Required'
  })
  return errors
}

export function serviceAccountTargets<Tab extends string>(object: Record<string, unknown>, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, [], ['automountServiceAccountToken', 'imagePullSecrets', 'imagePullSecrets.*', 'imagePullSecrets.*.name'], tab)
  return out
}

// ─── cloud identity ─────────────────────────────────────────────────────────

export type Cloud = 'none' | 'aws' | 'gke' | 'azure'

export interface CloudIdentity {
  value: Exclude<Cloud, 'none'>
  label: string
  /** The annotation the cloud's webhook reads. */
  annotation: string
  field: string
  placeholder: string
  hint: string
}

export const CLOUD_IDENTITIES: readonly CloudIdentity[] = [
  {
    value: 'aws', label: 'AWS (IAM role for service accounts)', annotation: 'eks.amazonaws.com/role-arn',
    field: 'IAM role ARN', placeholder: 'arn:aws:iam::123456789012:role/my-role',
    hint: "The role's trust policy must allow this ServiceAccount through the cluster's OIDC provider.",
  },
  {
    value: 'gke', label: 'GKE Workload Identity', annotation: 'iam.gke.io/gcp-service-account',
    field: 'Google service account', placeholder: 'my-sa@my-project.iam.gserviceaccount.com',
    hint: 'The Google service account must grant roles/iam.workloadIdentityUser to this ServiceAccount.',
  },
  {
    value: 'azure', label: 'Azure Workload Identity', annotation: 'azure.workload.identity/client-id',
    field: 'Managed identity client ID', placeholder: '00000000-0000-0000-0000-000000000000',
    hint: 'Pods also need the label azure.workload.identity/use: "true", and the identity a federated credential for this ServiceAccount.',
  },
]

export const CLOUD_CHOICES: readonly { value: Cloud; label: string }[] = [
  { value: 'none', label: 'None' },
  ...CLOUD_IDENTITIES.map(({ value, label }) => ({ value, label })),
]

export function identityOf(cloud: Cloud): CloudIdentity | null {
  return CLOUD_IDENTITIES.find(identity => identity.value === cloud) ?? null
}

/** The cloud a cluster's version names: EKS "v1.30.4-eks-a737599", GKE "v1.30.5-gke.1014001"; AKS says nothing. */
export function guessCloud(version: string | undefined): Cloud {
  if (!version) return 'none'
  if (/-eks-/.test(version)) return 'aws'
  if (/-gke\./.test(version)) return 'gke'
  return 'none'
}

function annotationValue(object: Record<string, unknown>, key: string): string | undefined {
  const value = (getAt(object, ANNOTATIONS_PATH) as Record<string, unknown> | undefined)?.[key]
  return typeof value === 'string' ? value : undefined
}

/** The cloud whose annotation the object holds (the first one), or null. */
export function cloudInObject(object: Record<string, unknown>): Cloud | null {
  return CLOUD_IDENTITIES.find(identity => annotationValue(object, identity.annotation) !== undefined)?.value ?? null
}

export function identityValue(doc: FormDoc, cloud: Cloud): string {
  const identity = identityOf(cloud)
  return identity ? annotationValue(doc.object, identity.annotation) ?? '' : ''
}

/** Writes a cloud's annotation through the Annotations rows; an empty value removes it. */
export function setIdentityValue(doc: FormDoc, cloud: Cloud, value: string): void {
  const identity = identityOf(cloud)
  if (identity) setMapKey(doc, ANNOTATIONS_PATH, identity.annotation, value || undefined)
}

/** Another cloud: the value entered moves to its annotation. */
export function switchCloud(doc: FormDoc, from: Cloud, to: Cloud): void {
  const value = identityValue(doc, from)
  setIdentityValue(doc, from, '')
  if (value) setIdentityValue(doc, to, value)
}
