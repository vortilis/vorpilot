/**
 * serviceAccountKinds.test.ts — the ServiceAccount page's rules: the token
 * choice (left out by default); a pull Secret row needs its name; the cloud
 * guessed from the version; the identity through the Annotations rows, moved
 * to another cloud's annotation on a switch and read back from one typed.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, writeRows, type FormDoc } from '../formDoc'
import {
  automountOf, cloudInObject, guessCloud, identityValue, initialServiceAccount, serviceAccountChecks, setAutomount,
  setIdentityValue, switchCloud,
} from '../serviceAccountKinds'

const newDoc = (): FormDoc => reactive(createDoc(initialServiceAccount('team-a'))) as FormDoc
const annotations = (doc: FormDoc) => (doc.object.metadata as { annotations?: Record<string, string> }).annotations

describe('serviceAccountKinds', () => {
  it('leaves the token choice out by default, and writes yes and no', () => {
    const doc = newDoc()
    expect(automountOf(doc.object)).toBe('default')
    setAutomount(doc, 'no')
    expect(doc.object.automountServiceAccountToken).toBe(false)
    setAutomount(doc, 'default')
    expect('automountServiceAccountToken' in doc.object).toBe(false)
  })

  it('needs the name of every pull Secret row', () => {
    const doc = newDoc()
    doc.object.imagePullSecrets = [{ name: 'registry' }, {}]
    expect(serviceAccountChecks(doc)).toEqual({ 'imagePullSecrets[1].name': 'Required' })
  })

  it('guesses the cloud from the version', () => {
    expect(guessCloud('v1.30.4-eks-a737599')).toBe('aws')
    expect(guessCloud('v1.30.5-gke.1014001')).toBe('gke')
    expect(guessCloud('v1.30.3')).toBe('none')
    expect(guessCloud(undefined)).toBe('none')
  })

  it('writes the identity to its annotation and moves it on a switch', () => {
    const doc = newDoc()
    setIdentityValue(doc, 'aws', 'arn:aws:iam::123456789012:role/app')
    expect(annotations(doc)).toEqual({ 'eks.amazonaws.com/role-arn': 'arn:aws:iam::123456789012:role/app' })
    switchCloud(doc, 'aws', 'azure')
    expect(annotations(doc)).toEqual({ 'azure.workload.identity/client-id': 'arn:aws:iam::123456789012:role/app' })
    expect(cloudInObject(doc.object)).toBe('azure')
    switchCloud(doc, 'azure', 'none')
    expect(annotations(doc)).toBeUndefined()
  })

  it('reads an identity typed in Annotations', () => {
    const doc = newDoc()
    writeRows(doc, ['metadata', 'annotations'], [{ id: 1, key: 'iam.gke.io/gcp-service-account', value: 'app@p.iam.gserviceaccount.com' }])
    expect(cloudInObject(doc.object)).toBe('gke')
    expect(identityValue(doc, 'gke')).toBe('app@p.iam.gserviceaccount.com')
  })
})
