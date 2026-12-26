/**
 * dialog-overflow-guard.test.ts — layout contract for dialog overflow.
 *
 * A long, unbreakable resource name (FQDN-style CRD names: letters and dots, no
 * hyphens or spaces) used to stretch the dialog's implicit grid track past
 * `max-w-lg`, pushing the resource badge and the right-aligned footer buttons
 * outside the painted box. The fix lives in two classes on the DialogContent /
 * DialogScrollContent primitives:
 *
 *   grid-cols-[minmax(0,1fr)] — the column can never exceed the container
 *   wrap-anywhere             — inherited break opportunities inside long tokens
 *
 * jsdom/happy-dom do not compute layout, so this cannot assert the geometry — it
 * asserts the contract instead: the classes reach the rendered dialog element and
 * survive tailwind-merge when a consumer passes its own `class`. That is the one
 * regression worth automating (an upstream shadcn-vue re-sync silently dropping
 * the classes); the visual proof is a manual check.
 */
import { describe, it, expect, afterEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'

// ConfirmDialog wires itself into the global KeyboardManager, which only exists
// under App.vue. The guard under test is layout, not keyboard, so the composable
// is stubbed to its shape.
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

import {
  Dialog,
  DialogContent,
  DialogScrollContent,
  DialogTitle,
} from '@/components/ui/dialog'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

/** The string from the original report: 143 chars, zero break opportunities. */
const LONG_NAME =
  'VorpLongKindNameThatOverflowsDialogsInSomeVeryLongPart1/configconnectorcontext.core.cnrm.cloud.google.com.sample42.reproduction.custom.resource'

const mounted: Array<{ unmount: () => void }> = []

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
  document.body.innerHTML = ''
})

/** Mounts `content` inside an open Dialog and returns the teleported dialog element. */
async function mountDialog(
  content: typeof DialogContent | typeof DialogScrollContent,
  contentClass?: string
): Promise<HTMLElement> {
  const Host = defineComponent({
    setup() {
      return () =>
        h(Dialog, { open: true }, () => [
          h(content, { class: contentClass }, () => [h(DialogTitle, () => 'Apply changes?'), LONG_NAME]),
        ])
    },
  })

  mounted.push(mount(Host))
  // reka-ui portals the content on mount; give Teleport a tick to land in body.
  await nextTick()

  const el = document.body.querySelector('[role="dialog"]')
  if (!el) throw new Error('dialog did not render')
  return el as HTMLElement
}

describe('dialog primitives — overflow contract', () => {
  it('DialogContent pins its grid column and allows breaking long tokens', async () => {
    const el = await mountDialog(DialogContent)

    expect(el.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(el.className).toContain('wrap-anywhere')
  })

  it('DialogScrollContent carries the same guard', async () => {
    const el = await mountDialog(DialogScrollContent)

    expect(el.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(el.className).toContain('wrap-anywhere')
  })

  it('a consumer-supplied class does not merge the guard away', async () => {
    // ConfirmDialog's `wide` mode passes max-w-2xl + overflow-hidden through cn().
    const el = await mountDialog(DialogContent, 'max-w-2xl overflow-hidden')

    expect(el.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(el.className).toContain('wrap-anywhere')
    expect(el.className).toContain('max-w-2xl')
    expect(el.className).toContain('overflow-hidden')
    // tailwind-merge must resolve the width conflict in the consumer's favour.
    expect(el.className).not.toContain('max-w-lg')
  })
})

describe('ConfirmDialog — consumer contract', () => {
  async function mountConfirm(props: Record<string, unknown> = {}): Promise<HTMLElement> {
    const wrapper = mount(ConfirmDialog, {
      props: {
        open: true,
        title: 'Apply changes?',
        message: 'Update 1 resource(s).',
        resourceNames: [LONG_NAME],
        ...props,
      },
    })
    mounted.push(wrapper)
    await nextTick()

    const el = document.body.querySelector('[role="dialog"]')
    if (!el) throw new Error('dialog did not render')
    return el as HTMLElement
  }

  it('inherits the primitive guard and keeps its own overflow backstop', async () => {
    const el = await mountConfirm()

    expect(el.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(el.className).toContain('wrap-anywhere')
    // Backstop moved out of scoped CSS: Teleport strips the data-v attribute, so a
    // scoped rule could never match this element.
    expect(el.className).toContain('overflow-x-hidden')
    expect(el.className).toContain('max-w-lg')
  })

  it('scrolls down within the window: a long preview keeps the buttons in reach', async () => {
    const el = await mountConfirm()

    expect(el.className).toContain('max-h-[94vh]')
    expect(el.className).toContain('overflow-y-auto')
  })

  it('renders the full name — this dialog must never hide what is being applied', async () => {
    const el = await mountConfirm()

    expect(el.textContent).toContain(LONG_NAME)
  })

  it('wide mode widens to max-w-2xl without losing the guard', async () => {
    const el = await mountConfirm({ wide: true })

    expect(el.className).toContain('max-w-2xl')
    expect(el.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(el.className).toContain('wrap-anywhere')
  })
})
