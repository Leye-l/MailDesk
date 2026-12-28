<script setup>
import { computed, onMounted, ref, onBeforeUnmount } from 'vue'
import { KeyRound, RefreshCw, ShieldCheck, LoaderCircle, PenLine, HardDrive, MailCheck } from '@lucide/vue'
import { api, localDate, notify } from './api'
import Modal from './Modal.vue'
import SMTPSetup from './SMTPSetup.vue'
import { renewableLogin, loginStateLabel, renewalLabel, retentionLabel } from './credentialState'
import { createRequestGate } from './requestGate'
import './account-management.css'

const props = defineProps({ account: { type: Object, required: true } })
const emit = defineEmits(['close', 'changed'])
const info = ref(null),
  loading = ref(true),
  busy = ref(false),
  problem = ref(''),
  editing = ref(false)
const client = ref(''),
  tenant = ref('common'),
  token = ref(''),
  remember = ref(true)
const touched = ref(false)
const setupOpen = ref(false)
const accountRef = ref({ ...props.account })
const label = computed(
  () =>
    ({ refresh: 'Refresh Token', msal: '微软网页登录', access: 'Access Token', smtp: 'SMTP' })[
      info.value?.mode
    ] || '尚未连接',
)
const state = computed(() => loginStateLabel(info.value))
const canRetain = computed(() => !!info.value && info.value.state !== 'none' && !!info.value.updated)
const canRefresh = computed(() => renewableLogin(info.value))
const canReuseRefresh = computed(() => info.value?.mode === 'refresh' && info.value?.refreshable)
const reads = createRequestGate(),
  writes = createRequestGate()

async function load() {
  if (busy.value) return
  const request = reads.start()
  loading.value = true
  problem.value = ''
  try {
    const result = await api('credentialInfo', { Item: accountRef.value }, request.signal)
    if (!reads.isCurrent(request)) return
    info.value = result
    client.value = info.value.client || ''
    tenant.value = info.value.tenant || 'common'
    remember.value = true
  } catch (e) {
    if (reads.isCurrent(request)) problem.value = e.message
  } finally {
    if (reads.isCurrent(request)) loading.value = false
  }
}
async function retain(value) {
  if (busy.value || !canRetain.value) return
  reads.cancel()
  const request = writes.start()
  busy.value = true
  problem.value = ''
  try {
    const updated = await api(
      'credentialRetention',
      {
        Item: accountRef.value,
        Remember: value,
        SessionUpdated: info.value.updated,
      },
      request.signal,
    )
    if (!writes.isCurrent(request)) return
    if (!updated?.updated || updated.persisted !== value)
      throw Error('保存方式未确认，请重新读取授权状态核对')
    accountRef.value = { ...accountRef.value, Updated: updated.accountUpdated || accountRef.value.Updated }
    info.value = updated
    touched.value = true
    notify(value ? '已加密保存现有授权，未发送邮件' : '已改为仅本次运行，未发送邮件')
  } catch (e) {
    if (writes.isCurrent(request))
      problem.value = e.uncertain ? '保存回执未确认，请重新读取状态核对；现有授权不需要重新粘贴。' : e.message
  } finally {
    if (writes.isCurrent(request)) busy.value = false
  }
}
async function refresh() {
  if (busy.value) return
  reads.cancel()
  const request = writes.start()
  busy.value = true
  problem.value = ''
  try {
    const report = await api('refreshLogin', { Rows: [accountRef.value] }, request.signal)
    if (!writes.isCurrent(request)) return
    if (report.failed?.length) throw Error(report.failed[0].reason)
    const updated = report.results?.[0]
    if (!updated) throw Error('未收到刷新结果，请关闭后刷新列表核对')
    accountRef.value = { ...accountRef.value, Updated: updated.accountUpdated }
    info.value = updated
    touched.value = true
    notify('令牌已刷新，未发送邮件')
  } catch (e) {
    if (writes.isCurrent(request)) problem.value = e.message
  } finally {
    if (writes.isCurrent(request)) busy.value = false
  }
}
async function save() {
  if (busy.value) return
  if (!client.value.trim()) {
    problem.value = '请填写客户端 ID'
    return
  }
  if (!token.value.trim() && !canReuseRefresh.value) {
    problem.value = '请填写 Refresh Token'
    return
  }
  reads.cancel()
  const request = writes.start()
  busy.value = true
  problem.value = ''
  try {
    await api(
      'updateCredential',
      {
        Item: accountRef.value,
        Credential: {
          Client: client.value.trim(),
          Tenant: tenant.value.trim(),
          RefreshToken: token.value.trim(),
        },
        Remember: remember.value,
      },
      request.signal,
    )
    if (!writes.isCurrent(request)) return
    token.value = ''
    notify('邮箱授权已验证并更新，未发送邮件')
    emit('changed')
  } catch (e) {
    if (writes.isCurrent(request)) problem.value = e.message
  } finally {
    if (writes.isCurrent(request)) busy.value = false
  }
}
function cancelEdit() {
  editing.value = false
  token.value = ''
}
function close() {
  if (busy.value) return
  token.value = ''
  if (touched.value) emit('changed')
  else emit('close')
}
onMounted(load)
onBeforeUnmount(() => {
  reads.cancel()
  writes.cancel()
  token.value = ''
})
</script>
<template>
  <Modal title="邮箱授权管理" :locked="busy" @close="close">
    <div class="credential-heading">
      <span class="credential-icon"><KeyRound /></span>
      <div>
        <h3 class="wrap">{{ account.Sender }}</h3>
        <p>管理授权保留与自动续期，访问令牌到期不等于整个登录失效。</p>
      </div>
    </div>
    <p v-if="loading" class="notice" role="status">
      <LoaderCircle class="spin" />
      正在读取本机授权信息…
    </p>
    <template v-else-if="info">
      <dl class="credential-facts">
        <dt>连接方式</dt>
        <dd>{{ label }}</dd>
        <dt>当前状态</dt>
        <dd>{{ state }}</dd>
        <dt>保留方式</dt>
        <dd>{{ retentionLabel(info) }}</dd>
        <dt>访问令牌到期</dt>
        <dd>
          {{
            info.tokenExpires || info.expires ? localDate(info.tokenExpires || info.expires) : '不适用 / 暂无'
          }}
        </dd>
        <dt>自动续期</dt>
        <dd>{{ renewalLabel(info) }}</dd>
        <dt v-if="info.lastRenewCheck">上次续期检查</dt>
        <dd v-if="info.lastRenewCheck">{{ localDate(info.lastRenewCheck) }}</dd>
        <dt v-if="info.nextRenewCheck">下次续期检查</dt>
        <dd v-if="info.nextRenewCheck">{{ localDate(info.nextRenewCheck) }}</dd>
        <dt>客户端 ID</dt>
        <dd class="credential-mono">{{ info.client || '—' }}</dd>
        <dt>租户</dt>
        <dd>{{ info.tenant || '—' }}</dd>
      </dl>
      <div v-if="!editing && canRetain" class="credential-retention">
        <h4>
          <HardDrive />
          {{ info.persisted ? '授权已保留在此设备' : '把本次授权保留到下次启动' }}
        </h4>
        <p>
          授权使用当前 Windows 用户的 DPAPI 加密保存。可续期授权会在程序运行时自动更新；
          保留到服务商撤销、账号失效或要求重新验证为止，不承诺永久有效。
        </p>
        <button v-if="!info.persisted" class="btn primary" :disabled="busy" @click="retain(true)">
          <LoaderCircle v-if="busy" class="spin" />
          <HardDrive v-else />
          {{ renewableLogin(info) ? '长期保存并自动续期' : '在本机加密保存授权' }}
        </button>
        <button v-else class="btn" :disabled="busy" @click="retain(false)">改为仅本次运行</button>
        <small>
          此操作只更改本机保留方式，不重新登录、不发送邮件。仅 Access Token 不会因此获得续期能力。
        </small>
      </div>
      <div v-if="!editing" class="credential-actions">
        <button class="btn primary" :disabled="busy || !canRefresh" @click="refresh">
          <LoaderCircle v-if="busy" class="spin" />
          <RefreshCw v-else />
          刷新令牌
        </button>
        <button v-if="info.mode !== 'smtp'" class="btn" :disabled="busy" @click="editing = true">
          <PenLine />
          更新授权
        </button>
        <button class="btn" :disabled="busy" @click="setupOpen = true">
          <MailCheck />
          SMTP 自动配置与检测
        </button>
        <button class="btn" :disabled="busy || loading" @click="load">重新读取状态</button>
      </div>
      <p v-if="!editing && !canRefresh" class="notice">
        {{
          info.mode === 'smtp'
            ? 'SMTP 使用授权码，请在邮箱管理的「SMTP 设置」中维护。'
            : '此账号没有可续期授权，到期后需重新授权；可通过「更新授权」填写有效 Refresh Token，或核对微软登录。'
        }}
      </p>
      <form v-if="editing" class="stack credential-form" @submit.prevent="save">
        <label>
          客户端 ID
          <input
            v-model="client"
            autocomplete="off"
            spellcheck="false"
            maxlength="36"
            :disabled="busy"
            placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
          />
        </label>
        <label>
          租户
          <input
            v-model="tenant"
            autocomplete="off"
            spellcheck="false"
            maxlength="128"
            :disabled="busy"
            placeholder="common / consumers / 组织租户 ID"
          />
        </label>
        <label>
          新的 Refresh Token
          <input
            v-model="token"
            type="password"
            autocomplete="new-password"
            spellcheck="false"
            maxlength="16384"
            :disabled="busy"
            :placeholder="canReuseRefresh ? '同一应用留空，沿用本机现有刷新令牌' : '填写此邮箱的刷新令牌'"
          />
        </label>
        <label class="check credential-check">
          <input type="checkbox" v-model="remember" :disabled="busy" />
          长期保存授权并自动续期（直到撤销或要求重新验证）
        </label>
        <p class="notice">
          现有令牌不会显示。新配置验证成功后才替换，失败时保留原授权；更换应用或租户时需要新令牌。
        </p>
        <div class="row">
          <button class="btn" type="button" :disabled="busy" @click="cancelEdit">返回状态</button>
          <button class="btn primary" type="submit" :disabled="busy">
            <LoaderCircle v-if="busy" class="spin" />
            <ShieldCheck v-else />
            验证并保存
          </button>
        </div>
      </form>
    </template>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <button v-if="!info && !loading" class="link" @click="load">重新读取</button>
    <template #foot><button class="btn" :disabled="busy" @click="close">关闭</button></template>
  </Modal>
  <SMTPSetup v-if="setupOpen" :account="accountRef" @close="setupOpen = false" @changed="emit('changed')" />
</template>
