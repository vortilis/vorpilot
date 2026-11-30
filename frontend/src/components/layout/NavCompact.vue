/**
 * NavCompact - Compact sidebar footer for editions without authentication
 *
 * Replaces NavUser when useAppEdition().showsUser is false (Desktop, Server CE,
 * and wherever the edition source offers no user block). Shows Application icon with dropdown:
 * Theme submenu + Settings link + Reload App (desktop) + Sign out (when an OIDC
 * perimeter is present, hasLogout). No avatar, no user info — those need a session.
 *
 * In collapsed sidebar: SidebarMenuButton renders icon-only with tooltip.
 * Uses DropdownMenuPortal for SubContent to handle overflow in collapsed state.
 *
 * Note: min-w-48 (not min-w-56 like NavUser) because menu is simpler
 * (no avatar label, no logout section).
 */
<script setup lang="ts">
import {
  Settings,
  Palette,
  Check,
  RefreshCw,
  LogOut,
} from "lucide-vue-next"
import { useRouter } from "vue-router"
import { useAppEdition } from "@/composables/useAppEdition"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
  DropdownMenuSubContent,
  DropdownMenuPortal,
} from "@/components/ui/dropdown-menu"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import { useThemeStore, type ThemeName } from "@/stores/themeStore"
import { signOut } from "@/lib/signOut"
import { storeToRefs } from "pinia"
import { reloadApp, isDesktopMode } from "@/composables/usePlatform"

const { isMobile } = useSidebar()
const router = useRouter()

const themeStore = useThemeStore()
const { theme } = storeToRefs(themeStore)
const { themes } = themeStore

const isDesktop = isDesktopMode()

// OIDC logout is offered whenever an oauth2-proxy perimeter fronts this Scout —
// including Server CE, which authenticates users but does not tell them apart.
// Keyed on the edition source's perimeter fact, so the item never
// flashes a dead redirect while the deployment is still unknown.
const { hasLogout } = useAppEdition()

/** OIDC logout (lib/signOut.ts), shared with NavUser. */
function handleLogout() {
  signOut()
}

// TODO: move to shared constant if ThemeSubmenu.vue is extracted in future
const themeLabels: Record<ThemeName, string> = {
  dark: "Dark",
  light: "Light",
  monokai: "Monokai",
  dracula: "Dracula",
}
</script>

<template>
  <SidebarMenu>
    <SidebarMenuItem>
      <DropdownMenu>
        <DropdownMenuTrigger as-child>
          <SidebarMenuButton
            tooltip="Application"
            class="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
          >
            <Settings class="size-4" />
            <span>Application</span>
          </SidebarMenuButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          class="w-(--reka-dropdown-menu-trigger-width) min-w-48 rounded-lg"
          :side="isMobile ? 'bottom' : 'right'"
          align="end"
          :side-offset="4"
        >
          <DropdownMenuGroup>
            <!-- Theme submenu — mirrors NavUser, intentional duplication for 2 consumers -->
            <DropdownMenuSub>
              <DropdownMenuSubTrigger>
                <Palette class="mr-2 size-4" />
                Theme
              </DropdownMenuSubTrigger>
              <DropdownMenuPortal>
                <DropdownMenuSubContent>
                  <DropdownMenuItem
                    v-for="t in themes"
                    :key="t"
                    @click="themeStore.setTheme(t)"
                  >
                    <Check
                      class="mr-2 size-4"
                      :class="theme === t ? 'opacity-100' : 'opacity-0'"
                    />
                    {{ themeLabels[t] }}
                  </DropdownMenuItem>
                </DropdownMenuSubContent>
              </DropdownMenuPortal>
            </DropdownMenuSub>
            <DropdownMenuSeparator />
            <DropdownMenuItem @click="router.push('/settings')">
              <Settings class="mr-2 size-4" />
              Settings
            </DropdownMenuItem>
          </DropdownMenuGroup>
          <template v-if="isDesktop">
            <DropdownMenuSeparator />
            <DropdownMenuItem
              class="text-destructive/70 focus:text-destructive"
              @click="reloadApp()"
            >
              <RefreshCw class="mr-2 size-4" />
              Reload App
            </DropdownMenuItem>
          </template>
          <!-- OIDC Sign out — Server CE and any perimeter-fronted Scout.
               Conditional (hasLogout): a desktop build has no oauth2-proxy, so an
               unconditional item would redirect nowhere. -->
          <template v-if="hasLogout">
            <DropdownMenuSeparator />
            <DropdownMenuItem @click="handleLogout">
              <LogOut class="mr-2 size-4" />
              Sign out
            </DropdownMenuItem>
          </template>
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  </SidebarMenu>
</template>
