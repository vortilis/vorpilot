/**
 * removedObjects — what an operation's preview or plan says it deletes
 * (HelmRemovedObject), in words: what each delete takes with it, and whether
 * the deletes are grave enough to ask for a confirmation before the run.
 *
 * Grave: a Namespace (everything in it goes), a CustomResourceDefinition with
 * objects or an unknown number of them (every object of its kind goes), a
 * claim whose volume is deleted with its data. An object VorPilot could not
 * read is left by Helm and asks for nothing.
 */
import type { HelmRemovedObject } from '@/services/adapters/types-helm'

function isCRD(o: HelmRemovedObject): boolean {
  return o.resource.kind === 'CustomResourceDefinition' && o.resource.apiVersion.startsWith('apiextensions.k8s.io/')
}

function isCore(o: HelmRemovedObject, kind: string): boolean {
  return o.resource.kind === kind && o.resource.apiVersion === 'v1'
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

/** What deleting o takes with it; '' when nothing beyond itself. */
export function cascadeText(o: HelmRemovedObject): string {
  if (o.unreadable) return 'VorPilot could not read it, so Helm leaves it.'
  if (isCRD(o)) {
    if (o.crdObjectsUnknown) return 'Deleting the CRD deletes every object of its kind; VorPilot could not count them.'
    if (o.crdObjectsAtLeast) return `Deleting the CRD deletes its ${o.crdObjects}+ objects.`
    return o.crdObjects > 0 ? `Deleting the CRD deletes its ${plural(o.crdObjects, 'object', 'objects')}.` : ''
  }
  if (isCore(o, 'Namespace')) {
    const records = o.releaseNamespace ? ' The release\'s own records go with it.' : ''
    if (o.namespaceUnknown) return `Deleting the namespace deletes everything in it; VorPilot could not count it.${records}`
    return `Deleting the namespace deletes everything in it (${plural(o.namespacePods, 'pod', 'pods')}, ` +
      `${plural(o.namespacePvcs, 'PVC', 'PVCs')}).${records}`
  }
  if (o.volumeLoss === 'deletes') return 'The volume and its data are deleted.'
  if (o.volumeLoss === 'may-delete') return 'The volume may be deleted with its data.'
  return ''
}

/** o's delete takes more than itself and cannot be undone. */
export function isGrave(o: HelmRemovedObject): boolean {
  if (o.unreadable) return false
  if (isCRD(o)) return o.crdObjects > 0 || o.crdObjectsAtLeast || o.crdObjectsUnknown
  return isCore(o, 'Namespace') || o.volumeLoss === 'deletes'
}

/** The run asks for a confirmation first: some delete is grave. */
export function needsConfirmation(objects: HelmRemovedObject[]): boolean {
  return objects.some(isGrave)
}
