/**
 * NavUser - User menu in sidebar footer
 *
 * Based on shadcn sidebar-07 NavUser component
 * Shows user avatar, name, email with dropdown menu
 * Includes theme switcher
 */
<script setup lang="ts">
import { computed } from "vue"
import {
  ChevronsUpDown,
  LogOut,
  Palette,
  Check,
  Settings,
  Shield,
} from "lucide-vue-next"
import { useRouter } from "vue-router"

import {
  Avatar,
  AvatarFallback,
  AvatarImage,
} from "@/components/ui/avatar"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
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
import { useIdentity } from "@/composables/useIdentity"
import { isDesktopMode } from "@/composables/usePlatform"
import { signOut } from "@/lib/signOut"
import { extension } from "@/extensions/registry"
import { storeToRefs } from "pinia"

const { user } = defineProps<{
  user: {
    name: string
    email: string
    avatar: string
  }
}>()

const { isMobile } = useSidebar()
const router = useRouter()

const themeStore = useThemeStore()
const { theme } = storeToRefs(themeStore)
// themes is a plain array, not a ref - access directly from store
const { themes } = themeStore

/** Platform check: hide logout in desktop mode (no OIDC) */
const isDesktop = isDesktopMode()

const identity = useIdentity()
/** Entries an extension adds after Settings (each renders its own item or nothing). */
const extraItems = extension().userMenu ?? []

/** Initials for avatar fallback (first 2 chars of name, uppercased) */
const initials = computed(() => {
  const name = user.name || ''
  if (name.length <= 2) return name.toUpperCase()
  return name.slice(0, 2).toUpperCase()
})

/** OIDC logout (lib/signOut.ts). */
function handleLogout() {
  signOut()
}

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
            size="lg"
            class="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
          >
            <Avatar class="h-8 w-8 rounded-lg">
              <AvatarImage :src="user.avatar" :alt="user.name" />
              <AvatarFallback class="rounded-lg">
                {{ initials }}
              </AvatarFallback>
            </Avatar>
            <div class="grid flex-1 text-left text-sm leading-tight">
              <span class="truncate font-medium">{{ user.name }}</span>
              <span class="truncate text-xs">{{ user.email }}</span>
            </div>
            <ChevronsUpDown class="ml-auto size-4" />
          </SidebarMenuButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          class="w-(--reka-dropdown-menu-trigger-width) min-w-56 rounded-lg"
          :side="isMobile ? 'bottom' : 'right'"
          align="end"
          :side-offset="4"
        >
          <DropdownMenuLabel class="p-0 font-normal">
            <div class="flex items-center gap-2 px-1 py-1.5 text-left text-sm">
              <Avatar class="h-8 w-8 rounded-lg">
                <AvatarImage :src="user.avatar" :alt="user.name" />
                <AvatarFallback class="rounded-lg">
                  {{ initials }}
                </AvatarFallback>
              </Avatar>
              <div class="grid flex-1 text-left text-sm leading-tight">
                <span class="truncate font-semibold">{{ user.name }}</span>
                <span class="truncate text-xs">{{ user.email }}</span>
              </div>
            </div>
          </DropdownMenuLabel>
          <!-- The user's groups, where the deployment names them; with a note,
               also when there are none (the note says why) -->
          <div v-if="identity.groups.length > 0 || identity.groupsNote" class="px-2 py-1.5">
            <div class="flex items-center gap-1 mb-1">
              <Shield class="size-3 text-muted-foreground" />
              <span class="text-xs text-muted-foreground">Groups</span>
            </div>
            <p v-if="identity.groups.length === 0" class="text-xs text-muted-foreground" data-testid="nav-user-no-groups">None</p>
            <div v-else class="flex flex-wrap gap-1">
              <span
                v-for="group in identity.groups"
                :key="group"
                class="inline-flex items-center rounded-xs bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
              >
                {{ group }}
              </span>
            </div>
            <p v-if="identity.groupsNote" class="mt-1 text-xs text-muted-foreground" data-testid="nav-user-groups-note">
              {{ identity.groupsNote }}
            </p>
          </div>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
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
            <DropdownMenuItem @click="router.push('/settings')">
              <Settings class="mr-2 size-4" />
              Settings
            </DropdownMenuItem>
            <component :is="item" v-for="(item, index) in extraItems" :key="index" />
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuItem v-if="!isDesktop" @click="handleLogout">
            <LogOut />
            Log out
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  </SidebarMenu>
</template>
