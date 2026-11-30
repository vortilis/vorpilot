/**
 * buildManifest.test.ts — create-form model: every curated kind
 * builds the object Kubernetes expects, empty optional values are left out,
 * YAML 1.1 values stay strings, Secret data goes to stringData and is masked in
 * the preview only, the short form serves any other kind (and a curated kind
 * under another version), checks run before the dry-run, and server causes
 * find their field by path.
 */
import { describe, it, expect } from 'vitest'
import { formFor } from '../curatedForms'
import { buildManifest, buildObject, fieldForCause, MASK, validateForm } from '../buildManifest'
import { initialValues, parsePath, setPath, type CreateForm, type FormTarget, type FormValues } from '../fieldModel'
import { parseManifest } from '@/lib/manifestYaml'

const t = (group: string, kind: string, namespaced = true, version = 'v1'): FormTarget => ({ group, version, kind, namespaced })

function build(target: FormTarget, overrides: FormValues) {
  const form = formFor(target)
  const values = { ...initialValues(form), ...overrides }
  return { form, values, object: buildObject(form, target, values) }
}

describe('curated forms', () => {
  it('Pod: container named after the object, empty lists left out', () => {
    const { object } = build(t('', 'Pod'), { name: 'web', namespace: 'team-a', image: 'nginx:1.27', ports: ['80', ''] })
    expect(object).toEqual({
      apiVersion: 'v1', kind: 'Pod',
      metadata: { name: 'web', namespace: 'team-a' },
      spec: { containers: [{ name: 'web', image: 'nginx:1.27', ports: [{ containerPort: 80 }] }], restartPolicy: 'Always' },
    })
  })

  it('Deployment: selector and template labels match, replicas is a number', () => {
    const { object } = build(t('apps', 'Deployment'), {
      name: 'api', namespace: 'ns', image: 'api:1', replicas: '3', env: [{ key: 'MODE', value: 'prod' }],
    })
    expect(object).toMatchObject({
      apiVersion: 'apps/v1', kind: 'Deployment',
      spec: {
        replicas: 3,
        selector: { matchLabels: { app: 'api' } },
        template: {
          metadata: { labels: { app: 'api' } },
          spec: { containers: [{ name: 'api', image: 'api:1', env: [{ name: 'MODE', value: 'prod' }] }] },
        },
      },
    })
  })

  it('Job and CronJob carry the restartPolicy Kubernetes requires', () => {
    const job = build(t('batch', 'Job'), { name: 'once', namespace: 'ns', image: 'busybox', command: ['sh', '-c', 'date'] }).object
    expect(job).toMatchObject({ spec: { template: { spec: { restartPolicy: 'Never', containers: [{ name: 'once', command: ['sh', '-c', 'date'] }] } } } })
    const cron = build(t('batch', 'CronJob'), { name: 'tick', namespace: 'ns', image: 'busybox', schedule: '*/5 * * * *' }).object
    expect(cron).toMatchObject({
      spec: {
        schedule: '*/5 * * * *', concurrencyPolicy: 'Allow',
        jobTemplate: { spec: { template: { spec: { restartPolicy: 'Never', containers: [{ name: 'tick' }] } } } },
      },
    })
  })

  it('Service, ConfigMap and Ingress', () => {
    expect(build(t('', 'Service'), { name: 's', namespace: 'ns', port: '80', selector: [{ key: 'app', value: 'web' }] }).object)
      .toMatchObject({ spec: { type: 'ClusterIP', selector: { app: 'web' }, ports: [{ port: 80 }] } })
    expect(build(t('', 'ConfigMap'), { name: 'c', namespace: 'ns', data: [{ key: 'a.conf', value: 'x\ny' }] }).object)
      .toMatchObject({ data: { 'a.conf': 'x\ny' } })
    expect(build(t('networking.k8s.io', 'Ingress'), { name: 'i', namespace: 'ns', service: 'web', servicePort: '8080' }).object)
      .toMatchObject({
        spec: { rules: [{ http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: 'web', port: { number: 8080 } } } }] } }] },
      })
  })

  it('Secret: text values in stringData, masked in the preview only', () => {
    const target = t('', 'Secret')
    const { form, values, object } = build(target, { name: 'db', namespace: 'ns', data: [{ key: 'password', value: 'hunter2' }] })
    expect(object).toMatchObject({ type: 'Opaque', stringData: { password: 'hunter2' } })
    const preview = buildManifest(form, target, values, { mask: true })
    expect(preview).not.toContain('hunter2')
    expect(preview).toContain(MASK)
  })

  it('every hand-written path parses', () => {
    const paths = (form: CreateForm) => [...form.fields.map(f => f.path), ...form.derived.map(d => d.path)]
    for (const [group, kind] of [['', 'Pod'], ['apps', 'Deployment'], ['batch', 'Job'], ['batch', 'CronJob'], ['', 'Service'], ['', 'ConfigMap'], ['', 'Secret'], ['networking.k8s.io', 'Ingress']]) {
      const form = formFor(t(group, kind))
      expect(form.curated, `${group}/${kind}`).toBe(true)
      for (const path of paths(form)) expect(() => parsePath(path), `${group}/${kind} ${path}`).not.toThrow()
    }
  })
})

describe('short form', () => {
  it('serves any other kind: apiVersion, kind, metadata', () => {
    const target = t('zoo.example.com', 'Mouse')
    const { form, object } = build(target, { name: 'm', namespace: 'ns', labels: [{ key: 'team', value: 'a' }] })
    expect(form.curated).toBe(false)
    expect(object).toEqual({ apiVersion: 'zoo.example.com/v1', kind: 'Mouse', metadata: { name: 'm', namespace: 'ns', labels: { team: 'a' } } })
  })

  it('has no namespace for a cluster-scoped kind', () => {
    const form = formFor(t('', 'Namespace', false))
    expect(form.fields.map(f => f.key)).toEqual(['name', 'labels'])
  })

  it('replaces a curated form when the cluster serves another version', () => {
    expect(formFor(t('networking.k8s.io', 'Ingress', true, 'v1beta1')).curated).toBe(false)
  })
})

describe('YAML', () => {
  it('keeps YAML 1.1 lookalikes as strings', () => {
    const target = t('', 'ConfigMap')
    const form = formFor(target)
    const yaml = buildManifest(form, target, {
      ...initialValues(form), name: 'c', namespace: 'ns',
      data: [{ key: 'flag', value: 'yes' }, { key: 'switch', value: 'on' }, { key: 'mode', value: '0644' }],
    })
    expect((parseManifest(yaml) as { data: Record<string, unknown> }).data).toEqual({ flag: 'yes', switch: 'on', mode: '0644' })
  })
})

describe('validateForm', () => {
  it('requires the required fields and checks names, numbers, ports and keys', () => {
    const target = t('apps', 'Deployment')
    const form = formFor(target)
    const errors = validateForm(form, {
      ...initialValues(form), name: 'Bad_Name', namespace: '', replicas: '1.5', ports: ['80', '70000'],
      env: [{ key: 'A', value: '1' }, { key: 'A', value: '2' }],
    })
    expect(errors).toMatchObject({
      name: expect.stringContaining('Lowercase'),
      namespace: 'Required',
      image: 'Required',
      replicas: 'Must be a whole number',
      ports: expect.stringContaining('70000'),
      env: 'Keys must be unique',
    })
  })

  it('accepts a complete form', () => {
    const target = t('', 'Pod')
    const form = formFor(target)
    expect(validateForm(form, { ...initialValues(form), name: 'web-v2', namespace: 'ns', image: 'nginx' })).toEqual({})
  })

  it('needs a label-shaped name when the name also names a container', () => {
    const pod = formFor(t('', 'Pod'))
    expect(validateForm(pod, { ...initialValues(pod), name: 'web.v2', namespace: 'ns', image: 'nginx' }).name)
      .toContain('Lowercase letters, digits and "-"')
    expect(validateForm(pod, { ...initialValues(pod), name: 'a'.repeat(64), namespace: 'ns', image: 'nginx' }).name)
      .toBe('At most 63 characters')
    const configMap = formFor(t('', 'ConfigMap'))
    expect(validateForm(configMap, { ...initialValues(configMap), name: 'app.config', namespace: 'ns' })).toEqual({})
  })
})

describe('fieldForCause', () => {
  const form = formFor(t('apps', 'Deployment'))

  it('matches the longest path prefix', () => {
    expect(fieldForCause(form, 'spec.template.spec.containers[0].image')).toBe('image')
    expect(fieldForCause(form, 'spec.template.spec.containers[0].ports[0].containerPort')).toBe('ports')
    expect(fieldForCause(form, '.metadata.name')).toBe('name')
  })

  it('sends an error on a value derived from the name to the Name field', () => {
    expect(fieldForCause(form, 'spec.template.spec.containers[0].name')).toBe('name')
    expect(fieldForCause(form, 'spec.selector.matchLabels')).toBe('name')
  })

  it('leaves unknown paths to the general errors', () => {
    expect(fieldForCause(form, 'spec.strategy.type')).toBeNull()
    expect(fieldForCause(form, '')).toBeNull()
    expect(fieldForCause(form, 'spec.replicasX')).toBeNull()
  })
})

describe('setPath', () => {
  it('creates nested objects and arrays', () => {
    const object: Record<string, unknown> = {}
    setPath(object, 'spec.rules[0].http.paths[0].path', '/')
    expect(object).toEqual({ spec: { rules: [{ http: { paths: [{ path: '/' }] } }] } })
  })
})
