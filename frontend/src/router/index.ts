import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { getStoredToken } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const routes: RouteRecordRaw[] = [
  {
    path: '/register',
    name: 'register',
    component: () => import('@/views/RegisterView.vue'),
    meta: { title: '首次注册', public: true },
  },
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/LoginView.vue'),
    meta: { title: '登录', public: true },
  },
  {
    path: '/forgot',
    name: 'forgot',
    component: () => import('@/views/ForgotPasswordView.vue'),
    meta: { title: '重置密码', public: true },
  },
  {
    path: '/',
    component: () => import('@/layouts/AppLayout.vue'),
    children: [
      {
        path: '',
        name: 'overview',
        component: () => import('@/views/OverviewView.vue'),
        meta: { title: '概览', menuKey: 'overview' },
      },
      {
        path: 'nodes',
        name: 'nodes',
        component: () => import('@/views/NodesView.vue'),
        meta: { title: '节点管理', menuKey: 'nodes' },
      },
      {
        path: 'nodes/:id',
        name: 'node-detail',
        component: () => import('@/views/NodeDetailView.vue'),
        meta: { title: '节点详情', menuKey: 'nodes' },
      },
      {
        path: 'rules',
        name: 'rules',
        component: () => import('@/views/RulesView.vue'),
        meta: { title: '转发规则', menuKey: 'rules' },
      },
      {
        path: 'logs',
        name: 'logs',
        component: () => import('@/views/LogsView.vue'),
        meta: { title: '日志中心', menuKey: 'logs' },
      },
      {
        path: 'settings',
        name: 'settings',
        component: () => import('@/views/SettingsView.vue'),
        meta: { title: '系统设置', menuKey: 'settings' },
      },
    ],
  },
  {
    path: '/:pathMatch(.*)*',
    redirect: '/',
  },
]

const router = createRouter({
  history: createWebHistory('/'),
  routes,
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  const token = getStoredToken()
  const isPublic = Boolean(to.meta.public)

  if (!token) {
    const initialized = await auth.checkStatus()
    if (!initialized && to.path !== '/register') {
      return { path: '/register' }
    }
    if (initialized && to.path === '/register') {
      return { path: '/login' }
    }
    if (!isPublic) {
      return { path: '/login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : undefined }
    }
  } else if (to.path === '/login' || to.path === '/register' || to.path === '/forgot') {
    return { path: '/' }
  }

  const title = to.meta.title as string | undefined
  document.title = title ? `${title} - Forward-Go` : 'Forward-Go 转发面板'
  return true
})

export default router
