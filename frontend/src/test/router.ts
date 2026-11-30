/**
 * router.ts — a router for component tests: memory history and one catch-all
 * route, for components that call useRouter() / useRoute() (a link that
 * navigates on click) when the test only renders them. A test of navigation
 * itself builds its own routes.
 */
import { afterEach, beforeEach } from 'vitest'
import { config } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'

export function testRouter(): Router {
  return createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:path(.*)*', component: { render: () => null } }],
  })
}

/**
 * Installs a fresh testRouter() in every mount() of the calling test file,
 * whatever options each mount passes. Call it once at the top of the file.
 */
export function useTestRouter(): void {
  let router: Router | undefined
  beforeEach(() => {
    router = testRouter()
    config.global.plugins.push(router)
  })
  afterEach(() => {
    config.global.plugins = config.global.plugins.filter((plugin) => plugin !== router)
  })
}
