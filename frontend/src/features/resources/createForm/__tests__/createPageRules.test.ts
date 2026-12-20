/**
 * createPageRules.test.ts — the create page's keys (a key in an open list
 * belongs to it, Esc cancels even in a text field, Cmd/Ctrl+Enter creates, 0
 * and Backspace do nothing outside text fields) and its leaving rules (a
 * sidebar namespace switch is not leaving; no question after a create, when
 * nothing was entered, or when the cluster has left the catalog).
 */
import { afterEach, describe, expect, it } from 'vitest'
import { isLeavingUpdate, keyAction, mustAskToLeave } from '../createPageRules'

const key = (k: string, mods: { metaKey?: boolean; ctrlKey?: boolean } = {}) => ({ key: k, metaKey: false, ctrlKey: false, ...mods })

function element(html: string, selector: string): Element {
  document.body.innerHTML = html
  return document.body.querySelector(selector)!
}

describe('keyAction', () => {
  afterEach(() => { document.body.innerHTML = '' })

  it('lets an open list have its keys, Esc included', () => {
    const search = element('<div data-reka-popper-content-wrapper><input id="q"></div>', '#q')
    expect(keyAction(key('Escape'), search)).toBe('pass')
    const item = element('<div role="listbox"><div id="o" role="option"></div></div>', '#o')
    expect(keyAction(key('Enter'), item)).toBe('pass')
    const menu = element('<div role="menu"><div id="i" role="menuitem"></div></div>', '#i')
    expect(keyAction(key('Escape'), menu)).toBe('pass')
  })

  it('cancels on Esc, also from a text field', () => {
    expect(keyAction(key('Escape'), element('<input id="n">', '#n'))).toBe('cancel')
    expect(keyAction(key('Escape'), null)).toBe('cancel')
  })

  it('creates on Cmd/Ctrl+Enter only', () => {
    const input = element('<input id="n">', '#n')
    expect(keyAction(key('Enter', { metaKey: true }), input)).toBe('create')
    expect(keyAction(key('Enter', { ctrlKey: true }), input)).toBe('create')
    expect(keyAction(key('Enter'), input)).toBe('none')
  })

  it('swallows 0 and Backspace outside text fields, leaves them to typing inside', () => {
    const button = element('<button id="b"></button>', '#b')
    expect(keyAction(key('0'), button)).toBe('swallow')
    expect(keyAction(key('Backspace'), null)).toBe('swallow')
    const input = element('<input id="n">', '#n')
    expect(keyAction(key('0'), input)).toBe('none')
    expect(keyAction(key('Backspace'), element('<textarea id="t"></textarea>', '#t'))).toBe('none')
  })
})

describe('leaving', () => {
  it('asks only with something entered, not on purpose, not after the cluster left', () => {
    expect(mustAskToLeave({ leaving: false, clusterLeft: false, dirty: true })).toBe(true)
    expect(mustAskToLeave({ leaving: false, clusterLeft: false, dirty: false })).toBe(false)
    expect(mustAskToLeave({ leaving: true, clusterLeft: false, dirty: true })).toBe(false)
    expect(mustAskToLeave({ leaving: false, clusterLeft: true, dirty: true })).toBe(false)
  })

  it('does not take a namespace switch on the same path for leaving', () => {
    expect(isLeavingUpdate({ path: '/c/a/create/deployments' }, { path: '/c/a/create/deployments' })).toBe(false)
    expect(isLeavingUpdate({ path: '/c/a/create/jobs' }, { path: '/c/a/create/deployments' })).toBe(true)
  })
})
