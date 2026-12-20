/**
 * useShellEnv — the Desktop's read of the user's login shell at start (Go's
 * shellenv.go), shared by everything that shows it: the layout's banner and
 * the cloud wizard's wait line. null until known, and always off Desktop.
 *
 * Asked of Go once, by the first user, and kept up by "shellenv:changed" for
 * the app's life (one listener, module scope). A late answer of the
 * interactive shell gives the app the PATH its startup files set, so exec
 * plugins missing until then are found: the clusters are checked again at
 * once instead of at Scout's next pass, up to a minute later.
 */
import { readonly, ref, type Ref } from 'vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { useClustersStore } from '@/stores/clustersStore'
import type { ShellEnvStatus } from '@/components/layout/shellEnvMessage'
import { GetShellEnvStatus } from '../../wailsjs/go/backend/ScoutBackend'
import { EventsOn } from '../../wailsjs/runtime/runtime'

const status = ref<ShellEnvStatus | null>(null)
let started = false

function start(): void {
  started = true
  EventsOn('shellenv:changed', (next: ShellEnvStatus) => {
    status.value = next
    if (next.source === 'interactive') useClustersStore().forceRevalidate()
  })
  GetShellEnvStatus()
    .then((current) => {
      // An event that came meanwhile is newer than this answer.
      status.value ??= current
    })
    .catch((e: unknown) => {
      console.error('[useShellEnv] Failed to read the shell environment status:', e)
    })
}

export function useShellEnv(): { status: Readonly<Ref<ShellEnvStatus | null>> } {
  if (!started && isDesktopMode()) start()
  return { status: readonly(status) }
}
