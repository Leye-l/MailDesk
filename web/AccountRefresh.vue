<script setup>
import { ref } from 'vue'
import { RefreshCw, LoaderCircle, Check, CircleAlert } from '@lucide/vue'
import { api, localDate, notify } from './api'
import Modal from './Modal.vue'
import './account-management.css'
const props = defineProps({ rows: { type: Array, required: true } })
const emit = defineEmits(['close', 'changed'])
const busy = ref(false),
  report = ref(null),
  problem = ref('')
async function refresh() {
  if (busy.value || report.value) return
  busy.value = true
  problem.value = ''
  try {
    report.value = await api('refreshLogin', { Rows: props.rows })
    notify('刷新完成：成功 ' + report.value.refreshed + '，失败 ' + report.value.failed.length)
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
function close() {
  if (!busy.value) emit(report.value ? 'changed' : 'close')
}
</script>
<template>
  <Modal title="刷新选中账号的令牌" :locked="busy" @close="close">
    <template v-if="!report">
      <p>
        将立即核对并刷新选中的 {{ rows.length }} 个账号授权，不会发送邮件。可续期授权同时由后台按计划维护。
      </p>
      <ul class="compact">
        <li v-for="row in rows" :key="row.ID" class="wrap">{{ row.Sender }}</li>
      </ul>
      <p class="notice">SMTP 或未连接账号会单独报告原因，不影响其他账号。每个账号沿用原本的本机保存方式。</p>
    </template>
    <template v-else>
      <div class="summary-numbers">
        <span>
          <strong>{{ report.refreshed }}</strong>
          已刷新
        </span>
        <span>
          <strong>{{ report.failed.length }}</strong>
          未完成
        </span>
      </div>
      <ul class="credential-results" aria-label="令牌刷新结果">
        <li v-for="row in report.results" :key="row.id">
          <Check />
          <span>
            <strong>{{ row.sender }}</strong>
            <small>
              {{ row.expires ? '访问令牌到期 ' + localDate(row.expires) : '已刷新' }} ·
              {{ row.persisted ? '已保存' : '仅本次' }}
            </small>
          </span>
        </li>
        <li v-for="row in report.failed" :key="'failed-' + row.id" class="bad">
          <CircleAlert />
          <span>
            <strong>{{ row.sender }}</strong>
            <small>{{ row.reason }}</small>
          </span>
        </li>
      </ul>
    </template>
    <p v-if="problem" role="alert" class="error">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">{{ report ? '完成' : '取消' }}</button>
      <button v-if="!report" class="btn primary" :disabled="busy" @click="refresh">
        <LoaderCircle v-if="busy" class="spin" />
        <RefreshCw v-else />
        {{ busy ? '正在刷新…' : '确认刷新' }}
      </button>
    </template>
  </Modal>
</template>
