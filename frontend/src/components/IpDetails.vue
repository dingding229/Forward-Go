<script setup lang="ts">
import { computed } from 'vue'
import type { IpGeo } from '@/types/api'
import { asnLabel } from '@/utils/format'

const props = defineProps<{ ip?: string; port?: number; geo?: IpGeo }>()
const address = computed(() => {
  if (!props.ip) return '—'
  if (!props.port) return props.ip
  return `${props.ip.includes(':') ? `[${props.ip}]` : props.ip}:${props.port}`
})
const asn = computed(() => asnLabel(props.geo))
</script>

<template>
  <span class="ip-details" :title="[address, geo?.region, asn].filter(Boolean).join('\n')">
    <span class="ip-address mono">{{ address }}</span>
    <span v-if="geo?.region" class="ip-region">{{ geo.region }}</span>
    <span v-if="asn" class="ip-asn">{{ asn }}</span>
  </span>
</template>

<style scoped>
.ip-details { display: block; min-width: 0; max-width: 100%; line-height: 1.38; }
.ip-address, .ip-region, .ip-asn { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ip-address { font-size: 12px; }
.ip-region, .ip-asn { font-size: 11.5px; color: var(--fg-text-2); }
@media (max-width: 767px) {
  .ip-address, .ip-region { white-space: normal; overflow-wrap: anywhere; }
}
</style>
