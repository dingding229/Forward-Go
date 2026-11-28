<script setup lang="ts">
import { computed } from 'vue'
import { use } from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import VChart from 'vue-echarts'
import { useThemeStore } from '@/stores/theme'
import { formatBytes, formatShortTime } from '@/utils/format'
import type { TrafficPoint, TrafficRange } from '@/types/api'

use([CanvasRenderer, LineChart, GridComponent, LegendComponent, TooltipComponent])

const props = withDefaults(
  defineProps<{
    data: TrafficPoint[]
    range: TrafficRange
    loading?: boolean
    height?: string
  }>(),
  {
    loading: false,
    height: '280px',
  },
)

const themeStore = useThemeStore()

const option = computed(() => {
  const dark = themeStore.isDark
  const textColor = dark ? '#94a3b8' : '#64748b'
  const splitColor = dark ? 'rgba(255,255,255,0.08)' : 'rgba(15,23,42,0.08)'
  const times = props.data.map((p) => formatShortTime(p.t, props.range))
  const ups = props.data.map((p) => p.up)
  const downs = props.data.map((p) => p.down)

  return {
    backgroundColor: 'transparent',
    color: ['#0284c7', '#4f46e5'],
    tooltip: {
      trigger: 'axis',
      backgroundColor: dark ? '#1e293b' : '#ffffff',
      borderColor: dark ? '#334155' : '#e2e8f0',
      textStyle: { color: dark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
      axisPointer: {
        type: 'line',
        lineStyle: { color: dark ? 'rgba(148,163,184,0.35)' : 'rgba(100,116,139,0.3)' },
      },
      formatter(params: Array<{ seriesName: string; value: number; marker: string; axisValue: string }>) {
        if (!Array.isArray(params) || params.length === 0) return ''
        const lines = [`<div style="font-weight:600;margin-bottom:4px">${params[0].axisValue}</div>`]
        for (const p of params) {
          lines.push(`<div>${p.marker}${p.seriesName}：<span style="font-weight:600">${formatBytes(p.value)}</span></div>`)
        }
        return lines.join('')
      },
    },
    legend: {
      top: 0,
      right: 0,
      textStyle: { color: textColor, fontSize: 12 },
      data: ['上行', '下行'],
    },
    grid: {
      top: 34,
      right: 16,
      bottom: 24,
      left: 68,
    },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: times,
      axisLine: { lineStyle: { color: splitColor } },
      axisTick: { show: false },
      axisLabel: { color: textColor, fontSize: 11 },
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: splitColor } },
      axisLabel: {
        color: textColor,
        fontSize: 11,
        formatter: (v: number) => formatBytes(v),
      },
    },
    series: [
      {
        name: '上行',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: ups,
        itemStyle: { color: '#0284c7' },
        lineStyle: { width: 2.2, color: '#0284c7' },
        areaStyle: {
          color: {
            type: 'linear',
            x: 0,
            y: 0,
            x2: 0,
            y2: 1,
            colorStops: [
              { offset: 0, color: 'rgba(2, 132, 199, 0.25)' },
              { offset: 1, color: 'rgba(2, 132, 199, 0.01)' },
            ],
          },
        },
      },
      {
        name: '下行',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: downs,
        itemStyle: { color: '#4f46e5' },
        lineStyle: { width: 2.2, color: '#4f46e5' },
        areaStyle: {
          color: {
            type: 'linear',
            x: 0,
            y: 0,
            x2: 0,
            y2: 1,
            colorStops: [
              { offset: 0, color: 'rgba(79, 70, 229, 0.22)' },
              { offset: 1, color: 'rgba(79, 70, 229, 0.01)' },
            ],
          },
        },
      },
    ],
  }
})
</script>

<template>
  <n-spin :show="loading">
    <div :style="{ width: '100%', height }">
      <v-chart v-if="data.length > 0" :option="option" autoresize style="width: 100%; height: 100%" />
      <div v-else style="height: 100%; display: flex; align-items: center; justify-content: center">
        <n-empty description="暂无流量数据" size="small" />
      </div>
    </div>
  </n-spin>
</template>
