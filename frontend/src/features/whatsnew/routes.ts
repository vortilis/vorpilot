/**
 * routes.ts — where the notes of every release are: Settings → About,
 * scrolled to What's new (SettingsPage reads ?section). Its own module so the
 * sidebar footer links there without pulling in the dialog's dependencies.
 */
export const WHATS_NEW_SETTINGS = { path: '/settings', query: { section: 'whats-new' } } as const
