/**
 * useIngressForm.ts — the state of the Ingress create page: the shared form
 * state (useCreateDoc) with the Ingress's rules over it (ingressKinds.ts),
 * and the ports of the Services its backends name (read once per Service,
 * useObjectRead: offered as the port's choices, and a warning when the port
 * picked is not one of them).
 *
 * Every field of the Ingress spec has a hand-made section, so the page has no
 * Other fields; the schema is not asked for. A backend's resource is drawn by
 * hand too. The Service name rule follows the cluster's version (a DNS label
 * from 1.36).
 */
import { useCreateDoc, metaTargets, type PageFormOptions } from './useCreateDoc'
import { useObjectRead, type ReadEntry } from './useObjectRead'
import { RELAXED_SERVICE_NAME_MINOR, requiredSubdomainError } from '../createForm/objectNames'
import { atLeast } from '../createForm/workloadKinds'
import { ingressChecks, ingressTargets, initialIngress, servicePorts, type ServicePortFact } from '../createForm/ingressKinds'

type Tab = 'main'

/** The reads of backend Services' ports, as the backend editors use them. */
export interface ServicePortReads {
  entry(resourceType: string, name: string): ReadEntry<ServicePortFact[]> | undefined
  load(resourceType: string, name: string): Promise<unknown>
}

export function useIngressForm(options: PageFormOptions) {
  const relaxedNames = () => atLeast(options.clusterVersion?.(), RELAXED_SERVICE_NAME_MINOR)

  const form = useCreateDoc<Tab>(
    {
      clusterId: options.clusterId, target: options.target, withSchema: false,
      initial: initialIngress(options.namespace),
    },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...ingressTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => ingressChecks(doc.object, relaxedNames()),
    }),
  )

  /** The ports of the Services the backends name; read when a backend's port is first chosen. */
  const servicePortReads: ServicePortReads = useObjectRead<ServicePortFact[]>(
    options.clusterId, form.namespace, (_, object) => servicePorts(object), () => [],
  )

  return { ...form, servicePortReads }
}

export type IngressForm = ReturnType<typeof useIngressForm>
