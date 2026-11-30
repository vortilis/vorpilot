/**
 * leakProbe.ts — `window.__vorpLeakProbe()`: counters of the frontend's
 * long-lived objects, to spot a leak without a profiler.
 *
 * Installed in every build (like window.__startupTrace): it
 * returns counts — no resource data — plus the cluster ids the cache holds
 * (kube contexts, which may be cloud ARNs; by design: they tell the
 * clusters apart, and the report is only in the user's own console). It costs
 * nothing until called, so it works on a deployment running the production image
 * and in Safari Web Inspector on a release Desktop. Each counter answers one
 * leak finding:
 * - monaco.models — +2 per diff entry before the fix; 0–1 with YAML closed
 * - panel.mountedTabs vs panel.openTabs — closed tabs kept alive by KeepAlive
 * - terminals / logsTerminals vs open tabs — terminals outliving their view
 * - keyboardLayers — layers registered by components that are gone
 * - cache[].released / items — slots and data kept after their view closed
 *
 * Monaco is counted only once its lazy chunk has loaded (monacoWorker calls
 * registerMonacoForProbe); the probe never pulls the editor in. A store is
 * read only if the app already created it (a missing one counts as empty):
 * the probe runs from the console, outside any component, where creating a
 * store that injects the scout client would throw.
 */
// The editor core's API, as lib/monacoWorker.ts loads it.
import type * as Monaco from 'monaco-editor/editor'
import { getActivePinia } from 'pinia'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useXtermStore } from '@/stores/xtermStore'
import { useXtermLogsStore } from '@/stores/xtermLogsStore'
import { useExecSessionStore } from '@/stores/execSessionStore'
import { useShellSessionStore } from '@/stores/shellSessionStore'
import { useClusterCacheStore } from '@/stores/clusterCache'

export interface LeakProbeReport {
  monaco: { models: number; editors: number; diffEditors: number } | null
  panel: { openTabs: number; mountedTabs: number }
  terminals: number
  logsTerminals: number
  execSessions: number
  shellSessions: number
  keyboardLayers: number
  cache: Array<{ clusterId: string; active: number; released: number; items: number }>
}

export interface LeakProbeDeps {
  /** Registered keyboard layers (the manager is provided in App.vue, not injectable here). */
  keyboardLayers: () => number
  /** Mounted bottom-panel tab shells (components/layout/panelTabShell — lib does not import components). */
  mountedPanelTabs: () => number
}

declare global {
  interface Window {
    __vorpLeakProbe?: () => LeakProbeReport
  }
}

let loadedMonaco: typeof Monaco | null = null

/** Called by monacoWorker when the editor chunk loads. */
export function registerMonacoForProbe(monaco: typeof Monaco): void {
  loadedMonaco = monaco
}

/** The store if the app has created it; never creates one. */
function ifCreated<T>(useStore: (() => T) & { $id: string }): T | null {
  const pinia = getActivePinia()
  return pinia && useStore.$id in pinia.state.value ? useStore() : null
}

/** Collect the counters now. */
export function collectLeakProbe(deps: LeakProbeDeps): LeakProbeReport {
  const editor = loadedMonaco?.editor
  return {
    monaco: editor
      ? { models: editor.getModels().length, editors: editor.getEditors().length, diffEditors: editor.getDiffEditors().length }
      : null,
    panel: { openTabs: ifCreated(useBottomPanelStore)?.tabs.length ?? 0, mountedTabs: deps.mountedPanelTabs() },
    terminals: ifCreated(useXtermStore)?.terminals.size ?? 0,
    logsTerminals: ifCreated(useXtermLogsStore)?.terminals.size ?? 0,
    execSessions: ifCreated(useExecSessionStore)?.sessions.size ?? 0,
    shellSessions: ifCreated(useShellSessionStore)?.sessions.size ?? 0,
    keyboardLayers: deps.keyboardLayers(),
    cache: ifCreated(useClusterCacheStore)?.getSlotSummary() ?? [],
  }
}

/** Expose `window.__vorpLeakProbe()`. */
export function installLeakProbe(deps: LeakProbeDeps): void {
  window.__vorpLeakProbe = () => collectLeakProbe(deps)
}
