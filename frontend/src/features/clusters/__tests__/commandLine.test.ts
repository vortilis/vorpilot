/**
 * commandLine.test.ts — printed commands: a kubeconfig value is quoted for the
 * shell (a crafted context cannot run anything when pasted), an unknown or
 * masked value is a listed placeholder, and kubeconfig commands carry the
 * app's KUBECONFIG in POSIX and PowerShell form.
 */
import { describe, expect, it } from 'vitest'
import { buildCommand, powershellQuote, valueOr } from '../lib/commandLine'

const posix = { shell: 'posix' as const, kubeconfig: '' }

describe('buildCommand', () => {
  it('leaves safe values bare and quotes the rest', () => {
    expect(buildCommand(['kubectl', '--context', { value: 'arn:aws:eks:eu-west-1:1:cluster/prod' }], posix).text)
      .toBe('kubectl --context arn:aws:eks:eu-west-1:1:cluster/prod')
    expect(buildCommand(['kubectl', '--context', { value: 'x$(rm -rf ~)' }], posix).text)
      .toBe(`kubectl --context 'x$(rm -rf ~)'`)
    expect(buildCommand(['kubectl', '--context', { value: "it's" }], posix).text)
      .toBe(`kubectl --context 'it'"'"'s'`)
  })

  it('quotes for PowerShell on Windows', () => {
    const ps = { shell: 'powershell' as const, kubeconfig: '' }
    expect(buildCommand(['kubectl', '--context', { value: "a b'c" }], ps).text).toBe(`kubectl --context 'a b''c'`)
    expect(powershellQuote('plain-name')).toBe('plain-name')
  })

  it('doubles every quote PowerShell reads as a single quote, and quotes @ , --% and a leading -', () => {
    expect(powershellQuote('x’; Start-Process calc; ’y')).toBe("'x’’; Start-Process calc; ’’y'")
    expect(powershellQuote('a‘b‚c‛d')).toBe("'a‘‘b‚‚c‛‛d'")
    expect(powershellQuote('@foo')).toBe("'@foo'")
    expect(powershellQuote('a,b')).toBe("'a,b'")
    expect(powershellQuote('--%')).toBe("'--%'")
    expect(powershellQuote('-x')).toBe("'-x'")
  })

  it('quotes a leading = for zsh', () => {
    expect(buildCommand([{ value: '=ls' }], posix).text).toBe("'=ls'")
    expect(buildCommand([{ value: 'a=b' }], posix).text).toBe('a=b')
  })

  it('turns a value that reads as an option into a placeholder', () => {
    expect(valueOr('--all', 'cluster')).toEqual({ placeholder: 'cluster' })
  })

  it('says that PowerShell keeps the KUBECONFIG it sets', () => {
    const ps = { shell: 'powershell' as const, kubeconfig: 'C:\\k\\a' }
    expect(buildCommand(['kubectl', 'version'], ps, true).note).toMatch(/PowerShell session/)
    expect(buildCommand(['kubectl', 'version'], { shell: 'posix', kubeconfig: '/a' }, true).note).toBeUndefined()
  })

  it('lists placeholders and prints them as <name>', () => {
    const built = buildCommand(['az', 'aks', 'get-credentials', '--resource-group', { placeholder: 'resource-group' }], posix)
    expect(built.text).toBe('az aks get-credentials --resource-group <resource-group>')
    expect(built.placeholders).toEqual(['resource-group'])
  })

  it('turns an unknown or masked value into a placeholder', () => {
    expect(valueOr(undefined, 'cluster')).toEqual({ placeholder: 'cluster' })
    expect(valueOr('<hidden>', 'secret')).toEqual({ placeholder: 'secret' })
    expect(valueOr('web', 'cluster')).toEqual({ value: 'web' })
  })

  it('prefixes kubeconfig commands with the app KUBECONFIG only', () => {
    const custom = { shell: 'posix' as const, kubeconfig: '/home/u/.kube/a:/home/u/My Files/b' }
    expect(buildCommand(['kubectl', 'version'], custom, true).text)
      .toBe(`KUBECONFIG='/home/u/.kube/a:/home/u/My Files/b' kubectl version`)
    expect(buildCommand(['gcloud', 'auth', 'login'], custom).text).toBe('gcloud auth login')
    expect(buildCommand(['kubectl', 'version'], posix, true).text).toBe('kubectl version')
    const ps = { shell: 'powershell' as const, kubeconfig: 'C:\\Users\\u\\.kube\\a;C:\\k\\b' }
    expect(buildCommand(['kubectl', 'version'], ps, true).text).toBe(`$env:KUBECONFIG='C:\\Users\\u\\.kube\\a;C:\\k\\b'; kubectl version`)
  })
})
