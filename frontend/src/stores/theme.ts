import { defineStore } from 'pinia'
import { computed, ref, watchEffect } from 'vue'
import { darkTheme, type GlobalThemeOverrides } from 'naive-ui'

export type ThemeMode = 'system' | 'light' | 'dark'

const THEME_KEY = 'fg_panel_theme'

export const useThemeStore = defineStore('theme', () => {
  const saved = localStorage.getItem(THEME_KEY) as ThemeMode | null
  const mode = ref<ThemeMode>(saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'system')

  const mediaQuery = typeof window !== 'undefined' ? window.matchMedia('(prefers-color-scheme: dark)') : null
  const systemDark = ref<boolean>(mediaQuery ? mediaQuery.matches : false)

  if (mediaQuery) {
    const onChange = (e: MediaQueryListEvent) => {
      systemDark.value = e.matches
    }
    mediaQuery.addEventListener('change', onChange)
  }

  const isDark = computed(() => (mode.value === 'system' ? systemDark.value : mode.value === 'dark'))
  const naiveTheme = computed(() => (isDark.value ? darkTheme : null))

  const themeOverrides = computed<GlobalThemeOverrides>(() =>
    isDark.value
      ? {
          common: {
            primaryColor: '#38bdf8',
            primaryColorHover: '#7dd3fc',
            primaryColorPressed: '#0284c7',
            primaryColorSuppl: '#818cf8',
            infoColor: '#38bdf8',
            successColor: '#34d399',
            warningColor: '#fbbf24',
            errorColor: '#f87171',
            borderRadius: '8px',
            bodyColor: '#0b1120',
            cardColor: '#111a2e',
            modalColor: '#111a2e',
            popoverColor: '#162238',
            tableColor: '#111a2e',
            tableHeaderColor: '#162238',
            tableColorHover: '#1d2c48',
            inputColor: '#162238',
            borderColor: '#233452',
            dividerColor: '#1a2842',
            textColorBase: '#f1f5f9',
            textColor1: '#f1f5f9',
            textColor2: '#a3b3c9',
            textColor3: '#7c90ac',
          },
          Card: {
            borderRadius: '12px',
            borderColor: '#233452',
          },
          Layout: {
            color: '#0b1120',
            siderColor: '#111a2e',
            headerColor: '#111a2e',
            siderBorderColor: '#233452',
            headerBorderColor: '#233452',
          },
          Button: {
            borderRadiusMedium: '8px',
            borderRadiusSmall: '7px',
            borderRadiusTiny: '6px',
          },
        }
      : {
          common: {
            primaryColor: '#0284c7',
            primaryColorHover: '#0369a1',
            primaryColorPressed: '#075985',
            primaryColorSuppl: '#4f46e5',
            infoColor: '#0284c7',
            successColor: '#059669',
            warningColor: '#d97706',
            errorColor: '#dc2626',
            borderRadius: '8px',
            bodyColor: '#f4f7fb',
            cardColor: '#ffffff',
            modalColor: '#ffffff',
            popoverColor: '#ffffff',
            tableColor: '#ffffff',
            tableHeaderColor: '#f8fafc',
            tableColorHover: '#f1f5f9',
            inputColor: '#f8fafc',
            borderColor: '#e2e8f0',
            dividerColor: '#eef2f6',
            textColorBase: '#0f172a',
            textColor1: '#0f172a',
            textColor2: '#475569',
            textColor3: '#64748b',
          },
          Card: {
            borderRadius: '12px',
            borderColor: '#e2e8f0',
          },
          Layout: {
            color: '#f4f7fb',
            siderColor: '#ffffff',
            headerColor: '#ffffff',
            siderBorderColor: '#e2e8f0',
            headerBorderColor: '#e2e8f0',
          },
          Button: {
            borderRadiusMedium: '8px',
            borderRadiusSmall: '7px',
            borderRadiusTiny: '6px',
          },
        },
  )

  function setMode(next: ThemeMode) {
    mode.value = next
    localStorage.setItem(THEME_KEY, next)
  }

  watchEffect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.classList.toggle('dark', isDark.value)
    }
  })

  return {
    mode,
    isDark,
    naiveTheme,
    themeOverrides,
    setMode,
  }
})
