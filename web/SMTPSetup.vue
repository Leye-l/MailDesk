<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ExternalLink, LoaderCircle, MailCheck, Settings2, ShieldCheck, RefreshCw } from '@lucide/vue'
import { api, localDate, notify } from './api'
import { smtpGuide, smtpSetupStatus } from './smtpSetup'
import { createRequestGate } from './requestGate'
import Modal from './Modal.vue'
import SMTPAccount from './SMTPAccount.vue'
import './smtp.css'

const props = defineProps({ account: { type: Object, required: true } })
const emit = defineEmits(['close', 'changed'])
const info = ref(null),
  loading = ref(false),
  checking = ref(false),
  configuring = ref(false),
  problem = ref('')
const requests = createRequestGate()
const guide = computed(() =>
  smtpGuide(info.value?.status === 'not_required' ? 'microsoft' : info.value?.provider, props.account.Sender),
)
const steps = computed(() => guide.value.steps)

async function load(check = false) {
  if (checking.value) return
  const request = requests.start()
  loading.value = !check
  checking.value = check
  problem.value = ''
  try {
    const result = await api(
      check ? 'smtpSetupCheck' : 'smtpSetupInfo',
      { Item: props.account },
      request.signal,
    )
    if (requests.isCurrent(request)) info.value = result
  } catch (error) {
    if (requests.isCurrent(request))
      problem.value = error.uncertain ? '连接检查结果未确认，请稍后重新核对。没有发送邮件。' : error.message
  } finally {
    if (requests.isCurrent(request)) loading.value = checking.value = false
  }
}
function connected() {
  configuring.value = false
  notify('SMTP 配置已更新，请刷新邮箱列表查看最新状态')
  emit('changed')
}
function close() {
  requests.cancel()
  emit('close')
}
onMounted(() => load())
onBeforeUnmount(() => requests.cancel())
</script>
<template>
  <Modal title="SMTP 自动配置与检测" :locked="checking" @close="close">
    <h3 class="wrap">{{ account.Sender }}</h3>
    <p class="notice">自动识别与预填服务器、检查已有连接；服务商侧开通和账号验证按官方流程完成。</p>
    <p v-if="loading" role="status">
      <LoaderCircle class="spin" />
      正在读取本机 SMTP 配置…
    </p>
    <template v-else-if="info">
      <div class="smtp-setup-state" :data-status="info.status" role="status">
        <ShieldCheck />
        <div>
          <strong>{{ smtpSetupStatus(info) }}</strong>
          <small>{{ info.message }}</small>
        </div>
      </div>
      <dl v-if="info.host" class="credential-facts">
        <dt>检测到的服务器</dt>
        <dd>{{ info.host }}</dd>
        <dt>加密连接</dt>
        <dd>{{ info.port }} · {{ info.security === 'starttls' ? 'STARTTLS' : 'SSL/TLS' }}</dd>
        <dt>本机授权码</dt>
        <dd>{{ info.configured ? (info.persisted ? '已加密保存' : '仅本次运行') : '尚未配置' }}</dd>
        <dt v-if="info.checkedAt || info.lastChecked">上次检查</dt>
        <dd v-if="info.checkedAt || info.lastChecked">{{ localDate(info.checkedAt || info.lastChecked) }}</dd>
      </dl>
      <p v-if="info.status !== 'not_required'" class="notice">
        “配置已保存”不等于服务商已开通或当前可连接；点击检测只进行 TLS、AUTH 与 NOOP，不发送邮件。
      </p>
      <div class="smtp-setup-guide">
        <h4>{{ guide.label }} · {{ info.status === 'not_required' ? '当前通道说明' : '待完成步骤' }}</h4>
        <ol>
          <li v-for="step in steps" :key="step">{{ step }}</li>
        </ol>
        <div class="row">
          <a v-if="guide.url" class="link" :href="guide.url" target="_blank" rel="noopener noreferrer">
            打开官方设置
            <ExternalLink />
          </a>
          <a v-if="guide.help" class="link" :href="guide.help" target="_blank" rel="noopener noreferrer">
            官方操作说明
            <ExternalLink />
          </a>
        </div>
      </div>
      <div v-if="info.status !== 'not_required'" class="credential-actions">
        <button class="btn primary" :disabled="checking" @click="configuring = true">
          <Settings2 />
          {{ info.configured ? '维护 SMTP 配置' : '自动预填并配置 SMTP' }}
        </button>
        <button class="btn" :disabled="checking || !info.configured" @click="load(true)">
          <LoaderCircle v-if="checking" class="spin" />
          <MailCheck v-else />
          检测已有 SMTP 连接
        </button>
      </div>
      <p v-if="checking" role="status">正在核对加密连接与已有授权码，未发送邮件…</p>
    </template>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <button v-if="!loading && !checking" class="link" @click="load()">
      <RefreshCw />
      重新读取配置
    </button>
    <template #foot><button class="btn" :disabled="checking" @click="close">关闭</button></template>
  </Modal>
  <SMTPAccount
    v-if="configuring"
    :account="account"
    :preset="info"
    @close="configuring = false"
    @connected="connected"
  />
</template>
