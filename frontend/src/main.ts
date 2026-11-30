import { initDebugLogger } from '@/lib/debugLogger'
import { markTimeOrigin, startupProbe } from '@/lib/startupTrace'
import { createApp, nextTick } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router, { APP_LAYOUT_ROUTE } from './router'
import { useLabelFilterStore } from '@/stores/labelFilterStore'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { createScoutClient, ScoutClientKey, isWailsMode } from '@/services/scoutClient'
import { installStaleBundleRecovery } from '@/lib/staleBundle'
import { installExtension } from '@/extensions/registry'
import { laidInExtension } from '@/extensions/load'
import './styles/globals.css'

// Must be first -- captures all subsequent console output
initDebugLogger()

// D0/D1 — startup trace (see lib/startupTrace.ts). D0 is the document's own
// zero; D1 is the first statement of the entry module, i.e. the point by which
// the bundle has been fetched, parsed and started evaluating.
markTimeOrigin()
startupProbe('D1', 'main-module-start')

// The extension first: stores read it from their first use and the
// router must hold its routes before the first navigation (app.use(router)
// resolves the current URL — a cold deep link into an extension's page).
// Desktop runs the core alone, whatever is laid into the tree (its build does
// not even carry the extension, vite.config.ts coreOnlyOutsideWeb); the web
// build runs with the extension when one is laid in (src/enterprise/index.ts).
const extension = isWailsMode ? {} : (laidInExtension() ?? {})
installExtension(extension)
for (const route of extension.routes ?? []) router.addRoute(APP_LAYOUT_ROUTE, route)

const app = createApp(App)

app.use(createPinia())
app.use(router)
// Server only: Desktop's bundle lives in its binary and cannot go stale.
if (!isWailsMode) installStaleBundleRecovery(router)

// Inject router into labelFilterStore (enables syncToUrl()).
// Called here — after both Pinia and router are installed.
// Cannot be called at module scope in router/index.ts — that file is imported
// before Pinia is installed, so useLabelFilterStore() would fail there.
const labelFilterStore = useLabelFilterStore()
labelFilterStore.initRouter(router)

// Inject router into fieldFilterStore (enables syncToUrl()).
// Same pattern as labelFilterStore above.
const fieldFilterStore = useFieldFilterStore()
fieldFilterStore.initRouter(router)

// Create and provide Scout client
const scoutClient = createScoutClient()
app.provide(ScoutClientKey, scoutClient)

// Note: adapters no longer expose connect() -- side-effect subscriptions
// (Wails event listeners, gRPC-Web interceptors) are wired in their
// constructors. App.vue's onMounted awaits runtimeConfig.init() first
// in web mode so downstream consumers (e.g. SCOUT_FIELD_MANAGER read by
// apply flows and SettingsPage) see populated values, then
// clustersStore.initWithRetry() verifies transport readiness via lazy
// listClusters() retry.

// Monaco is deliberately absent from this file. Registering its themes here
// made the editor a static dependency of the entry chunk: Vite emitted a
// <link rel="modulepreload"> for a 3.75 MB chunk into index.html, the document
// could not finish loading until it was fetched and evaluated, and on Windows
// the window is not shown until the document finishes. Registration now happens
// in useMonacoEditor, inside the lazy chunk — see lib/monacoThemes.ts.

// D2/D3 bracket the synchronous mount; D6 is the first frame the compositor
// actually produced. On Windows D6 is worth reading against the Go-side C2: the
// webview is not visible until wails' navigationCompleted handler shows the
// window, and a hidden renderer throttles its frame loop.
startupProbe('D2', 'before-mount')
app.mount('#app')
startupProbe('D3', 'after-mount')

nextTick(() => {
  requestAnimationFrame(() => startupProbe('D6', 'first-frame'))
})
