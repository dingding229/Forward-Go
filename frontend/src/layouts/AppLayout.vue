<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { NTag, type MenuOption } from 'naive-ui'
import { nodesApi, systemApi } from '@/api'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore, type ThemeMode } from '@/stores/theme'
import type { SystemInfo } from '@/types/api'
import SvgIcon, { type IconName } from '@/components/SvgIcon.vue'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const themeStore = useThemeStore()

const collapsed = ref(false)
const mobileDrawerOpen = ref(false)
const isMobile = ref(typeof window !== 'undefined' ? window.innerWidth < 780 : false)
const upgradeCount = ref(0)
const sysInfo = ref<SystemInfo | null>(null)

function handleResize() {
  isMobile.value = window.innerWidth < 780
  if (!isMobile.value) {
    mobileDrawerOpen.value = false
  }
}

async function loadMeta() {
  try {
    const [info, nodes] = await Promise.all([systemApi.info(), nodesApi.list()])
    sysInfo.value = info
    upgradeCount.value = nodes.filter((n) => n.upgrade_available).length
  } catch {
    // ignore background meta fetch error
  }
}

onMounted(() => {
  window.addEventListener('resize', handleResize)
  if (!authStore.loadedMe && authStore.isAuthenticated) {
    authStore.fetchMe().catch(() => {})
  }
  loadMeta()
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
})

function renderIcon(name: IconName) {
  return () => h(SvgIcon, { name, size: 17 })
}

const menuOptions = computed<MenuOption[]>(() => [
  { label: '概览', key: 'overview', icon: renderIcon('overview') },
  {
    label: () =>
      h('div', { style: 'display:flex;align-items:center;justify-content:space-between;width:100%' }, [
        h('span', '节点管理'),
        upgradeCount.value > 0 && !collapsed.value
          ? h(
              NTag,
              { size: 'tiny', type: 'warning', bordered: false, round: true },
              () => `${upgradeCount.value} 可更新`,
            )
          : null,
      ]),
    key: 'nodes',
    icon: renderIcon('nodes'),
  },
  { label: '转发规则', key: 'rules', icon: renderIcon('rules') },
  { label: '日志', key: 'logs', icon: renderIcon('logs') },
  { label: '系统设置', key: 'settings', icon: renderIcon('settings') },
])

const activeKey = computed(() => (route.meta.menuKey as string) || 'overview')

function handleMenuSelect(key: string) {
  const pathMap: Record<string, string> = {
    overview: '/',
    nodes: '/nodes',
    rules: '/rules',
    logs: '/logs',
    settings: '/settings',
  }
  router.push(pathMap[key] || '/')
  mobileDrawerOpen.value = false
}

const themeIcon = computed<IconName>(() => {
  if (themeStore.mode === 'light') return 'sun'
  if (themeStore.mode === 'dark') return 'moon'
  return 'monitor'
})

const themeLabel = computed(() => {
  if (themeStore.mode === 'light') return '主题：亮色（点击切换）'
  if (themeStore.mode === 'dark') return '主题：暗色（点击切换）'
  return '主题：跟随系统（点击切换）'
})

function cycleTheme() {
  const order: ThemeMode[] = ['system', 'light', 'dark']
  const next = order[(order.indexOf(themeStore.mode) + 1) % order.length]
  themeStore.setMode(next)
}

const avatarLetter = computed(() => (authStore.username || 'A').slice(0, 1).toUpperCase())

function handleLogout() {
  authStore.logout()
  router.replace('/login')
}
</script>

<template>
  <n-layout has-sider class="app-layout">
    <n-layout-sider
      v-if="!isMobile"
      class="app-sider"
      bordered
      collapse-mode="width"
      :collapsed-width="64"
      :width="216"
      :collapsed="collapsed"
      show-trigger
      @collapse="collapsed = true"
      @expand="collapsed = false"
    >
      <div class="sider-inner">
        <div class="brand" :class="{ collapsed }" @click="router.push('/')">
          <span class="brand-logo">FG</span>
          <div v-if="!collapsed" class="brand-text">
            <span class="brand-name">Forward-Go</span>
            <span class="brand-sub">多节点转发面板</span>
          </div>
        </div>

        <div class="sider-menu-scroll">
          <n-menu
            class="sider-menu"
            :collapsed="collapsed"
            :collapsed-width="64"
            :collapsed-icon-size="18"
            :options="menuOptions"
            :value="activeKey"
            @update:value="handleMenuSelect"
          />
        </div>

        <div v-if="!collapsed && sysInfo" class="sider-foot">
          <div class="foot-title">集群版本</div>
          <div class="foot-row">
            <span>panel</span>
            <span class="foot-ver-wrap">
              <span class="mono">{{ sysInfo.version }}</span>
              <n-tag
                v-if="sysInfo.update_available"
                size="tiny"
                type="warning"
                :bordered="false"
                round
                style="cursor: pointer"
                @click="router.push('/settings')"
              >
                可升级
              </n-tag>
            </span>
          </div>
          <div class="foot-row"><span>fwd-agent</span><span class="mono">{{ sysInfo.agent_version || '-' }}</span></div>
          <div class="foot-row"><span>fwd-core</span><span class="mono">{{ sysInfo.core_version || '-' }}</span></div>
        </div>
      </div>
    </n-layout-sider>

    <n-drawer v-model:show="mobileDrawerOpen" placement="left" :width="228">
      <n-drawer-content body-content-style="padding: 0">
        <div class="brand" @click="handleMenuSelect('overview')">
          <span class="brand-logo">FG</span>
          <div class="brand-text">
            <span class="brand-name">Forward-Go</span>
            <span class="brand-sub">多节点转发面板</span>
          </div>
        </div>
        <n-menu :options="menuOptions" :value="activeKey" @update:value="handleMenuSelect" />
      </n-drawer-content>
    </n-drawer>

    <n-layout class="app-main-layout">
      <n-layout-header bordered class="top-header">
        <div class="header-left">
          <n-button
            v-if="isMobile"
            quaternary
            circle
            size="small"
            aria-label="打开菜单"
            @click="mobileDrawerOpen = true"
          >
            <template #icon><SvgIcon name="menu" :size="18" /></template>
          </n-button>
          <span class="header-title">{{ route.meta.title || 'Forward-Go' }}</span>
        </div>

        <div class="header-right">
          <n-tooltip trigger="hover">
            <template #trigger>
              <n-button quaternary size="small" :aria-label="themeLabel" @click="cycleTheme">
                <template #icon><SvgIcon :name="themeIcon" :size="16" /></template>
              </n-button>
            </template>
            {{ themeLabel }}
          </n-tooltip>

          <div class="user-pill">
            <span class="user-avatar">{{ avatarLetter }}</span>
            <span>{{ authStore.username || 'admin' }}</span>
          </div>

          <n-button quaternary size="small" @click="handleLogout">
            <template #icon><SvgIcon name="logout" :size="15" /></template>
            <span v-if="!isMobile">退出</span>
          </n-button>
        </div>
      </n-layout-header>

      <n-layout-content class="main-content">
        <div class="content-inner">
          <router-view />
        </div>
      </n-layout-content>
    </n-layout>
  </n-layout>
</template>

<style scoped>
.app-layout {
  height: 100vh;
  height: 100dvh;
  overflow: hidden;
}

.app-layout > :deep(.n-layout-scroll-container) {
  height: 100%;
  align-items: stretch;
  overflow: hidden;
}

.app-sider {
  height: 100%;
  flex-shrink: 0;
}

.app-sider :deep(.n-layout-sider-scroll-container) {
  height: 100%;
  overflow: hidden;
}

.sider-inner {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}

.sider-menu-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}

.sider-menu {
  padding-top: 6px;
}

.sider-foot {
  flex-shrink: 0;
  margin: 12px;
  padding: 11px 12px;
  border-radius: 10px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
  font-size: 12px;
}

.foot-title {
  font-weight: 600;
  margin-bottom: 4px;
  color: var(--fg-text);
}

.foot-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 6px;
  color: var(--fg-text-3);
  font-size: 11.5px;
  line-height: 1.65;
}

.foot-ver-wrap {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.app-main-layout {
  height: 100%;
  min-width: 0;
}

.app-main-layout > :deep(.n-layout-scroll-container) {
  height: 100%;
  overflow-y: auto;
  overflow-x: hidden;
  display: flex;
  flex-direction: column;
}

.brand {
  height: 58px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 16px;
  cursor: pointer;
  user-select: none;
  border-bottom: 1px solid var(--fg-border-subtle);
}

.brand.collapsed {
  justify-content: center;
  padding: 0;
}

.brand-logo {
  width: 32px;
  height: 32px;
  border-radius: 9px;
  background: var(--fg-primary-grad);
  color: #fff;
  font-weight: 800;
  font-size: 13px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-shadow: 0 6px 14px -4px rgba(2, 132, 199, 0.45);
  flex-shrink: 0;
}

.brand-text {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.brand-name {
  font-size: 14.5px;
  font-weight: 700;
  line-height: 1.25;
  white-space: nowrap;
}

.brand-sub {
  font-size: 11px;
  color: var(--fg-text-3);
  white-space: nowrap;
}

.top-header {
  height: 58px;
  padding: 0 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  position: sticky;
  top: 0;
  z-index: 20;
  flex-shrink: 0;
}

.header-left,
.header-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.header-title {
  font-size: 15.5px;
  font-weight: 600;
}

.user-pill {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 3px 10px 3px 4px;
  border-radius: 99px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border);
  font-size: 12.5px;
  font-weight: 500;
}

.user-avatar {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--fg-primary-grad);
  color: #fff;
  font-size: 11px;
  font-weight: 700;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.main-content {
  flex: 1 0 auto;
  overflow: visible;
}

.main-content > :deep(.n-layout-scroll-container) {
  overflow: visible;
  height: auto;
}

.content-inner {
  max-width: 1400px;
  margin: 0 auto;
  padding: 20px 22px 28px;
}

@media (max-width: 640px) {
  .top-header {
    padding: 0 12px;
  }
  .content-inner {
    padding: 12px;
  }
}
</style>
