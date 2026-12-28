<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  RefreshCw,
  LoaderCircle,
  Check,
  CircleAlert,
  CircleStop,
  Trash2,
  ShieldCheck,
} from '@lucide/vue'
import { api, notify } from './api'
import Modal from './Modal.vue'
import './account-management.css'

const props = defineProps({ group: { type: String, default: '' } })
const emit = defineEmits(['close', 'changed'])

const status = ref(null)
const loading = ref(true)
const starting = ref(false)
const stopping = ref(false)
const pruning = ref(false)
const confirmPrune = ref(false)
const prunedCount = ref(0)
const problem = ref('')
const concurrency = ref(20)
const includeAll = ref(false)
const hadRun = ref(false)

let pollTimer = null
let disposed = false

const running = computed(() => !!status.value?.running)
const percent = computed(() => {
  const total = Number(status.value?.total) || 0
  const completed = Number(status.value?.completed) || 0
  if (!total) return 0
  return Math.min(100, Math.round((completed / total) * 100))
})
const permanentErrors = computed(() =>
  (status.value?.errors || []).filter((item) => item.permanent && item.id > 0 && item.updated),
)
const visibleErrors = computed(() => (status.value?.errors || []).slice(0, 100))

function schedulePoll() {
  clearTimeout(pollTimer)
  if (disposed || !status.value?.running) return
  pollTimer = setTimeout(async () => {
    await fetchStatus(true)
  }, 700)
}

async function fetchStatus(quiet = false) {
  if (!quiet) loading.value = true
  try {
    const prevRunning = !!status.value?.running
    const next = await api('authRecoverStatus')
    if (disposed) return
    status.value = next
    if (next.running) {
      hadRun.value = true
      schedulePoll()
    } else if (prevRunning) {
      hadRun.value = true
      notify(
        `授权复检完成：已恢复 ${next.recovered} 个，确认失效 ${next.permanentFailed} 个` +
          (next.transientFailed ? `，临时失败 ${next.transientFailed} 个` : ''),
      )
    }
  } catch (e) {
    if (!disposed) problem.value = e.message
  } finally {
    if (!disposed) loading.value = false
  }
}

async function startRecovery() {
  if (starting.value || running.value || pruning.value) return
  starting.value = true
  problem.value = ''
  confirmPrune.value = false
  prunedCount.value = 0
  try {
    const next = await api('authRecoverStart', {
      AuthRecover: {
        Group: props.group || '',
        IncludeAll: includeAll.value,
        Concurrency: Number(concurrency.value) || 20,
      },
    })
    if (disposed) return
    status.value = next
    hadRun.value = true
    if (next.running) {
      schedulePoll()
    } else if (next.total === 0) {
      notify('当前没有可复检的刷新令牌邮箱')
    }
  } catch (e) {
    if (!disposed) problem.value = e.message
  } finally {
    if (!disposed) starting.value = false
  }
}

async function cancelRecovery() {
  if (stopping.value || !running.value) return
  stopping.value = true
  problem.value = ''
  try {
    const next = await api('authRecoverCancel')
    if (!disposed) {
      status.value = next
      if (next.running) schedulePoll()
    }
  } catch (e) {
    if (!disposed) problem.value = e.message
  } finally {
    if (!disposed) stopping.value = false
  }
}

async function prunePermanent() {
  if (pruning.value || running.value || !permanentErrors.value.length) return
  pruning.value = true
  problem.value = ''
  try {
    const rows = permanentErrors.value.map((e) => ({
      ID: e.id,
      Sender: e.sender,
      Updated: e.updated,
      Kind: 'account',
    }))
    let removed = 0
    for (let i = 0; i < rows.length; i += 100) {
      const chunk = rows.slice(i, i + 100)
      await api('removeAccounts', { Rows: chunk })
      removed += chunk.length
    }
    prunedCount.value = removed
    confirmPrune.value = false
    hadRun.value = true
    notify(`已移除 ${removed} 个确认失效的邮箱`)
    await fetchStatus(true)
  } catch (e) {
    if (!disposed) problem.value = e.message
  } finally {
    if (!disposed) pruning.value = false
  }
}

function close() {
  if (running.value || starting.value || pruning.value) return
  emit(hadRun.value ? 'changed' : 'close')
}

onMounted(() => {
  fetchStatus(false)
})
onBeforeUnmount(() => {
  disposed = true
  clearTimeout(pollTimer)
})
</script>

<template>
  <Modal title="批量复检并恢复邮箱授权" wide :locked="running || starting || pruning" @close="close">
    <p v-if="loading && !status" class="notice" role="status">
      <LoaderCircle class="spin" />
      正在读取工作区授权状态…
    </p>
    <template v-else-if="status">
      <div class="recover-overview">
        <div class="recover-stat">
          <span>当前可用邮箱</span>
          <strong class="ok">{{ status.availableTotal }}</strong>
        </div>
        <div class="recover-stat">
          <span>需要重新授权</span>
          <strong :class="{ bad: status.reauthRemaining > 0 }">{{ status.reauthRemaining }}</strong>
        </div>
      </div>

      <p class="notice recover-desc">
        <ShieldCheck />
        使用本机已加密保存的 Refresh Token 并发静默校验微软授权接口，<strong>不会发送任何邮件</strong>。
        此前因发信临时限额（HTTP 403）误标为「需要重新授权」的账号会自动恢复为可用并重启自动续期；
        被微软真正吊销或封停的账号会单独列出原因。
      </p>

      <div v-if="!running" class="recover-controls">
        <div class="recover-concurrency" role="group" aria-label="并发复检数">
          <span>并发数</span>
          <button
            v-for="n in [10, 20, 32]"
            :key="n"
            type="button"
            class="recover-pill"
            :aria-pressed="concurrency === n"
            @click="concurrency = n"
          >
            {{ n }} 并发
          </button>
        </div>
        <label class="recover-scope-check">
          <input type="checkbox" v-model="includeAll" />
          <span>同时复检全部已连接的可续期邮箱（默认仅复检「需要重新授权」）</span>
        </label>
      </div>

      <div v-if="running || status.finishedAt" class="recover-progress-box" role="status" aria-live="polite">
        <div class="between">
          <strong>
            <template v-if="running">
              <LoaderCircle class="spin" />
              正在并发复检（{{ status.completed }} / {{ status.total }} · {{ percent }}%）…
            </template>
            <template v-else-if="status.cancelled">
              复检已停止（已处理 {{ status.completed }} / {{ status.total }}）
            </template>
            <template v-else-if="status.total === 0">
              当前没有可复检的刷新令牌邮箱
            </template>
            <template v-else>
              <Check />
              复检完成（共处理 {{ status.completed }} / {{ status.total }}）
            </template>
          </strong>
          <span class="recover-meta">{{ status.concurrency || concurrency }} 并发</span>
        </div>
        <progress v-if="status.total > 0" :value="status.completed" :max="status.total"></progress>
        <div class="recover-summary-grid">
          <div>
            <span>已恢复可用</span>
            <strong class="ok">{{ status.recovered }}</strong>
          </div>
          <div>
            <span>确认失效</span>
            <strong :class="{ bad: status.permanentFailed > 0 }">{{ status.permanentFailed }}</strong>
          </div>
          <div>
            <span>临时失败（可重试）</span>
            <strong>{{ status.transientFailed }}</strong>
          </div>
          <div>
            <span>跳过（无刷新令牌/SMTP）</span>
            <strong>{{ status.skipped }}</strong>
          </div>
        </div>
      </div>

      <div v-if="!running && permanentErrors.length && !prunedCount" class="recover-prune-bar">
        <template v-if="!confirmPrune">
          <span>
            其中 <strong>{{ permanentErrors.length }}</strong> 个账号已被微软拒绝/吊销，可按需一键移除。
          </span>
          <button class="btn danger" type="button" :disabled="pruning" @click="confirmPrune = true">
            <Trash2 />
            移除确认失效的 {{ permanentErrors.length }} 个邮箱
          </button>
        </template>
        <template v-else>
          <span class="bad">
            确认从邮箱管理移除这 <strong>{{ permanentErrors.length }}</strong> 个确认失效的邮箱吗？（不影响历史发送记录）
          </span>
          <div class="row">
            <button class="btn" type="button" :disabled="pruning" @click="confirmPrune = false">取消</button>
            <button class="btn danger" type="button" :disabled="pruning" @click="prunePermanent">
              <LoaderCircle v-if="pruning" class="spin" />
              <Trash2 v-else />
              确认移除
            </button>
          </div>
        </template>
      </div>
      <p v-if="prunedCount" class="notice">
        <Check />
        已成功移除 {{ prunedCount }} 个确认失效的邮箱。
      </p>

      <div v-if="visibleErrors.length" class="recover-errors-wrap">
        <div class="between recover-errors-head">
          <strong>未恢复明细（共 {{ status.errors.length }} 条{{ status.errors.length > 100 ? '，展示前 100 条' : '' }}）</strong>
        </div>
        <ul class="credential-results recover-errors-list" aria-label="授权未恢复明细">
          <li v-for="item in visibleErrors" :key="item.id + '-' + item.sender" class="bad">
            <CircleAlert />
            <span>
              <strong>
                {{ item.sender }}
                <small class="recover-tag" :data-kind="item.permanent ? 'permanent' : 'transient'">
                  {{ item.permanent ? '确认失效' : '临时失败' }}
                </small>
              </strong>
              <small>{{ item.reason }}</small>
            </span>
          </li>
        </ul>
      </div>
    </template>

    <p v-if="problem" role="alert" class="error">{{ problem }}</p>

    <template #foot>
      <button v-if="running" class="btn danger" :disabled="stopping" @click="cancelRecovery">
        <CircleStop />
        {{ stopping ? '正在停止…' : '停止复检' }}
      </button>
      <button v-else class="btn" :disabled="starting || pruning" @click="close">
        {{ hadRun ? '完成并刷新列表' : '关闭' }}
      </button>
      <button
        v-if="!running"
        class="btn primary"
        :disabled="starting || pruning || loading"
        @click="startRecovery"
      >
        <LoaderCircle v-if="starting" class="spin" />
        <RefreshCw v-else />
        {{ status?.finishedAt ? '再次复检恢复' : '开始并发复检并恢复' }}
      </button>
    </template>
  </Modal>
</template>
