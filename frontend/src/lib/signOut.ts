/**
 * signOut.ts — the OIDC sign-out of a server deployment: oauth2-proxy's
 * sign_out clears its cookie and redirects to the IdP logout, then to `rd`
 * ('/' from the menus; '/oauth2/start' to sign straight in again after an
 * expired session or an extension's refusal).
 *
 * The installed extension may drop what must not outlive the session first
 * (extensions/types.ts beforeSignOut): localStorage is scoped to the browser
 * profile, not to the session, so whatever stays there is readable by whoever
 * signs in next on this machine. Every sign-out goes through here, including
 * the auth-failure interceptor's. A failing hook does not keep the user signed in.
 */
import { extension } from '@/extensions/registry'

export function signOut(rd = '/'): void {
  try {
    extension().beforeSignOut?.()
  } catch (err) {
    console.error('[signOut] beforeSignOut failed:', err)
  }
  window.location.href = `/oauth2/sign_out?rd=${rd}`
}
