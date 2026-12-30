/**
 * SidebarVersionFooter - Version and edition info in sidebar footer
 *
 * Matches StatusBar style (h-9, border-t, bg-muted/30).
 * Desktop: "VorPilot · v{version}" — Desktop is free and has no license, so
 * there is no edition label; the update indicator sits on the right.
 * Server: "VorPilot {edition} · v{version}", the edition from
 * useAppEdition().editionLabel ("Server CE" for the core alone, an extension's own
 * otherwise). The edition source may replace that label and give it a tone
 * (useAppEdition().footerLabel) — e.g. a trial's days left with color
 * escalation. The text is whole on hover: a test build's version
 * (X.Y.Z+build) may not fit.
 * On Desktop the text is a button to Settings → About → What's new, the
 * notes of every release.
 * Hidden in collapsed (icon) sidebar mode.
 */
<script setup lang="ts">
import { computed } from 'vue'
import { useAppEdition } from '@/composables/useAppEdition'
import { isDesktopMode } from '@/composables/usePlatform'
import type { FooterTone } from '@/extensions/types'
import UpdateIndicator from '@/components/updater/UpdateIndicator.vue'
import { useRouter } from 'vue-router'
import { WHATS_NEW_SETTINGS } from '@/features/whatsnew/routes'

const { editionLabel: baseLabel, footerLabel } = useAppEdition()
const router = useRouter()

const version = import.meta.env.VITE_APP_VERSION ?? 'dev'
const isDesktop = isDesktopMode()

const TONE_CLASS: Record<FooterTone, string> = {
  muted: 'text-muted-foreground',
  warning: 'text-status-warning',
  error: 'text-status-error',
}

/**
 * Edition text; '' where there is no edition label (Desktop, a deployment not
 * known yet) — useAppEdition gives no footer label there either.
 */
const editionLabel = computed(() => footerLabel.value?.text ?? baseLabel.value)

const labelColorClass = computed(() =>
  footerLabel.value ? TONE_CLASS[footerLabel.value.tone] : TONE_CLASS.muted,
)

const footerText = computed(() =>
  editionLabel.value ? `VorPilot ${editionLabel.value} · v${version}` : `VorPilot · v${version}`,
)
</script>

<template>
  <div class="h-9 shrink-0 border-t border-border bg-muted/30 px-3 flex items-center gap-1.5 group-data-[collapsible=icon]:hidden">
    <button
      v-if="isDesktop" type="button"
      class="text-xs truncate rounded-xs hover:text-foreground hover:underline underline-offset-4"
      :class="labelColorClass"
      title="What's new"
      data-testid="sidebar-version-whats-new"
      @click="router.push(WHATS_NEW_SETTINGS)"
    >
      {{ footerText }}
    </button>
    <span v-else class="text-xs truncate" :class="labelColorClass" :title="footerText">
      {{ footerText }}
    </span>
    <!--
      Update state indicator — always-on re-entry point if the one-shot
      toast is dismissed. Self-hides when there's nothing to show, so
      keeping it mounted unconditionally in Wails is cheap.
      See components/updater/UpdateIndicator.vue.
    -->
    <UpdateIndicator v-if="isDesktop" class="ml-auto" />
  </div>
</template>
