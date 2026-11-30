/**
 * WhatsNewDialog - release notes shown once after an auto-update.
 *
 * Mounted at the App.vue level. Self-triggering: on mount it pops any
 * pending release notes stashed in localStorage by updateStore.install()
 * before the pre-restart bundle swap. If nothing to show, the dialog
 * stays closed; the component is cheap enough to keep mounted for the
 * life of the app.
 *
 * Only meaningful in Wails mode — the parent component guards the
 * mount with `v-if="isWailsMode"` so this file never runs in web.
 *
 * Pattern mirrors HelpModal: Dialog + useDialogKeyboard + actionDialogs
 * stack registration for proper nested-modal handling.
 */
<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch, useId } from 'vue'
import { Sparkles } from 'lucide-vue-next'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import MarkdownLite from '@/components/updater/MarkdownLite.vue'
import { useUpdateStore } from '@/stores/updateStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'

const updateStore = useUpdateStore()
const dialogsStore = useActionDialogsStore()

const isOpen = ref(false)
const version = ref('')
const notes = ref('')
const dialogId = `whats-new-${useId()}`

// ─ Pop pending release notes once the running version is known ─────────
// currentVersion loads ASYNC from the backend (loadCurrentVersion, kicked off
// by startPeriodicCheck in App.vue's onMounted). This child's onMounted runs
// BEFORE that resolves, so popping there would compare the stashed notes against
// the 'dev' default, fail popPendingNotes' version-match guard — AND consume the
// stash — so the dialog would never appear (a race that made it never fire).
// Pop only after currentVersion is loaded: try on mount (already-loaded case)
// and watch for the async load to complete.
let popTried = false
function tryPopNotes() {
  if (popTried || updateStore.currentVersion === 'dev') return
  popTried = true
  const pending = updateStore.popPendingNotes(true)
  if (pending) {
    version.value = pending.version
    notes.value = pending.notes
    isOpen.value = true
  }
}
onMounted(tryPopNotes)
watch(() => updateStore.currentVersion, tryPopNotes)

// ─ Stack registration + keyboard integration (pattern from HelpModal) ──
watch(isOpen, (open) => {
  if (open) {
    dialogsStore.pushDialog(dialogId)
  } else {
    dialogsStore.popDialog(dialogId)
  }
})
onUnmounted(() => {
  dialogsStore.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: isOpen,
  onCancel: () => dismiss(),
  onConfirm: () => dismiss(), // Enter/Escape both just close
  depth: computed(() => dialogsStore.getDialogDepth(dialogId)),
})

function dismiss() {
  isOpen.value = false
  updateStore.markSeen()
}

function handleOpenChange(open: boolean) {
  if (!open) dismiss()
}
</script>

<template>
  <Dialog :open="isOpen" @update:open="handleOpenChange">
    <DialogContent
      ref="dialogRef"
      class="max-w-lg max-h-[70vh] overflow-hidden flex flex-col"
    >
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <Sparkles class="size-5" />
          What's new in v{{ version }}
        </DialogTitle>
      </DialogHeader>

      <!--
        Release notes arrive as markdown from the GitHub release body (our own
        CHANGELOG section). MarkdownLite renders the changelog subset as escaped
        Vue nodes (no v-html) and soft-joins wrapped lines, so headings/bold/lists
        format correctly and the ~80-col hard wrapping no longer reads as ragged
        mid-sentence breaks.
      -->
      <div class="flex-1 overflow-y-auto px-1 py-4">
        <MarkdownLite v-if="notes" :source="notes" />
        <p v-else class="text-sm text-muted-foreground">No release notes provided.</p>
      </div>

      <DialogFooter class="pt-3 border-t border-border">
        <Button variant="default" @click="dismiss">Got it</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
