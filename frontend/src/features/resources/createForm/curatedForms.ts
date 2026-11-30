/**
 * curatedForms.ts — the hand-written create forms of the eight common kinds,
 * and the short form every other kind gets.
 *
 * Each curated form is written for one apiVersion (all v1 here): a cluster that
 * serves the kind under another version gets the short form instead, since the
 * field paths may not hold there. Required values Kubernetes would refuse
 * without (a container name, restartPolicy of a Job, pathType of an Ingress,
 * a selector matching the pod template) are set by default; the image is never
 * guessed.
 */
import type { CreateForm, DerivedValue, FormField, FormTarget, FormValues } from './fieldModel'

/** A Kubernetes object name; the server checks the kind-specific rules. */
const NAME_FIELD: FormField = {
  key: 'name', label: 'Name', kind: 'text', path: 'metadata.name', required: true, placeholder: 'my-app',
}
const NAMESPACE_FIELD: FormField = {
  key: 'namespace', label: 'Namespace', kind: 'text', path: 'metadata.namespace', required: true,
}
const LABELS_FIELD: FormField = {
  key: 'labels', label: 'Labels', kind: 'keyValue', path: 'metadata.labels',
}

/** Name, namespace (namespaced kinds only), labels — the head of every form. */
export function metadataFields(target: FormTarget): FormField[] {
  return target.namespaced ? [NAME_FIELD, NAMESPACE_FIELD, LABELS_FIELD] : [NAME_FIELD, LABELS_FIELD]
}

const objectName = (values: FormValues): string => String(values.name ?? '').trim()

function containerFields(prefix: string, extra: { ports?: boolean; command?: boolean }): FormField[] {
  const fields: FormField[] = [
    { key: 'image', label: 'Image', kind: 'text', path: `${prefix}.image`, required: true, placeholder: 'nginx:1.27' },
  ]
  if (extra.command) {
    fields.push(
      { key: 'command', label: 'Command', kind: 'stringList', path: `${prefix}.command`, hint: 'Overrides the image entrypoint' },
      { key: 'args', label: 'Arguments', kind: 'stringList', path: `${prefix}.args` },
    )
  }
  if (extra.ports) {
    fields.push({ key: 'ports', label: 'Container ports', kind: 'ports', path: `${prefix}.ports`, min: 1, max: 65535 })
  }
  fields.push({ key: 'env', label: 'Environment variables', kind: 'env', path: `${prefix}.env` })
  return fields
}

/** The container is named after the object: the API server requires a name. */
const containerName = (prefix: string): DerivedValue => ({ path: `${prefix}.name`, value: objectName, source: 'name' })

const restartPolicy = (path: string, options: string[], initial: string): FormField => ({
  key: 'restartPolicy', label: 'Restart policy', kind: 'select', path, options, initial,
})

const POD = 'spec.containers[0]'
const DEPLOYMENT = 'spec.template.spec.containers[0]'
const JOB = 'spec.template.spec.containers[0]'
const CRONJOB = 'spec.jobTemplate.spec.template.spec.containers[0]'
const INGRESS_PATH = 'spec.rules[0].http.paths[0]'

/** Curated fields after the metadata ones, and the derived values, by "group/Kind". */
const CURATED: Record<string, { version: string; fields: FormField[]; derived: DerivedValue[] }> = {
  '/Pod': {
    version: 'v1',
    fields: [
      ...containerFields(POD, { ports: true, command: true }),
      restartPolicy('spec.restartPolicy', ['Always', 'OnFailure', 'Never'], 'Always'),
    ],
    derived: [containerName(POD)],
  },
  'apps/Deployment': {
    version: 'v1',
    fields: [
      { key: 'replicas', label: 'Replicas', kind: 'number', path: 'spec.replicas', initial: '1', min: 0, max: 1000 },
      ...containerFields(DEPLOYMENT, { ports: true }),
    ],
    derived: [
      containerName(DEPLOYMENT),
      { path: 'spec.selector.matchLabels', value: values => ({ app: objectName(values) }), source: 'name' },
      { path: 'spec.template.metadata.labels', value: values => ({ app: objectName(values) }), source: 'name' },
    ],
  },
  'batch/Job': {
    version: 'v1',
    fields: [
      ...containerFields(JOB, { command: true }),
      { key: 'backoffLimit', label: 'Backoff limit', kind: 'number', path: 'spec.backoffLimit', min: 0, max: 100, hint: 'Retries before the Job fails' },
      restartPolicy('spec.template.spec.restartPolicy', ['Never', 'OnFailure'], 'Never'),
    ],
    derived: [containerName(JOB)],
  },
  'batch/CronJob': {
    version: 'v1',
    fields: [
      { key: 'schedule', label: 'Schedule', kind: 'text', path: 'spec.schedule', required: true, placeholder: '*/5 * * * *', hint: 'Cron format' },
      ...containerFields(CRONJOB, { command: true }),
      { key: 'concurrencyPolicy', label: 'Concurrency policy', kind: 'select', path: 'spec.concurrencyPolicy', options: ['Allow', 'Forbid', 'Replace'], initial: 'Allow' },
      restartPolicy('spec.jobTemplate.spec.template.spec.restartPolicy', ['Never', 'OnFailure'], 'Never'),
    ],
    derived: [containerName(CRONJOB)],
  },
  '/Service': {
    version: 'v1',
    fields: [
      { key: 'type', label: 'Type', kind: 'select', path: 'spec.type', options: ['ClusterIP', 'NodePort', 'LoadBalancer'], initial: 'ClusterIP' },
      { key: 'selector', label: 'Selector', kind: 'keyValue', path: 'spec.selector', hint: 'Labels of the pods that receive the traffic' },
      { key: 'port', label: 'Port', kind: 'number', path: 'spec.ports[0].port', required: true, min: 1, max: 65535 },
      { key: 'targetPort', label: 'Target port', kind: 'number', path: 'spec.ports[0].targetPort', min: 1, max: 65535, hint: 'Defaults to the port' },
    ],
    derived: [],
  },
  '/ConfigMap': {
    version: 'v1',
    fields: [{ key: 'data', label: 'Data', kind: 'keyValue', path: 'data', multilineValues: true }],
    derived: [],
  },
  '/Secret': {
    version: 'v1',
    fields: [
      {
        key: 'type', label: 'Type', kind: 'select', path: 'type', initial: 'Opaque',
        options: ['Opaque', 'kubernetes.io/basic-auth', 'kubernetes.io/ssh-auth', 'kubernetes.io/tls', 'kubernetes.io/dockerconfigjson'],
      },
      // stringData: the user types text, not base64.
      { key: 'data', label: 'Data', kind: 'keyValue', path: 'stringData', multilineValues: true, secret: true },
    ],
    derived: [],
  },
  'networking.k8s.io/Ingress': {
    version: 'v1',
    fields: [
      { key: 'ingressClassName', label: 'Ingress class', kind: 'text', path: 'spec.ingressClassName', hint: 'Empty: the cluster default' },
      { key: 'host', label: 'Host', kind: 'text', path: 'spec.rules[0].host', placeholder: 'app.example.com' },
      { key: 'path', label: 'Path', kind: 'text', path: `${INGRESS_PATH}.path`, initial: '/' },
      { key: 'pathType', label: 'Path type', kind: 'select', path: `${INGRESS_PATH}.pathType`, options: ['Prefix', 'Exact', 'ImplementationSpecific'], initial: 'Prefix' },
      { key: 'service', label: 'Service', kind: 'text', path: `${INGRESS_PATH}.backend.service.name`, required: true },
      { key: 'servicePort', label: 'Service port', kind: 'number', path: `${INGRESS_PATH}.backend.service.port.number`, required: true, min: 1, max: 65535 },
    ],
    derived: [],
  },
}

/**
 * The form for a target: the curated one when its kind and version match, the
 * short form (name, namespace, labels) otherwise.
 */
export function formFor(target: FormTarget): CreateForm {
  const curated = CURATED[`${target.group}/${target.kind}`]
  if (curated && curated.version === target.version) {
    return {
      curated: true,
      fields: [...metadataFields(target), ...curated.fields],
      derived: curated.derived,
      nameIsLabel: curated.derived.some(derived => derived.source === 'name'),
    }
  }
  return { curated: false, fields: metadataFields(target), derived: [] }
}
