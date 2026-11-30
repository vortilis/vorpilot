/**
 * useAutoUpdateNotifications - subscribe updateStore state transitions
 * to the existing useNotifications() toast pipeline.
 *
 * Contract: call once from App.vue.onMounted(), returns a cleanup fn
 * to invoke in onUnmounted(). The composable is pure-view — it holds
 * no state of its own; notification deduplication (show "update
 * available" only ONCE per distinct version) lives in updateStore.
 * This file is just the "when state X, show toast Y" wiring.
 *
 * Wails-only: caller is responsible for the isWailsMode guard. The
 * composable doesn't re-check — that would duplicate logic.
 */
import { watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useUpdateStore } from '@/stores/updateStore'
import { useNotifications } from '@/composables/useNotifications'
import { isDesktopMode } from '@/composables/usePlatform'

/**
 * Signature-verification failures deserve their own words. Left to
 * the generic handler they arrive as a raw Go string under "Update install
 * failed", indistinguishable from a full disk — and these three mean very
 * different things, two of which need OPPOSITE advice from the user:
 *
 *  - unknown key   → nothing is wrong with the release; this build predates the
 *                    signing key and can never verify it. Reinstall.
 *  - bad signature → the manifest is not ours. Install nothing.
 *  - no signature  → a broken publish on our side. Nothing to do but wait.
 *
 * Matched by substring, following the existing `unauthorized` precedent: the
 * Wails boundary carries only `InstallResult.Error` as a plain string. The
 * tokens below are load-bearing and are pinned on the Go side too — see the
 * sentinel errors in backend/updater/updater.go, which carry a matching note.
 */
export function describeSignatureFailure(
  message: string,
): { title: string; body: string } | null {
  const msg = message.toLowerCase()

  if (msg.includes('does not carry')) {
    return {
      title: 'This version is too old to verify the update',
      body:
        'The release is signed with a key newer than this build knows about. ' +
        'The download is fine — get the latest installer from vortilis.com to continue updating.',
    }
  }
  if (msg.includes('tampered with')) {
    return {
      title: 'Update refused — integrity check failed',
      body:
        'The list of file hashes for this release is not signed by us, so the update was ' +
        'NOT installed. Download VorPilot from vortilis.com and do not run a copy from anywhere else.',
    }
  }
  if (msg.includes('missing a signature')) {
    return {
      title: 'Update refused — release is not signed',
      body:
        'This release carries no signature, so it cannot be verified and was not installed. ' +
        'If it persists, download the latest installer from vortilis.com.',
    }
  }
  return null
}

export function useAutoUpdateNotifications(): () => void {
  const updateStore = useUpdateStore()
  const { status, release, error } = storeToRefs(updateStore)
  const notifications = useNotifications()

  // RestartApp is lazy-loaded — importing it synchronously here would
  // force the ScoutBackend binding into the module graph even when the
  // notification never fires. Lazy import also matches usePlatform.ts's
  // approach to the same symbol.
  async function restartApp(): Promise<void> {
    if (!isDesktopMode()) return
    const { RestartApp } = await import('@/../wailsjs/go/backend/ScoutBackend')
    await RestartApp()
  }

  // ─ Toast 1: new version available ──────────────────────────────────
  // Fires when status transitions to 'available'. Suppressed if the user
  // was already notified about this exact version (tracked via
  // updateStore.shouldNotify / markNotified, persisted to localStorage).
  const stopAvailable = watch(status, (next) => {
    if (next !== 'available' || !release.value) return
    if (!updateStore.shouldNotify()) return

    // Body is a FIXED, controlled string — never the raw release body. The
    // release notes (GitHub release body) are build-side text and shown in full
    // only in WhatsNewDialog after the update lands; surfacing their first line
    // here leaked internal text (e.g. the release-notes placeholder) straight
    // into a user-facing toast. The version already conveys "what" in the title.
    notifications.info(
      `Update available: v${release.value.version}`,
      'Click Install to download and apply.',
      {
        label: 'Install',
        handler: () => {
          void updateStore.install()
        },
      },
    )
    updateStore.markNotified()
  })

  // ─ Toast 2: install finished, restart required ─────────────────────
  // Uses success() with a Restart action that kicks the app. Showing
  // this is the final signal — once in 'ready' state the store won't
  // re-check (guarded in store.check()), so this toast fires exactly once.
  const stopReady = watch(status, (next) => {
    if (next !== 'ready') return
    notifications.success(
      'Update ready',
      'Restart VorPilot to apply the new version.',
      {
        label: 'Restart',
        handler: () => {
          void restartApp()
        },
      },
    )
  })

  // ─ Toast 3: surfaced errors ────────────────────────────────────────
  // Distinguish install-phase errors (user clicked Install, something
  // blew up apply-side — always surface, it's actionable) from
  // check-phase errors (background 24h poll failures — mostly network
  // flakes, quiet except for unauthorized which means the release
  // repository cannot be read anonymously). We key off status transitions rather than watching
  // `error` directly: watch(status) gives us the `prev` argument, so a
  // `downloading → error` transition is unambiguously an install fail,
  // while `checking → error` is a poll fail.
  const stopError = watch(status, (next, prev) => {
    if (next !== 'error' || !error.value) return
    const msg = error.value

    if (prev === 'downloading') {
      // Verification failures first: they are the one class of install error
      // where the raw message actively misleads (see describeSignatureFailure).
      const signature = describeSignatureFailure(msg)
      if (signature) {
        notifications.error(signature.title, signature.body)
        return
      }
      // User initiated the install; any failure deserves a visible
      // toast. Truncate extreme Go-stack-like strings so the toast
      // body stays readable. (apply_linux.go fix in v0.1.12: prior
      // Linux builds hit EROFS silently here because this arm didn't
      // exist — symptom "clicked Install, nothing happened".)
      notifications.error(
        'Update install failed',
        msg.length < 200 ? msg : msg.slice(0, 200) + '…',
      )
      return
    }

    // Check-phase error. Surface only actionable cases. The
    // "unauthorized" substring is how we detect ErrReleasesUnavailable
    // from the Go side without round-tripping the sentinel error
    // across Wails.
    if (msg.toLowerCase().includes('unauthorized')) {
      notifications.warning(
        'Update check unavailable',
        'Updates could not be checked. Please download the latest version from vortilis.com.',
      )
    }
    // Generic network/check errors: silent. Debug console picks them
    // up via console.error in the store's catch blocks, and the next
    // 24h poll retries.
  })

  return () => {
    stopAvailable()
    stopReady()
    stopError()
  }
}
