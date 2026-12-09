<script setup lang="ts">
/**
 * WhatsNewDialog — the Desktop's What's new after an update: what the
 * releases since the user's last version bring (useWhatsNew decides when),
 * listed by WhatsNewItems.
 *
 * A link closes the dialog, opens its screen and leaves a notification whose
 * "Back to What's new" opens the same digest again. "All releases" goes to
 * Settings → About → What's new, the notes of every release; "Full changelog"
 * opens the releases page in the browser; Got it (Enter, Esc) closes. Closing
 * any way counts this version as told.
 *
 * Mounted once in App.vue, Desktop only. Dialog stack + useDialogKeyboard as
 * the other app-level dialogs (HelpModal).
 */
import { computed, onMounted, onUnmounted, useId, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ExternalLink, Sparkles } from 'lucide-vue-next'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useNotifications } from '@/composables/useNotifications'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useWhatsNew } from '@/features/whatsnew/useWhatsNew'
import { itemPath } from '@/features/whatsnew/itemView'
import { WHATS_NEW_SETTINGS } from '@/features/whatsnew/routes'
import type { ReleaseItem } from '@/features/whatsnew/releases'
import WhatsNewItems from '@/features/whatsnew/WhatsNewItems.vue'
import { BrowserOpenURL } from '../../../wailsjs/runtime/runtime'

const CHANGELOG_URL = 'https://github.com/vortilis/vorpilot/releases'

const router = useRouter()
const dialogsStore = useActionDialogsStore()
const notifications = useNotifications()
const whatsNew = useWhatsNew()
const dialogId = `whats-new-${useId()}`

const isOpen = computed(() => whatsNew.open.value)
const digest = computed(() => whatsNew.digest.value)

onMounted(() => whatsNew.checkAtStart())

watch(isOpen, (open) => (open ? dialogsStore.pushDialog(dialogId) : dialogsStore.popDialog(dialogId)))
onUnmounted(() => dialogsStore.popDialog(dialogId))

const { dialogRef } = useDialogKeyboard({
  open: isOpen,
  onCancel: () => whatsNew.dismiss(),
  onConfirm: () => whatsNew.dismiss(),
  depth: computed(() => dialogsStore.getDialogDepth(dialogId)),
  enterOnFocusedButton: 'click',
})

async function go(item: ReleaseItem): Promise<void> {
  const path = itemPath(item)
  if (!path) return
  whatsNew.dismiss()
  // A failed or duplicate navigation (already on that screen) left the user
  // where the way back would lead anyway: no notification then.
  const failure = await router.push(path)
  if (failure) return
  notifications.info(`Opened from What's new`, item.title, { label: `Back to What's new`, handler: () => { whatsNew.reopen() } })
}

function allReleases(): void {
  whatsNew.dismiss()
  void router.push(WHATS_NEW_SETTINGS)
}

function openChangelog(): void {
  BrowserOpenURL(CHANGELOG_URL)
}
</script>

<template>
  <Dialog :open="isOpen" @update:open="(value: boolean) => { if (!value) whatsNew.dismiss() }">
    <!--
      No auto-focus: the footer buttons are out of the Tab order, so the first
      focusable element would be an item's "Open …" link, and Enter — "Got it"
      — would press that link instead (enterOnFocusedButton: 'click').
    -->
    <DialogContent ref="dialogRef" class="max-w-2xl max-h-[86vh] flex flex-col overflow-hidden" data-testid="whats-new" @open-auto-focus.prevent>
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <Sparkles class="size-5" />
          What's new in VorPilot
        </DialogTitle>
        <DialogDescription>
          {{ whatsNew.since.value ? `Since your last update: ${whatsNew.since.value} → ${whatsNew.now.value}` : `In VorPilot ${whatsNew.now.value}` }}
        </DialogDescription>
      </DialogHeader>

      <div class="-mx-2 flex-1 overflow-y-auto px-2">
        <WhatsNewItems :items="digest.items" :also="digest.also" :more-count="digest.moreCount" versions @go="go" />
      </div>

      <DialogFooter class="pt-3 border-t border-border sm:justify-between">
        <div class="flex gap-2">
          <Button variant="outline" tabindex="-1" data-testid="whats-new-all" @click="allReleases">All releases</Button>
          <Button variant="outline" tabindex="-1" data-testid="whats-new-changelog" @click="openChangelog">
            Full changelog <ExternalLink class="size-4" />
          </Button>
        </div>
        <Button tabindex="-1" data-testid="whats-new-ok" @click="whatsNew.dismiss()">
          Got it <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
