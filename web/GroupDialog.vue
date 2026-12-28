<script setup>
import { computed, ref } from 'vue'
import { LoaderCircle } from '@lucide/vue'
import { api, desk, notify } from './api'
import Modal from './Modal.vue'

const props = defineProps({ source: { type: String, required: true } })
const emit = defineEmits(['close', 'changed'])
const name = ref(props.source),
  problem = ref(''),
  busy = ref(false),
  preview = ref(null)
const target = computed(() => name.value.trim())
const merging = computed(() => !!target.value && !!preview.value?.existing)
const action = computed(() => (!target.value ? '取消分组' : merging.value ? '合并分组' : '重命名分组'))

async function act() {
  if (busy.value || target.value === props.source) return
  busy.value = true
  problem.value = ''
  try {
    const request = {
      Group: props.source,
      Item: { Label: target.value, Updated: preview.value?.revision || '' },
    }
    if (!preview.value) {
      preview.value = await api('groupPreview', request)
      return
    }
    const result = await api('changeGroup', request)
    notify('已更新 ' + result.count.toLocaleString('zh-CN') + ' 个邮箱的分组')
    emit('changed', result.group)
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
function back() {
  preview.value = null
  problem.value = ''
}
</script>
<template>
  <Modal
    :title="preview ? '确认' + action : '管理分组'"
    :back="!!preview && !busy"
    :locked="busy"
    @back="back"
    @close="emit('close')"
  >
    <template v-if="!preview">
      <p class="wrap">更改「{{ source }}」内所有邮箱的分组。选择已有名称可合并，留空将移至「未分组」。</p>
      <label>
        新分组名称
        <input
          autofocus
          v-model="name"
          :disabled="busy"
          list="moveGroups"
          maxlength="25"
          placeholder="分组名称，留空取消分组"
          @keyup.enter="act"
        />
      </label>
      <datalist id="moveGroups">
        <option v-for="group in desk.groups.filter((g) => g !== source)" :key="group" :value="group" />
      </datalist>
    </template>
    <template v-else>
      <p class="wrap">
        「{{ source }}」中的
        <strong>{{ preview.count.toLocaleString('zh-CN') }}</strong>
        个邮箱将全部移至「{{ target || '未分组' }}」。
      </p>
      <p v-if="merging" class="warning">
        目标分组已有 {{ preview.existing.toLocaleString('zh-CN') }} 个邮箱，合并后将有
        {{ (preview.existing + preview.count).toLocaleString('zh-CN') }} 个。原分组将不再单独显示。
      </p>
      <p>只更改本机分组，默认发件人、签名、草稿和发送记录均会保留。</p>
    </template>
    <p v-if="problem" role="alert" class="error">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="emit('close')">取消</button>
      <button class="btn primary" :disabled="busy || target === source" @click="act">
        <LoaderCircle v-if="busy" class="spin" />
        {{ preview ? '确认' + action : '检查变更' }}
      </button>
    </template>
  </Modal>
</template>
