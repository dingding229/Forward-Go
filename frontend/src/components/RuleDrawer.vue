<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useMessage, type FormInst, type FormRules } from 'naive-ui'
import { rulesApi } from '@/api'
import {
  buildBalance,
  isValidPort,
  parseBalance,
  validateHostPort,
  validateListenAddr,
  type BalanceStrategy,
} from '@/utils/format'
import type { NodeItem, RuleItem, RuleProtocol } from '@/types/api'

const props = defineProps<{
  show: boolean
  rule: RuleItem | null
  nodes: NodeItem[]
  fixedNodeId?: number
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
  saved: []
}>()

const message = useMessage()
const formRef = ref<FormInst | null>(null)
const submitting = ref(false)

const isEdit = computed(() => Boolean(props.rule))

const form = reactive({
  node_id: null as number | null,
  name: '',
  listen_addr: '0.0.0.0',
  listen_port: null as number | null,
  remote: '',
  extra_remotes: [] as string[],
  balanceStrategy: '' as BalanceStrategy,
  balanceWeights: '',
  protocol: 'tcp' as RuleProtocol,
  listen_transport: '',
  remote_transport: '',
  enabled: true,
  conn_log: true,
  health_check: true,
  failover: false,
})

const selectedNode = computed(() => props.nodes.find((n) => n.id === form.node_id) || null)
const isMergedNode = computed(() => selectedNode.value?.core_mode === 'merged')

const nodeOptions = computed(() =>
  props.nodes.map((n) => ({
    label: `${n.name}${n.online ? '' : ' (离线)'}`,
    value: n.id,
  })),
)

const balanceOptions = [
  { label: '不设置', value: '' },
  { label: '轮询 (roundrobin)', value: 'roundrobin' },
  { label: '源 IP 哈希 (iphash)', value: 'iphash' },
]

const nonEmptyExtras = computed(() => form.extra_remotes.map((s) => s.trim()).filter(Boolean))

const formRules: FormRules = {
  node_id: [{ required: true, type: 'number', message: '请选择所属节点', trigger: 'change' }],
  name: [{ required: true, message: '请输入规则名称', trigger: 'blur' }],
  listen_addr: [
    {
      validator: (_rule, val: string) => {
        if (!validateListenAddr(val || '')) return new Error('请输入合法的 IPv4 或 IPv6 地址')
        return true
      },
      trigger: 'blur',
    },
  ],
  listen_port: [
    {
      required: true,
      type: 'number',
      validator: (_rule, val: number | null) => {
        if (val == null || !isValidPort(val)) return new Error('端口范围须为 1-65535 整数')
        return true
      },
      trigger: ['blur', 'change'],
    },
  ],
  remote: [
    {
      required: true,
      validator: (_rule, val: string) => {
        if (!validateHostPort(val || '')) return new Error('格式须为 host:port（IPv6 请用 [addr]:port）')
        return true
      },
      trigger: 'blur',
    },
  ],
}

watch(
  () => props.show,
  (val) => {
    if (!val) return
    if (props.rule) {
      const parsed = parseBalance(props.rule.balance)
      form.node_id = props.rule.node_id
      form.name = props.rule.name
      form.listen_addr = props.rule.listen_addr || '0.0.0.0'
      form.listen_port = props.rule.listen_port
      form.remote = props.rule.remote
      form.extra_remotes = [...(props.rule.extra_remotes || [])]
      form.balanceStrategy = parsed.strategy
      form.balanceWeights = parsed.weights
      form.protocol = props.rule.protocol || 'tcp+udp'
      form.listen_transport = props.rule.listen_transport || ''
      form.remote_transport = props.rule.remote_transport || ''
      form.enabled = props.rule.enabled
      form.conn_log = Boolean(props.rule.conn_log)
      form.health_check = props.rule.health_check !== false
      form.failover = Boolean(props.rule.failover)
    } else {
      form.node_id = props.fixedNodeId ?? (props.nodes[0]?.id ?? null)
      form.name = ''
      form.listen_addr = '0.0.0.0'
      form.listen_port = null
      form.remote = ''
      form.extra_remotes = []
      form.balanceStrategy = ''
      form.balanceWeights = ''
      form.protocol = 'tcp'
      form.listen_transport = ''
      form.remote_transport = ''
      form.enabled = true
      form.conn_log = true
      form.health_check = true
      form.failover = false
    }
  },
)

function addExtraRemote() {
  form.extra_remotes.push('')
}

function removeExtraRemote(idx: number) {
  form.extra_remotes.splice(idx, 1)
  if (form.extra_remotes.length === 0) {
    form.balanceStrategy = ''
    form.balanceWeights = ''
    form.failover = false
  }
}

async function handleSubmit() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }

  for (let i = 0; i < form.extra_remotes.length; i++) {
    const item = form.extra_remotes[i].trim()
    if (!item) continue
    if (!validateHostPort(item)) {
      message.error(`额外目标 #${i + 1} 格式不正确，应为 host:port（IPv6 用 [addr]:port）`)
      return
    }
  }

  const extras = nonEmptyExtras.value
  const totalTargets = 1 + extras.length
  const balance = extras.length > 0 ? buildBalance(form.balanceStrategy, form.balanceWeights, totalTargets) : ''

  if (extras.length > 0 && form.balanceStrategy && form.balanceWeights.trim()) {
    const parts = form.balanceWeights
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    if (parts.some((p) => !/^\d+$/.test(p) || Number(p) <= 0)) {
      message.error('负载均衡权重必须为正整数，以逗号分隔')
      return
    }
    if (parts.length !== totalTargets) {
      message.error(`权重数量 (${parts.length}) 需与目标总数 (${totalTargets}) 一致`)
      return
    }
  }

  const basePayload = {
    name: form.name.trim(),
    listen_addr: form.listen_addr.trim() || '0.0.0.0',
    listen_port: Number(form.listen_port),
    remote: form.remote.trim(),
    extra_remotes: extras,
    balance,
    protocol: form.protocol,
    listen_transport: form.listen_transport.trim(),
    remote_transport: form.remote_transport.trim(),
    enabled: form.enabled,
    conn_log: form.conn_log,
    health_check: form.health_check,
    failover: extras.length > 0 && form.health_check ? form.failover : false,
  }

  submitting.value = true
  try {
    if (props.rule) {
      await rulesApi.update(props.rule.id, basePayload)
      message.success('规则已更新')
    } else {
      await rulesApi.create({ ...basePayload, node_id: Number(form.node_id) })
      message.success('规则已创建')
    }
    emit('saved')
    emit('update:show', false)
  } catch (err) {
    message.error(err instanceof Error ? err.message : '保存失败')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <n-drawer
    :show="show"
    :width="480"
    style="max-width: 100vw"
    placement="right"
    @update:show="emit('update:show', $event)"
  >
    <n-drawer-content :title="isEdit ? '编辑转发规则' : '新增转发规则'" closable>
      <n-alert v-if="isMergedNode" type="warning" :bordered="false" style="margin-bottom: 14px">
        当前节点处于「合并为单进程」模式，保存后该节点全部规则会短暂中断。
      </n-alert>
      <n-form ref="formRef" :model="form" :rules="formRules" label-placement="top" size="small">
        <n-form-item label="所属节点" path="node_id">
          <n-select
            v-model:value="form.node_id"
            :options="nodeOptions"
            :disabled="isEdit || Boolean(fixedNodeId)"
            placeholder="请选择节点"
          />
        </n-form-item>

        <n-form-item label="规则名称" path="name">
          <n-input v-model:value="form.name" placeholder="例如：游戏加速" maxlength="64" />
        </n-form-item>

        <n-grid :cols="2" :x-gap="12">
          <n-form-item-gi label="监听地址" path="listen_addr">
            <n-input v-model:value="form.listen_addr" placeholder="0.0.0.0" />
          </n-form-item-gi>
          <n-form-item-gi label="监听端口" path="listen_port">
            <n-input-number
              v-model:value="form.listen_port"
              :min="1"
              :max="65535"
              :show-button="false"
              placeholder="1 - 65535"
              style="width: 100%"
            />
          </n-form-item-gi>
        </n-grid>

        <n-form-item label="主目标地址" path="remote">
          <n-input v-model:value="form.remote" placeholder="1.2.3.4:443 或 [2001:db8::1]:443 或 example.com:443" />
        </n-form-item>

        <n-form-item label="额外目标（可选，用于多目标负载均衡）">
          <div style="width: 100%; display: flex; flex-direction: column; gap: 8px">
            <div v-for="(_, idx) in form.extra_remotes" :key="idx" style="display: flex; gap: 8px">
              <n-input
                v-model:value="form.extra_remotes[idx]"
                placeholder="host:port（支持 [IPv6]:port）"
              />
              <n-button secondary type="error" @click="removeExtraRemote(idx)">删除</n-button>
            </div>
            <div>
              <n-button dashed size="small" @click="addExtraRemote">+ 添加额外目标</n-button>
            </div>
          </div>
        </n-form-item>

        <template v-if="form.extra_remotes.length > 0">
          <n-grid :cols="2" :x-gap="12">
            <n-form-item-gi label="负载均衡策略">
              <n-select v-model:value="form.balanceStrategy" :options="balanceOptions" />
            </n-form-item-gi>
            <n-form-item-gi v-if="form.balanceStrategy" label="权重（逗号分隔，留空均分）">
              <n-input
                v-model:value="form.balanceWeights"
                :placeholder="`例如：${Array(1 + Math.max(nonEmptyExtras.length, 1)).fill('1').join(', ')}`"
              />
            </n-form-item-gi>
          </n-grid>
        </template>

        <n-form-item label="转发协议" path="protocol">
          <n-radio-group v-model:value="form.protocol">
            <n-radio-button value="tcp">仅 TCP</n-radio-button>
            <n-radio-button value="udp">仅 UDP</n-radio-button>
            <n-radio-button value="tcp+udp">TCP + UDP</n-radio-button>
          </n-radio-group>
        </n-form-item>

        <n-collapse style="margin-bottom: 16px">
          <n-collapse-item title="高级选项（传输层 Transport）" name="advanced">
            <n-form-item label="监听传输层 (listen_transport)">
              <div style="width: 100%">
                <n-input
                  v-model:value="form.listen_transport"
                  placeholder="留空不启用，如 ws;host=example.com;path=/chat"
                />
                <div class="field-tip">原样写入转发内核配置，用于入站解包（WS / TLS 等）。</div>
              </div>
            </n-form-item>
            <n-form-item label="目标传输层 (remote_transport)" style="margin-bottom: 0">
              <div style="width: 100%">
                <n-input
                  v-model:value="form.remote_transport"
                  placeholder="留空不启用，如 tls;sni=example.com"
                />
                <div class="field-tip">原样写入转发内核配置，用于出站封装（WS / TLS 等）。</div>
              </div>
            </n-form-item>
          </n-collapse-item>
        </n-collapse>

        <div class="switch-card">
          <div>
            <div class="switch-title">目标健康检查</div>
            <div class="switch-desc">默认开启。每 30 秒探测目标 TCP 连通性与延迟（UDP 规则探测同端口 TCP，仅供参考）。</div>
          </div>
          <n-switch v-model:value="form.health_check" />
        </div>

        <div v-if="form.extra_remotes.length > 0" class="switch-card">
          <div>
            <div class="switch-title">故障转移（Failover）</div>
            <div class="switch-desc">连续 3 次失败自动摘除异常目标，连续 2 次成功自动恢复；全部目标失败时保持原配置不动。</div>
          </div>
          <n-switch v-model:value="form.failover" :disabled="!form.health_check" />
        </div>

        <div class="switch-card">
          <div>
            <div class="switch-title">记录连接日志</div>
            <div class="switch-desc">默认开启。记录每个新连接的来源 IP，可在「日志 → 连接日志」查看来源 IP 排行；流量较大时单节点每秒最多上报 200 条。</div>
          </div>
          <n-switch v-model:value="form.conn_log" />
        </div>

        <n-form-item label="启用规则">
          <n-switch v-model:value="form.enabled" />
        </n-form-item>
      </n-form>

      <template #footer>
        <div style="display: flex; justify-content: flex-end; gap: 8px">
          <n-button @click="emit('update:show', false)">取消</n-button>
          <n-button type="primary" :loading="submitting" @click="handleSubmit">保存并同步</n-button>
        </div>
      </template>
    </n-drawer-content>
  </n-drawer>
</template>

<style scoped>
.field-tip {
  font-size: 12px;
  color: var(--fg-text-3);
  margin-top: 4px;
}

.switch-card {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-radius: 9px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
  margin-bottom: 14px;
}

.switch-title {
  font-size: 13px;
  font-weight: 600;
}

.switch-desc {
  font-size: 11.5px;
  color: var(--fg-text-2);
  margin-top: 2px;
  line-height: 1.45;
}
</style>
