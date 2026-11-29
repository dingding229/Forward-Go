<script setup lang="ts">
import { computed } from 'vue'
import { asnLabel } from '@/utils/format'
import type { IpGeo } from '@/types/api'

interface IpNodeLike {
  ip?: string
  ip_geo?: IpGeo
  ipv4?: string
  ipv6?: string
  ipv4_geo?: IpGeo
  ipv6_geo?: IpGeo
}

const props = withDefaults(
  defineProps<{
    node: IpNodeLike
    trigger?: 'hover' | 'click'
  }>(),
  {
    trigger: 'hover',
  },
)

const displayIp = computed(() => {
  return props.node.ipv4 || props.node.ipv6 || props.node.ip || '-'
})

interface IpBlock {
  label: string
  addr: string
  region: string
  asn: string
}

const blocks = computed<IpBlock[]>(() => {
  const list: IpBlock[] = []
  const v4 = (props.node.ipv4 || '').trim()
  const v6 = (props.node.ipv6 || '').trim()
  const fallback = (props.node.ip || '').trim()

  if (v4) {
    const geo = props.node.ipv4_geo || (fallback === v4 ? props.node.ip_geo : undefined)
    list.push({
      label: 'IPv4',
      addr: v4,
      region: geo?.region || '',
      asn: asnLabel(geo),
    })
  }
  if (v6) {
    const geo = props.node.ipv6_geo || (fallback === v6 ? props.node.ip_geo : undefined)
    list.push({
      label: 'IPv6',
      addr: v6,
      region: geo?.region || '',
      asn: asnLabel(geo),
    })
  }
  if (list.length === 0 && fallback) {
    const isV6 = fallback.includes(':')
    list.push({
      label: isV6 ? 'IPv6' : 'IPv4',
      addr: fallback,
      region: props.node.ip_geo?.region || '',
      asn: asnLabel(props.node.ip_geo),
    })
  }
  return list
})
</script>

<template>
  <span v-if="blocks.length === 0" class="mono">-</span>
  <n-popover v-else :trigger="trigger" placement="top-start">
    <template #trigger>
      <span class="node-ip-trigger mono nowrap-ellipsis" tabindex="0">{{ displayIp }}</span>
    </template>
    <div class="node-ip-pop">
      <div v-for="(item, idx) in blocks" :key="item.label + idx" class="node-ip-block">
        <div class="node-ip-line">
          <span class="node-ip-tag">{{ item.label }}</span>
          <span class="mono node-ip-addr">{{ item.addr }}</span>
        </div>
        <div v-if="item.region" class="node-ip-meta">归属地：{{ item.region }}</div>
        <div v-if="item.asn" class="node-ip-meta mono">ASN：{{ item.asn }}</div>
      </div>
    </div>
  </n-popover>
</template>

<style scoped>
.node-ip-trigger {
  cursor: pointer;
  font-size: 12.5px;
  border-bottom: 1px dashed var(--fg-border);
}

.node-ip-pop {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-width: 320px;
  font-size: 12px;
}

.node-ip-block + .node-ip-block {
  padding-top: 8px;
  border-top: 1px solid var(--fg-border-subtle);
}

.node-ip-line {
  display: flex;
  align-items: baseline;
  gap: 6px;
}

.node-ip-tag {
  font-size: 11px;
  font-weight: 600;
  color: var(--fg-primary);
  flex-shrink: 0;
}

.node-ip-addr {
  word-break: break-all;
  font-weight: 500;
}

.node-ip-meta {
  color: var(--fg-text-2);
  margin-top: 2px;
  word-break: break-word;
}
</style>
