/**
 * useCreatePage.ts — what every create page does around its form
 * (CreatePageShell): the namespace that follows the sidebar's until the user
 * picks one here, the create (useCreateFlow), the preview (with the objects
 * made after this one, model.dependents), the question before leaving (it
 * names those objects too), the reload question on Server (asked during a
 * create even with nothing entered) and the keys.
 *
 * Leaving and keys follow createPageRules.ts: leaving with something entered
 * asks first (not for a sidebar namespace switch, not after a create or Open
 * in YAML, not when the cluster has left the catalog); Esc is Cancel,
 * Cmd/Ctrl+Enter is Create, a key in an open list belongs to it.
 *
 * "Something entered" is the object changed since the page opened (without
 * the namespace, which follows the sidebar, nor what the kind says follows it
 * too: model.dropFollowed), text typed that is not valid yet
 * (valid text is in the object already), or what the kind keeps outside the
 * object (model.dirty). What a schema seeds later (the generic page:
 * required fields, defaults) is never something entered: it joins the
 * object the page opened with (model.bindFlow's seeded).
 *
 * Cancel goes back in history when the page was opened from this kind's
 * list (its alias, namespace and filter stay as they were); otherwise to the
 * kind's list with the sidebar's namespace. A create replaces the page with
 * the new object's, so Back from there never returns to the used form; a
 * create that ends while the leave question is open waits for its answer.
 *
 * A dry-run that passes with the API server's warnings stops the create
 * (useCreateFlow): Cmd+Enter then means Create anyway, as the button does. The
 * notice of what the create drew beyond them is queued before onCreated, so it
 * opens on the new object's page — after the leave question, which is a
 * confirmation and holds it.
 */
import { computed, onMounted, onUnmounted, ref, watch, type ComputedRef, type Ref } from 'vue'
import {
  NavigationFailureType, isNavigationFailure, onBeforeRouteLeave, onBeforeRouteUpdate, useRouter, type RouteLocationNormalized,
} from 'vue-router'
import { previousRoute } from '@/router/previousRoute'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useKeyboardManager } from '@/composables/keyboard/useKeyboardManager'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { isDesktopMode } from '@/composables/usePlatform'
import { writeValue, type FormDoc } from '../createForm/formDoc'
import { objectName } from '../createForm/objectNames'
import { cloneObject, pruneObject } from '../createForm/objectBuild'
import { isLeavingUpdate, keyAction, mustAskToLeave } from '../createForm/createPageRules'
import { leaveLocation, resourceKeyOf, type CreateTarget } from '../createForm/createTargets'
import { withDependents, type Dependents } from '../createForm/dependents'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import { useCreateFlow, type CreateSubject } from './useCreateFlow'

/** What the frame hands a form that needs the create's state (the generic page). */
export interface CreatePageBinding {
  /** A create is under way: a schema that comes now waits for its end. */
  busy: () => boolean
  /** Root fields the schema seeded: part of the object the page opened with, not entered. */
  seeded: (fields: Record<string, unknown>) => void
}

/** The form a create page frames: the shared state (useCreateDoc) and what the kind adds. */
export interface CreatePageModel {
  doc: FormDoc
  namespace: ComputedRef<string>
  generalErrors: Ref<string[]>
  validate(): boolean
  interpret(response: ApplyManifestResponse, subject: CreateSubject): boolean
  manifest(mask?: boolean): string
  /** Entered state the object does not show. */
  dirty?(): boolean
  /** After failed checks or a refusal with field errors: bring the first error into view. */
  showFirstError?(): void
  /** After an identity change, besides asking about access again. */
  onIdentityChange?(): void
  /** Drops from a copy of the object what follows the sidebar's namespace besides metadata.namespace (not entered). */
  dropFollowed?(copy: Record<string, unknown>): void
  /** After every create attempt. */
  afterCreate?(): void
  /** Called once the create exists, with what the form may read of it. */
  bindFlow?(binding: CreatePageBinding): void
  /** The objects made after this one (useCreateFlow); the preview and Open in YAML show them too. */
  dependents?(): Dependents | null
  /** Why Create is blocked now ('' when it is not); the form shows the reason where it applies. */
  blocked?(): string
  /** Asked before Open in YAML, with the dependents it would carry; false stays on the page. */
  confirmOpenInYaml?(dependents: Dependents | null): Promise<boolean>
}

type PageExtra =
  | 'dirty' | 'showFirstError' | 'onIdentityChange' | 'dropFollowed' | 'afterCreate' | 'bindFlow' | 'dependents' | 'blocked'
  | 'confirmOpenInYaml'

/** The frame's view of a form (useCreateDoc's state), with what the kind adds. */
export function pageModel(
  form: Pick<CreatePageModel, 'doc' | 'namespace' | 'generalErrors' | 'validate' | 'interpret' | 'manifest'>,
  extra: Pick<CreatePageModel, PageExtra> = {},
): CreatePageModel {
  const { doc, namespace, generalErrors, validate, interpret, manifest } = form
  return { doc, namespace, generalErrors, validate, interpret, manifest, ...extra }
}

export interface CreatePageOptions {
  clusterId: string
  target: CreateTarget
  model: CreatePageModel
}

export function useCreatePage(options: CreatePageOptions) {
  const { model, target } = options
  const { doc } = model
  const router = useRouter()
  const clusters = useClustersStore()
  const context = useContextStore()
  const discovery = useDiscoveryStore()
  const dialogs = useActionDialogsStore()
  const resourceKey = resourceKeyOf(target)

  // ─── namespace: follows the sidebar until picked here ──────────────────────
  const namespaceEdited = ref(false)
  watch(() => context.namespace, ns => {
    if (target.namespaced && ns && !namespaceEdited.value) writeValue(doc, ['metadata', 'namespace'], ns)
  })
  const namespaceModel = computed({
    get: () => model.namespace.value,
    set: (next: string) => {
      namespaceEdited.value = true
      writeValue(doc, ['metadata', 'namespace'], next.trim() || undefined)
    },
  })
  const namespaceOptions = computed(() => context.namespaces.map(value => ({ value })))

  // ─── create, preview ───────────────────────────────────────────────────────
  let leaving = false
  /** The leave question while it is open: its answer (true: leave). */
  let asking: Promise<boolean> | null = null
  const showPreview = ref(false)
  const preview = computed(() => (showPreview.value ? withDependents(model.manifest(true), model.dependents?.() ?? null) : ''))

  function hideForErrors(): void {
    showPreview.value = false
    model.showFirstError?.()
  }

  const flow = useCreateFlow({
    clusterId: options.clusterId,
    target,
    namespace: () => model.namespace.value,
    name: () => objectName(doc),
    manifest: mask => model.manifest(mask),
    validate: () => {
      const valid = model.validate()
      if (!valid) hideForErrors()
      return valid
    },
    interpret: (response, subject) => {
      const ok = model.interpret(response, subject)
      if (!ok && Object.keys(doc.errors).length > 0) hideForErrors()
      return ok
    },
    onCreated: subject => {
      leaving = true
      const toObject = () => void router.replace({
        path: `/c/${encodeURIComponent(options.clusterId)}/${encodeURIComponent(resourceKey)}/${encodeURIComponent(subject.name)}`,
        query: subject.namespace ? { ns: subject.namespace } : undefined,
      })
      // The leave question is open (Back or a link during the create): a
      // navigation now would cut the one waiting for the answer and leave the
      // address and the page apart. The answer decides: Leave goes where the
      // user asked, Stay goes to the new object.
      if (asking) void asking.then(left => { if (!left) toObject() })
      else toObject()
    },
    beforeOpenInYaml: () => { leaving = true },
    afterCreate: () => model.afterCreate?.(),
    dependents: model.dependents && (() => model.dependents!()),
    blocked: model.blocked && (() => model.blocked!()),
    confirmOpenInYaml: model.confirmOpenInYaml && (dependents => model.confirmOpenInYaml!(dependents)),
  })
  const generalErrors = computed(() => [...model.generalErrors.value, ...flow.generalErrors.value])

  onIdentityChange(() => {
    flow.recheckAccess()
    model.onIdentityChange?.()
  })

  function togglePreview(): void {
    if (showPreview.value || model.validate()) showPreview.value = !showPreview.value
    else model.showFirstError?.()
  }

  // ─── leaving ───────────────────────────────────────────────────────────────
  /**
   * The object as it would be sent, without the namespace (it follows the
   * sidebar): a name typed and erased leaves empty parts behind that do not count.
   */
  function snapshot(object: Record<string, unknown>): string {
    const copy = pruneObject(object, () => false)
    delete (copy.metadata as Record<string, unknown> | undefined)?.namespace
    model.dropFollowed?.(copy)
    return JSON.stringify(copy)
  }
  // The object the page opened with: a copy, so edits of seeded fields never reach it.
  const baseline = cloneObject(doc.object)
  let initial = snapshot(baseline)
  const isDirty = () =>
    [...doc.drafts.values()].some(draft => draft.error) || (model.dirty?.() ?? false) || snapshot(doc.object) !== initial

  model.bindFlow?.({
    busy: () => flow.busy.value,
    seeded: fields => {
      for (const [name, value] of Object.entries(fields)) baseline[name] = cloneObject(value)
      initial = snapshot(baseline)
    },
  })

  function clusterLeft(): boolean {
    return clusters.isLive && !clusters.getCluster(options.clusterId)
  }

  async function mayLeave(): Promise<boolean> {
    if (!mustAskToLeave({ leaving, clusterLeft: clusterLeft(), dirty: isDirty() })) return true
    asking = askToLeave()
    try {
      return await asking
    } finally {
      asking = null
    }
  }

  async function askToLeave(): Promise<boolean> {
    // During a create, the set it fixed; else what the form would make now.
    const dependents = (flow.busy.value ? flow.pending.value : model.dependents?.())?.objects ?? []
    let message = 'What you entered on this page will be lost.'
    if (flow.creatingDependents.value) {
      message = `The ${target.kind} exists; the objects after it are still being created. ${message}`
    } else if (flow.creating.value) {
      message = `The create is under way: the object may still appear. ${message}`
    }
    const answer = await dialogs.confirm({
      title: `Leave without creating the ${target.kind}?`,
      message,
      resourceNames: [`${target.kind} ${objectName(doc) || '(unnamed)'}`, ...dependents.map(dep => `${dep.kind} ${dep.name}`)],
      confirmLabel: 'Leave',
      warning: true,
    })
    return answer === 'confirm'
  }

  onBeforeRouteLeave(() => mayLeave())
  onBeforeRouteUpdate((to: RouteLocationNormalized, from: RouteLocationNormalized) =>
    isLeavingUpdate(to, from) ? mayLeave() : true)

  /**
   * The previous history entry is this kind's list on this cluster, however
   * its address names the kind (a bare plural from quick access, an alias):
   * resolved as the list resolved it. The entry's back must be the route the
   * app came from: an address typed into the tab keeps the back of the page
   * before it (previousRoute.ts), and Back would land on that page instead.
   */
  function cameFromList(): boolean {
    const back: unknown = window.history.state?.back
    const previous = previousRoute()
    if (typeof back !== 'string' || previous?.fullPath !== back) return false
    return previous.name === 'resource-list'
      && previous.params.cluster === options.clusterId
      && discovery.resolveResourceKey(String(previous.params.resourceType)) === resourceKey
  }

  // A held Esc or a double click must not go back twice.
  let cancelling = false
  async function cancel(): Promise<void> {
    if (cancelling) return
    cancelling = true
    if (!(await mayLeave())) {
      cancelling = false
      return
    }
    leaving = true
    // A navigation another guard stopped leaves the page as it was: Cancel and the leave question work again.
    const stayed = () => {
      leaving = false
      cancelling = false
    }
    if (cameFromList()) {
      // Back returns nothing to wait for: the next navigation's end says how it went.
      const off = router.afterEach((_to, _from, failure) => {
        off()
        if (isNavigationFailure(failure, NavigationFailureType.aborted)) stayed()
      })
      router.back()
      return
    }
    if (await router.push(leaveLocation(options.clusterId, resourceKey, context.namespace))) stayed()
  }

  /**
   * A reload during a create cuts it on Server (the second call above all):
   * asked even with nothing entered, and even after the page is left, until
   * the create ends.
   */
  let unmounted = false
  function onBeforeUnload(event: BeforeUnloadEvent): void {
    if (!flow.creating.value && (leaving || unmounted || !isDirty())) return
    event.preventDefault()
    event.returnValue = ''
  }
  if (!isDesktopMode()) {
    const remove = () => window.removeEventListener('beforeunload', onBeforeUnload)
    onMounted(() => window.addEventListener('beforeunload', onBeforeUnload))
    onUnmounted(() => {
      unmounted = true
      if (flow.creating.value) void flow.settled().then(remove)
      else remove()
    })
  }

  // ─── keys ──────────────────────────────────────────────────────────────────
  const keyboard = useKeyboardManager()
  const LAYER = 'create-page'

  function onKey(event: KeyboardEvent): boolean | 'pass' {
    switch (keyAction(event, document.activeElement)) {
      case 'pass':
        return 'pass'
      case 'cancel':
        void cancel()
        return true
      case 'create':
        void flow.create()
        return true
      case 'swallow':
        return true
      default:
        return false
    }
  }

  onMounted(() => keyboard.registerLayer({ id: LAYER, priority: 20, handlers: new Map([['*', onKey]]), enabled: true }))
  onUnmounted(() => keyboard.unregisterLayer(LAYER))

  return { flow, namespaceModel, namespaceOptions, showPreview, preview, generalErrors, togglePreview, cancel }
}
