<script setup>
import { computed, ref, onMounted, onBeforeUnmount } from 'vue'
import { Paperclip, Send, ShieldCheck, LoaderCircle, History, Download } from '@lucide/vue'
import { desk, api, shortSize, localDate } from './api'
import { clean, sizeOf, textOf } from './mailFormat'
import Modal from './Modal.vue'
import ConfigID from './ConfigID.vue'
import EmailHTMLPreview from './EmailHTMLPreview.vue'
const props = defineProps({ payload: Object })
const emit = defineEmits(['close', 'sent', 'history'])
const stage = ref('preview'),
  issue = ref(''),
  ticket = ref(''),
  seconds = ref(120),
  submitted = ref(false)
const reviewed = ref(false),
  outcome = ref('unknown')
let ctrl, timer, deadline
const savedLogin = computed(() => {
  const info = props.payload?.Login
  return !!(info && info.state && info.state !== 'none')
})
const isSMTP = computed(() => props.payload.Login?.mode === 'smtp')
const missingAttachment = computed(
  () =>
    !props.payload.Files.length && /(附件|附上|随信附|attached|attachment)/i.test(textOf(props.payload.Item)),
)
const failureTitle = computed(
  () =>
    ({
      unsent: '本次未提交',
      rejected: isSMTP.value ? 'SMTP 服务器未接受邮件' : '微软未接受邮件',
      throttled: isSMTP.value ? 'SMTP 服务器暂时限流' : '微软暂时限流',
      unauthorized: '未获发信授权',
    })[outcome.value] || '提交结果待核对',
)
const title = computed(
  () =>
    ({
      preview: '邮件预览',
      config: '配置微软登录',
      login: isSMTP.value ? '核对 SMTP 连接' : '等待微软登录',
      confirm: '确认发送',
      sending: '正在提交',
      failure: failureTitle.value,
    })[stage.value],
)
function download(file) {
  // Download only the bytes from the frozen preview, not a local path.
  const bytes = Uint8Array.from(atob(file.Content), (c) => c.charCodeAt(0))
  const url = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }))
  const link = document.createElement('a')
  link.href = url
  link.download = file.Name
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 10000)
}
function expire() {
  if (stage.value !== 'confirm') return
  seconds.value = Math.max(0, Math.ceil((deadline - Date.now()) / 1000))
  if (seconds.value <= 0) {
    clearInterval(timer)
    void cancelTicket()
    issue.value = '确认已过期，未提交。请重新登录。'
    stage.value = 'preview'
  }
}
onMounted(() => document.addEventListener('visibilitychange', expire))
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', expire)
  ctrl?.abort()
  clearInterval(timer)
  void cancelTicket()
})
const canQuickSend = computed(() => savedLogin.value && !props.payload?.Review)
async function login() {
  if (stage.value !== 'preview' || (props.payload.Review && !reviewed.value)) return
  // Imported refresh-token accounts keep their own client registration in the
  // local login session, so a global client ID is not required for them.
  if (!desk.client && !savedLogin.value) {
    stage.value = 'config'
    return
  }
  stage.value = 'login'
  issue.value = ''
  ctrl = new AbortController()
  try {
    const { Item, Files, Review } = props.payload
    const result = await api(
      'login',
      { Item, Files, Reviewed: Review?.ID || 0, ReportedAt: Review?.ReportedAt || '' },
      ctrl.signal,
    )
    ticket.value = result.ticket
    if (ctrl.signal.aborted) {
      await cancelTicket()
      return
    }
    stage.value = 'confirm'
    deadline = Date.now() + 120000
    seconds.value = 120
    if (canQuickSend.value) {
      await confirmSend()
      return
    }
    timer = setInterval(expire, 500)
  } catch (e) {
    if (e.name !== 'AbortError') {
      stage.value = 'preview'
      issue.value = e.message
    }
  }
}
async function cancelTicket() {
  if (!ticket.value) return
  const token = ticket.value
  ticket.value = ''
  try {
    await api('cancel', { Ticket: token })
  } catch {}
}
async function cancel() {
  if (['sending'].includes(stage.value)) return
  clearInterval(timer)
  ctrl?.abort()
  if (stage.value === 'confirm') await cancelTicket()
  emit('close')
}
async function confirmSend() {
  expire()
  if (stage.value !== 'confirm' || !ticket.value || submitted.value) return
  clearInterval(timer)
  submitted.value = true
  stage.value = 'sending'
  const token = ticket.value
  ticket.value = ''
  try {
    const r = await api('confirm', { Ticket: token })
    emit('sent', r.message)
  } catch (e) {
    issue.value = e.message
    outcome.value = e.outcome || 'unknown'
    stage.value = 'failure'
  }
}
</script>
<template>
  <Modal
    :title="title"
    wide
    :locked="stage === 'sending'"
    @close="cancel"
    :back="stage === 'config'"
    @back="stage = 'preview'"
  >
    <ConfigID v-if="stage === 'config'" @saved="stage = 'preview'" />
    <div v-else-if="stage === 'login' || stage === 'sending'" class="waiting">
      <LoaderCircle class="spin" />
      <h3>
        {{
          stage === 'login'
            ? savedLogin
              ? isSMTP
                ? '正在连接 SMTP 发件服务器'
                : '正在核对已保存的登录'
              : '请在微软登录窗口选择发件账号'
            : isSMTP
              ? '等待 SMTP 服务器确认提交结果'
              : '等待微软确认提交结果'
        }}
      </h3>
      <p>{{ payload.Item.Sender }}</p>
      <small v-if="stage === 'login'">
        {{
          savedLogin
            ? isSMTP
              ? '正在检查加密连接和授权码，不发送邮件。核对后还需确认发送。'
              : '正在刷新授权并核对发件账号，无需打开浏览器。核对后还需确认发送。'
            : '请在 3 分钟内完成登录。返回这里后还需确认发送。'
        }}
      </small>
      <small v-else>正在提交这一封邮件，请勿重复发送。</small>
    </div>
    <div v-else class="preview">
      <p v-if="stage === 'confirm'" class="verified">
        <ShieldCheck />
        发件账号已核对
        <span>{{ seconds }} 秒内确认</span>
      </p>
      <p v-if="issue" role="alert" class="error">{{ issue }}</p>
      <p v-if="isSMTP && stage === 'preview'" class="notice">
        通过 SMTP
        加密连接提交。服务器接受不代表最终送达，部分邮箱不会自动保存到「已发送」。发送结果不明时，先核对收件结果或服务商记录，避免重复发送。
      </p>
      <div v-if="payload.Review && stage === 'preview'" class="warning review-check">
        <p v-if="payload.Review.Transport === 'smtp'">
          这封草稿有一次 SMTP
          提交结果待核对。请先确认收件结果、退信或服务商记录，部分邮箱不会自动保存到「已发送」。
          {{ payload.Review.ReportedAt ? '你曾登记过人工核对结果，再次提交可能重复发送。' : '' }}
        </p>
        <p v-else-if="payload.Review.ReportedAt">
          你在
          {{ localDate(payload.Review.ReportedAt, true) }}
          登记过：已在微软邮箱的「已发送」中找到这封草稿的提交记录。再次提交可能会重复发送。
        </p>
        <p v-else>
          这封草稿在
          {{ localDate(payload.Review.Updated, true) }}
          的提交结果不明。先查看微软邮箱的「已发送」，避免重复发送。
        </p>
        <label>
          <input type="checkbox" v-model="reviewed" />
          {{
            payload.Review.Transport === 'smtp'
              ? '我已核对收件结果及服务商记录，仍要继续'
              : payload.Review.ReportedAt
                ? '我已核对，仍要再次发送'
                : '我已核对「已发送」，仍要继续'
          }}
        </label>
      </div>
      <p v-if="missingAttachment && stage === 'preview'" class="warning">
        正文提到了附件，但目前没有添加文件。可返回编辑补充附件。
      </p>
      <p v-if="payload.SignatureWarning && stage === 'preview'" class="warning">
        {{ payload.SignatureWarning }}
      </p>
      <h3>{{ payload.Item.Subject }}</h3>
      <dl>
        <dt>发件人</dt>
        <dd>{{ payload.Item.Sender }}</dd>
        <dt>收件人</dt>
        <dd>{{ payload.Item.Recipient }}</dd>
      </dl>
      <div class="file-tray" v-if="payload.Files.length">
        <button
          v-for="f in payload.Files"
          class="chip"
          :key="f.Name"
          :title="'下载核对：' + f.Name"
          :aria-label="'下载附件 ' + f.Name"
          @click="download(f)"
        >
          <Paperclip />
          <span>{{ f.Name }}</span>
          <small>{{ shortSize(sizeOf(f)) }}</small>
          <Download />
        </button>
      </div>
      <div class="preview-body">
        <EmailHTMLPreview v-if="payload.Item.Format === 'EmailHTML'" :body="payload.Item.Body" />
        <div v-else-if="payload.Item.Format === 'HTML'" class="prose" v-html="clean(payload.Item.Body)"></div>
        <div v-else class="preline">{{ payload.Item.Body }}</div>
      </div>
    </div>
    <template v-if="stage !== 'config'" #foot>
      <button v-if="stage !== 'sending'" class="btn" @click="cancel">
        {{ stage === 'login' ? '取消登录' : stage === 'confirm' ? '取消发送' : '返回编辑' }}
      </button>
      <button
        v-if="stage === 'preview'"
        class="btn primary"
        :disabled="!!payload.Review && !reviewed"
        @click="login"
      >
        <Send v-if="canQuickSend" />
        <ShieldCheck v-else />
        {{
          canQuickSend
            ? '确认并立即发送'
            : isSMTP
              ? '核对 SMTP 连接'
              : savedLogin
                ? '使用已保存的授权'
                : desk.client
                  ? '登录微软账号'
                  : '配置微软登录'
        }}
      </button>
      <button v-else-if="stage === 'confirm'" class="btn primary" @click="confirmSend">
        <Send />
        确认发送
      </button>
      <button v-else-if="stage === 'failure'" class="btn" @click="emit('history')">
        <History />
        查看发送记录
      </button>
    </template>
  </Modal>
</template>
