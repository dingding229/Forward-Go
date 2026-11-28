<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { use } from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import VChart from 'vue-echarts'
import { rulesApi, statsApi } from '@/api'
import { useThemeStore } from '@/stores/theme'
import { formatShortTime } from '@/utils/format'
import type { RuleHealthPoint, RuleItem, TrafficPoint, TrafficRange } from '@/types/api'
import TrafficChart from './TrafficChart.vue'

use([CanvasRenderer, LineChart, GridComponent, LegendComponent, TooltipComponent])

const props = defineProps<{
  show: boolean
  rule: RuleItem | null
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
}>()

const message = useMessage()
const themeStore = useThemeStore()

const modalTab = ref<'traffic' | 'latency'>('traffic')
const range = ref<TrafficRange>('24h')
const loading = ref(false)
const points = ref<TrafficPoint[]>([])

const healthLoading = ref(false)
const healthPoints = ref<RuleHealthPoint[]>([])

const PALETTE = ['#0284c7', '#4f46e5', '#059669', '#d97706', '#dc2626', '#7c3aed']

async function loadTraffic() {
  if (!props.rule) return
  loading.value = true
  try {
    points.value = await statsApi.traffic({ range: range.value, rule_id: props.rule.id })
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载规则流量失败')
  } finally {
    loading.value = false
  }
}

async function loadHealth() {
  if (!props.rule) return
  healthLoading.value = true
  try {
    healthPoints.value = await rulesApi.health(props.rule.id, '24h')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '加载延迟历史失败')
  } finally {
    healthLoading.value = false
  }
}

watch(
  () => [props.show, props.rule?.id] as const,
  ([show, id]) => {
    if (show && id) {
      modalTab.value = 'traffic'
      range.value = '24h'
      loadTraffic()
      loadHealth()
    }
  },
)

watch(range, () => {
  if (props.show && props.rule && modalTab.value === 'traffic') {
    loadTraffic()
  }
})

const latencyOption = computed(() => {
  const dark = themeStore.isDark
  const textColor = dark ? '#94a3b8' : '#64748b'
  const splitColor = dark ? 'rgba(255,255,255,0.08)' : 'rgba(15,23,42,0.08)'

  const timeSet = Array.from(new Set(healthPoints.value.map((p) => p.t))).sort((a, b) => a - b)
  const targets = Array.from(new Set(healthPoints.value.map((p) => p.target)))
  const lookup = new Map<string, RuleHealthPoint>()
  for (const p of healthPoints.value) {
    lookup.set(`${p.target}|${p.t}`, p)
  }

  return {
    backgroundColor: 'transparent',
    color: PALETTE,
    tooltip: {
      trigger: 'axis',
      backgroundColor: dark ? '#1e293b' : '#ffffff',
      borderColor: dark ? '#334155' : '#e2e8f0',
      textStyle: { color: dark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
      formatter(params: Array<{ seriesName: string; dataIndex: number; marker: string; axisValue: string }>) {
        if (!Array.isArray(params) || params.length === 0) return ''
        const t = timeSet[params[0].dataIndex]
        const lines = [`<div style="font-weight:600;margin-bottom:4px">${params[0].axisValue}</div>`]
        for (const p of params) {
          const pt = lookup.get(`${p.seriesName}|${t}`)
          if (!pt) continue
          const ratio = Math.round((pt.ok_ratio ?? 1) * 100)
          const val = pt.ok_ratio === 0 ? '<span style="color:#ef4444">异常</span>' : `${pt.latency_ms} ms`
          lines.push(`<div>${p.marker}<span style="font-family:monospace">${p.seriesName}</span>：<b>${val}</b> (${ratio}% 可用)</div>`)
        }
        return lines.join('')
      },
    },
    legend: {
      top: 0,
      right: 0,
      textStyle: { color: textColor, fontSize: 11.5 },
      data: targets,
    },
    grid: { top: 34, right: 16, bottom: 24, left: 56 },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: timeSet.map((t) => formatShortTime(t, '24h')),
      axisLine: { lineStyle: { color: splitColor } },
      axisTick: { show: false },
      axisLabel: { color: textColor, fontSize: 11 },
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: splitColor } },
      axisLabel: { color: textColor, fontSize: 11, formatter: (v: number) => `${v} ms` },
    },
    series: targets.map((target) => ({
      name: target,
      type: 'line',
      smooth: true,
      showSymbol: false,
      connectNulls: false,
      data: timeSet.map((t) => {
        const pt = lookup.get(`${target}|${t}`)
        return pt && pt.ok_ratio > 0 ? pt.latency_ms : null
      }),
      lineStyle: { width: 2 },
    })),
  }
})
</script>

<template>
  <n-modal
    :show="show"
    preset="card"
    :title="rule ? `规则监控 - ${rule.name}` : '规则监控'"
    style="width: 740px; max-width: 94vw"
    @update:show="emit('update:show', $event)"
  >
    <div class="modal-bar">
      <div class="fg-seg">
        <button :class="{ active: modalTab === 'traffic' }" @click="modalTab = 'traffic'">流量</button>
        <button :class="{ active: modalTab === 'latency' }" @click="modalTab = 'latency'">延迟 (24h)</button>
      </div>

      <div v-if="modalTab === 'traffic'" class="fg-seg">
        <button :class="{ active: range === '24h' }" @click="range = '24h'">24 小时</button>
        <button :class="{ active: range === '7d' }" @click="range = '7d'">7 天</button>
        <button :class="{ active: range === '30d' }" @click="range = '30d'">30 天</button>
      </div>
      <div v-else-if="rule" class="mono" style="font-size: 12px; color: var(--fg-text-2)">
        {{ rule.listen_addr }}:{{ rule.listen_port }} → {{ rule.remote }}
      </div>
    </div>

    <template v-if="modalTab === 'traffic'">
      <TrafficChart :data="points" :range="range" :loading="loading" height="300px" />
    </template>

    <template v-else>
      <n-alert v-if="rule?.protocol === 'udp'" type="info" :bordered="false" style="margin-bottom: 10px">
        当前为 UDP 规则，延迟为同端口 TCP 探测结果，仅供参考。
      </n-alert>
      <n-spin :show="healthLoading">
        <div style="width: 100%; height: 300px">
          <v-chart v-if="healthPoints.length > 0" :option="latencyOption" autoresize style="width: 100%; height: 100%" />
          <div v-else style="height: 100%; display: flex; align-items: center; justify-content: center">
            <n-empty description="暂无 24 小时延迟数据" size="small" />
          </div>
        </div>
      </n-spin>
    </template>
  </n-modal>
</template>

<style scoped>
.modal-bar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
</style>
