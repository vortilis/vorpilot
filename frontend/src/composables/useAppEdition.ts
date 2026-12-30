/**
 * useAppEdition - what the running deployment offers
 *
 * Provides reactive capability refs. There are no per-feature tiers: Desktop
 * is free and has everything; a server deployment is either running or
 * blocked as a whole.
 *
 * Where the facts come from: the Wails binary is Desktop, decided here
 * whatever a source says. In a browser, the edition source of the installed
 * extension (extensions/types.ts EditionFacts) — it states capabilities, and
 * which deployment it is stays its own. Without one a browser is Server CE,
 * the only server deployment the core runs as: known at once, behind an OIDC
 * perimeter (Server CE always runs behind one), without port-forward or a
 * user block.
 *
 * Capabilities:
 *   known                — the deployment is known; false only during a
 *                          server's cold start, when nothing below is offered.
 *   hasLogout            — an OIDC perimeter fronts the app. A pure redirect to
 *                          oauth2-proxy; Server CE has it too (auth-only perimeter).
 *   portForwardAvailable — Desktop; a server whose source offers it (never
 *                          Server CE: Scout refuses port-forward there).
 *   showsUser            — the user block (NavUser) instead of the compact one.
 *   editionLabel         — the edition in the sidebar footer; '' on Desktop.
 *   footerLabel          — the source's replacement for it, with a tone.
 */
import { computed } from 'vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { extension } from '@/extensions/registry'
import type { EditionFacts, EditionSource } from '@/extensions/types'

/** The core alone: a browser is Server CE behind its OIDC perimeter. */
const CORE_SERVER_FACTS: EditionFacts = Object.freeze({
  known: true,
  label: 'Server CE',
  portForward: false,
  userBlock: false,
  oidc: true,
})

const coreEdition: EditionSource = () => CORE_SERVER_FACTS

export function useAppEdition() {
  // Resolved on every call, never cached at module level: a store or component
  // created before the extension was installed must not keep the core's facts.
  const source = extension().edition ?? coreEdition
  const facts = computed(() => source())

  /** Desktop is static at runtime and decided before any source is read. */
  const desktop = isDesktopMode()

  /**
   * The deployment is known. Desktop always — so it never waits on cold start;
   * a server once its source says so.
   */
  const known = computed(() => desktop || facts.value.known)

  /**
   * OIDC logout. A pure redirect to oauth2-proxy — needs no Scout session, so
   * Server CE has it too: CE runs OIDC as a perimeter gate and its users are
   * authenticated. Never on Desktop. Not gated on `known`: the perimeter is a
   * fact of its own.
   */
  const hasLogout = computed(() => !desktop && facts.value.oidc)

  /**
   * Port-forward is offered on Desktop and where the source offers it. False
   * while the deployment is unknown, so no entry point flashes on a Server CE
   * cold start.
   */
  const portForwardAvailable = computed(() =>
    desktop || (facts.value.known && facts.value.portForward)
  )

  /** NavUser instead of NavCompact: never on Desktop, never before known. */
  const showsUser = computed(() =>
    !desktop && facts.value.known && facts.value.userBlock
  )

  /**
   * The edition in the sidebar footer; '' on Desktop (free, no edition) and
   * before the deployment is known, so the version stays visible either way.
   */
  const editionLabel = computed(() =>
    desktop || !facts.value.known ? '' : facts.value.label
  )

  /**
   * The source's footer label replacing the edition label, if any — only where
   * there is an edition label (never on Desktop, never before known).
   */
  const footerLabel = computed(() =>
    editionLabel.value ? (facts.value.footerLabel ?? null) : null
  )

  return {
    known,
    hasLogout,                   // OIDC perimeter
    portForwardAvailable,        // not on Server CE
    showsUser,                   // NavUser
    editionLabel,                // footer edition, '' for none
    footerLabel,                 // e.g. a trial's days left
  }
}
