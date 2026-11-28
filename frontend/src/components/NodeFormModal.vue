<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { useDialog, useMessage, type FormInst, type FormRules } from 'naive-ui'
import { nodesApi } from '@/api'
import type { CoreMode, NodeItem } from '@/types/api'

const props = defineProps<{
  show: boolean
  node: NodeItem | null
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
  saved: [node: NodeItem, isCreate: boolean]
}>()

const message = useMessage()
const dialog = useDialog()
const formRef = ref<FormInst | null>(null)
const submitting = ref(false)

const form = reactive({
  name: '',
  remark: '',
  core_mode: 'per_rule' as CoreMode,
})

const rules: FormRules = {
  name: [{ required: true, message: '请输入节点名称', trigger: 'blur' }],
}

watch(
  () => props.show,
  (val) => {
    if (val) {
      form.name = props.node?.name || ''
      form.remark = props.node?.remark || ''
      form.core_mode = props.node?.core_mode || 'per_rule'
    }
  },
)

async function doSave() {
  submitting.value = true
  try {
    const payload = {
      name: form.name.trim(),
      remark: form.remark.trim(),
      core_mode: form.core_mode,
    }
    if (props.node) {
      const updated = await nodesApi.update(props.node.id, payload)
      message.success('节点已更新')
      emit('saved', updated, false)
    } else {
      const created = await nodesApi.create(payload)
      message.success('节点已创建')
      emit('saved', created, true)
    }
    emit('update:show', false)
  } catch (err) {
    message.error(err instanceof Error ? err.message : '保存失败')
  } finally {
    submitting.value = false
  }
}

async function handleSubmit() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }

  const prevMode = props.node?.core_mode || 'per_rule'
  if (props.node && form.core_mode !== prevMode) {
    dialog.warning({
      title: '确认切换运行模式',
      content: `切换为「${form.core_mode === 'merged' ? '合并为单进程' : '每条规则独立进程'}」将重建该节点的转发进程，会短暂中断该节点全部规则，确认继续吗？`,
      positiveText: '确认切换',
      negativeText: '取消',
      onPositiveClick: () => doSave(),
    })
    return
  }

  await doSave()
}
</script>

<template>
  <n-modal
    :show="show"
    preset="card"
    :title="node ? '编辑节点' : '新增节点'"
    style="width: 480px; max-width: 94vw"
    @update:show="emit('update:show', $event)"
  >
    <n-form ref="formRef" :model="form" :rules="rules" label-placement="top" @submit.prevent="handleSubmit">
      <n-form-item label="名称" path="name">
        <n-input v-model:value="form.name" placeholder="例如：香港-1" maxlength="64" />
      </n-form-item>
      <n-form-item label="备注" path="remark">
        <n-input v-model:value="form.remark" type="textarea" :rows="2" placeholder="可选备注信息" maxlength="256" />
      </n-form-item>
      <n-form-item label="转发运行模式">
        <div class="mode-grid">
          <div
            :class="['mode-card', { active: form.core_mode === 'per_rule' }]"
            @click="form.core_mode = 'per_rule'"
          >
            <div class="mode-title">每条规则独立进程（默认）</div>
            <div class="mode-desc">修改单条规则互不影响、故障隔离好；规则数量极多时内存占用较高。</div>
          </div>
          <div
            :class="['mode-card', { active: form.core_mode === 'merged' }]"
            @click="form.core_mode = 'merged'"
          >
            <div class="mode-title">合并为单进程</div>
            <div class="mode-desc">所有规则共用一个转发进程，大幅降低内存；修改任意规则会短暂中断全部规则。</div>
          </div>
        </div>
      </n-form-item>
      <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 8px">
        <n-button @click="emit('update:show', false)">取消</n-button>
        <n-button type="primary" attr-type="submit" :loading="submitting">保存</n-button>
      </div>
    </n-form>
  </n-modal>
</template>

<style scoped>
.mode-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
  width: 100%;
}

.mode-card {
  padding: 10px 12px;
  border-radius: 9px;
  border: 1.5px solid var(--fg-border);
  background: var(--fg-surface-2);
  cursor: pointer;
  transition: all 0.15s;
}

.mode-card.active {
  border-color: var(--fg-primary);
  background: var(--fg-primary-soft);
}

.mode-title {
  font-size: 13px;
  font-weight: 600;
  margin-bottom: 4px;
}

.mode-desc {
  font-size: 11.5px;
  color: var(--fg-text-2);
  line-height: 1.45;
}

@media (max-width: 520px) {
  .mode-grid {
    grid-template-columns: 1fr;
  }
}
</style>
