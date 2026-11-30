/**
 * Tests for yamlApplyOrder utility (sortDocsByApplyPriority).
 *
 * Covers:
 * - reordering prerequisites (Namespace) before dependents (Pod)
 * - byte-for-byte identity when already ordered / single-doc / empty
 * - full RBAC bundle ordering (Namespace → SA → CRB → Pod)
 * - stability within a priority group and among unknown kinds
 * - comment preservation across a reorder
 * - malformed documents treated as unknown, raw text preserved
 */
import { describe, test, expect } from 'vitest'
import { sortDocsByApplyPriority } from '../yamlApplyOrder'

const ns = (name = 'foo') => `apiVersion: v1
kind: Namespace
metadata:
  name: ${name}`

const pod = (name = 'p', namespace = 'foo') => `apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${namespace}
spec:
  containers:
    - name: c
      image: busybox`

const cm = (name: string) => `apiVersion: v1
kind: ConfigMap
metadata:
  name: ${name}`

describe('sortDocsByApplyPriority', () => {
  test('reorders Namespace before a Pod that precedes it', () => {
    const input = [pod(), ns()].join('\n---\n')
    const out = sortDocsByApplyPriority(input)
    expect(out.indexOf('kind: Namespace')).toBeLessThan(out.indexOf('kind: Pod'))
  })

  test('already-ordered manifest is returned byte-for-byte', () => {
    const input = [ns(), pod()].join('\n---\n')
    expect(sortDocsByApplyPriority(input)).toBe(input)
  })

  test('single-doc manifest returned verbatim (comments preserved)', () => {
    const input = `# a leading comment\n${pod()}`
    expect(sortDocsByApplyPriority(input)).toBe(input)
  })

  test('empty / whitespace-only manifest returned verbatim', () => {
    expect(sortDocsByApplyPriority('')).toBe('')
    expect(sortDocsByApplyPriority('   \n  ')).toBe('   \n  ')
  })

  test('stable within same priority group — no reorder, returned verbatim', () => {
    const input = [cm('a'), cm('b'), cm('c')].join('\n---\n')
    expect(sortDocsByApplyPriority(input)).toBe(input)
  })

  test('full RBAC bundle: Namespace → ServiceAccount → ClusterRoleBinding → Pod', () => {
    const sa = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: s
  namespace: foo`
    const crb = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: b`
    // Deliberately shuffled: Pod, CRB, SA, Namespace
    const input = [pod(), crb, sa, ns()].join('\n---\n')
    const out = sortDocsByApplyPriority(input)
    const iNs = out.indexOf('kind: Namespace')
    const iSa = out.indexOf('kind: ServiceAccount')
    const iCrb = out.indexOf('kind: ClusterRoleBinding')
    const iPod = out.indexOf('kind: Pod')
    expect(iNs).toBeLessThan(iSa)
    expect(iSa).toBeLessThan(iCrb)
    expect(iCrb).toBeLessThan(iPod)
  })

  test('unknown kinds sort to the tail, preserving their relative order', () => {
    const cr1 = `apiVersion: example.com/v1
kind: FooThing
metadata:
  name: f1`
    const cr2 = `apiVersion: example.com/v1
kind: BarThing
metadata:
  name: b1`
    const input = [cr1, cr2, ns()].join('\n---\n')
    const out = sortDocsByApplyPriority(input)
    expect(out.indexOf('kind: Namespace')).toBeLessThan(out.indexOf('kind: FooThing'))
    // relative order among unknowns preserved (FooThing was before BarThing)
    expect(out.indexOf('kind: FooThing')).toBeLessThan(out.indexOf('kind: BarThing'))
  })

  test('comments inside documents survive a reorder', () => {
    const podWithComment = `apiVersion: v1
kind: Pod
metadata:
  name: p # inline note
  namespace: foo
spec:
  containers:
    - name: c
      image: busybox`
    const input = [podWithComment, ns()].join('\n---\n')
    const out = sortDocsByApplyPriority(input)
    expect(out).toContain('# inline note')
    expect(out.indexOf('kind: Namespace')).toBeLessThan(out.indexOf('kind: Pod'))
  })

  test('malformed document is treated as unknown and preserved raw', () => {
    const bad = `this: is: not: valid: yaml: [`
    const input = [bad, ns()].join('\n---\n')
    const out = sortDocsByApplyPriority(input)
    // Namespace (known) sorts before the malformed unknown block
    expect(out.indexOf('kind: Namespace')).toBeLessThan(out.indexOf('this: is:'))
    expect(out).toContain('this: is: not: valid')
  })
})
