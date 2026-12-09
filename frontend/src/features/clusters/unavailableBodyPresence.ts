/**
 * unavailableBodyPresence.ts — whether the routed view shows the cluster
 * page's body in place of its content right now. The app layout reads it to
 * hold back what would repeat the body: the sign-in banner and the dimming of
 * frozen data have nothing to dim or warn about while the body is shown.
 *
 * The body registers itself while it is on screen: mounted or activated in,
 * deactivated (a KeepAlive'd view going to the cache) or unmounted out.
 */
import { computed, onActivated, onDeactivated, onMounted, onUnmounted, shallowRef } from 'vue'

const shown = shallowRef(new Set<symbol>())

/** True while some unavailable body is on screen. */
export const unavailableBodyShown = computed(() => shown.value.size > 0)

/** Called from the body's setup: registers it while it is on screen. */
export function useUnavailableBodyPresence(): void {
  const id = Symbol('unavailable-body')
  const add = () => {
    if (shown.value.has(id)) return
    shown.value = new Set(shown.value).add(id)
  }
  const remove = () => {
    if (!shown.value.has(id)) return
    const next = new Set(shown.value)
    next.delete(id)
    shown.value = next
  }
  onMounted(add)
  onActivated(add)
  onDeactivated(remove)
  onUnmounted(remove)
}
