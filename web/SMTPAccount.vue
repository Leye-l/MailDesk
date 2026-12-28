<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, useId, watch } from 'vue'
import { ExternalLink, Eye, EyeOff, LoaderCircle, LockKeyhole } from '@lucide/vue'
import { api, notify, same } from './api'
import Modal from './Modal.vue'
import { smtpProviderForAddress, smtpGuide } from './smtpSetup'
import './smtp.css'

const props = defineProps({ account: Object, preset: Object })
const emit = defineEmits(['close', 'connected'])
const id = useId()
const providers = [
  {
    value: 'qq',
    title: 'QQ 邮箱',
    host: 'smtp.qq.com',
    domains: ['qq.com', 'foxmail.com'],
    help: 'https://service.mail.qq.com/',
  },
  {
    value: 'gmail',
    title: 'Google Gmail 邮箱',
    host: 'smtp.gmail.com',
    domains: ['gmail.com', 'googlemail.com'],
    help: 'https://support.google.com/accounts/answer/185833?hl=zh-Hans',
  },
  {
    value: '163',
    title: '网易 163 邮箱',
    host: 'smtp.163.com',
    domains: ['163.com'],
    help: 'https://help.mail.163.com/',
  },
  {
    value: '126',
    title: '网易 126 邮箱',
    host: 'smtp.126.com',
    domains: ['126.com'],
    help: 'https://help.mail.163.com/',
  },
  { value: 'custom', title: '自定义 SMTP', host: '' },
]
const address = props.account?.Sender || ''
const addressDomain = address.split('@')[1]?.toLowerCase()
const initial = address
  ? providers.find((item) => item.domains?.includes(addressDomain)) ||
    providers.find((item) => item.value === 'custom')
  : providers[0]
const form = reactive({
  provider: initial.value,
  sender: address,
  host: initial.host,
  port: 465,
  security: 'tls',
  remember: true,
})
if (props.preset && !props.preset.configured && props.preset.status !== 'not_required') {
  const preset = providers.find((item) => item.value === props.preset.provider)
  if (
    preset &&
    validHost(props.preset.host) &&
    validPort(props.preset.port) &&
    ['tls', 'starttls'].includes(props.preset.security)
  ) {
    Object.assign(form, {
      provider: preset.value,
      host: props.preset.host,
      port: props.preset.port,
      security: props.preset.security,
    })
  }
}
const provider = computed(() => providers.find((item) => item.value === form.provider))
const setupGuide = computed(() => smtpGuide(form.provider, form.sender))
const setupMessage = ref('')
const secret = ref(),
  revealed = ref(false),
  hasCode = ref(false)
const loading = ref(!!address),
  loadFailed = ref(false),
  saving = ref(false)
const problem = ref(''),
  errorBox = ref(),
  confirmClose = ref(false)
const configured = ref(false)
const server = computed(() => ({
  Provider: form.provider,
  Sender: form.sender.trim(),
  Username: form.sender.trim(),
  Host: form.host.trim().toLowerCase(),
  Port: Number(form.port),
  Security: form.security,
}))
const identity = computed(() => JSON.stringify(server.value))
const original = ref(identity.value),
  remembered = ref(form.remember)
const reuse = computed(() => configured.value && identity.value === original.value)
const dirty = computed(
  () => hasCode.value || identity.value !== original.value || form.remember !== remembered.value,
)
let request

// The code lives only in the input, never in the settings snapshot or a URL.
function clearCode() {
  if (secret.value) secret.value.value = ''
  hasCode.value = false
  revealed.value = false
}
function selectProvider() {
  form.host = provider.value.host
  form.security = 'tls'
  form.port = 465
}
function detectProvider() {
  const kind = smtpProviderForAddress(form.sender)
  const detected = providers.find((item) => item.value === kind)
  if (!detected || !detected.host) {
    setupMessage.value =
      kind === 'microsoft'
        ? 'Outlook / Microsoft 365 请使用微软官方登录通道，已有 Graph 发信授权无需开启 SMTP。'
        : '此域名没有内置服务器预设，请按服务商官方说明配置自定义 SMTP。'
    return
  }
  form.provider = detected.value
  selectProvider()
  setupMessage.value = `已预填 ${detected.host} · 465 · SSL/TLS；仍需完成服务商开通并验证授权码。`
}
function changeSecurity() {
  form.port = form.security === 'tls' ? 465 : 587
}
watch(
  () => [form.provider, form.host, form.port, form.security, form.sender],
  () => {
    if (loading.value) return
    const removed = hasCode.value
    clearCode()
    if (removed) problem.value = '服务器设置已变更，请重新输入该服务器的授权码。'
  },
)

async function load() {
  if (request) return
  loading.value = true
  loadFailed.value = false
  const current = (request = new AbortController())
  try {
    const data = await api('smtpSettings', { Item: props.account }, current.signal)
    if (current.signal.aborted || !data.configured) return
    const preset = providers.find((item) => item.value === data.provider)
    if (
      !preset ||
      !same(data.sender, address) ||
      !validHost(data.host) ||
      (preset.host && preset.host !== data.host) ||
      !validPort(data.port) ||
      !['tls', 'starttls'].includes(data.security)
    )
      throw Error()
    Object.assign(form, {
      provider: data.provider,
      host: data.host,
      port: data.port,
      security: data.security,
      remember: data.persisted === true,
    })
    original.value = identity.value
    remembered.value = form.remember
    configured.value = true
  } catch {
    if (!current.signal.aborted) loadFailed.value = true
  } finally {
    if (request === current) {
      loading.value = false
      request = null
    }
  }
}
function validHost(host) {
  return (
    typeof host === 'string' &&
    host.length <= 253 &&
    host.includes('.') &&
    host.split('.').every((s) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(s))
  )
}
function validPort(port) {
  return Number.isInteger(port) && port > 0 && port <= 65535
}
function error(message) {
  problem.value = message
  nextTick(() => errorBox.value?.scrollIntoView({ block: 'nearest' }))
}
async function save() {
  if (request || saving.value || loading.value || loadFailed.value || confirmClose.value) return
  const { Sender, Host, Port } = server.value
  const [name, domain, extra] = Sender.split('@')
  if (
    !name ||
    extra !== undefined ||
    !validHost(domain) ||
    Sender.includes('----') ||
    /[\s,;|<>]/.test(name) ||
    name.split('.').some((v) => !v)
  )
    return error('请填写一个完整的邮箱地址。')
  if (!validHost(Host)) return error('请填写 SMTP 服务器域名，不含协议、端口或路径。')
  if (!validPort(Port)) return error('端口应为 1 到 65535 之间的整数。')
  if (!secret.value.value.trim() && (!reuse.value || secret.value.value))
    return error(
      form.provider === 'gmail'
        ? '请输入 Google 应用专用密码，不要使用 Google 登录密码。'
        : '请输入 SMTP 授权码，不要使用邮箱登录密码。',
    )
  problem.value = ''
  revealed.value = false
  saving.value = true
  const current = (request = new AbortController())
  try {
    const result = await api(
      'connectSMTP',
      {
        Item: props.account || {},
        SMTP: { ...server.value, Password: secret.value.value },
        Remember: form.remember,
      },
      current.signal,
    )
    if (current.signal.aborted) return
    if (!same(result?.sender, Sender)) {
      error('未确认保存结果，请关闭后重新检查该邮箱的 SMTP 设置。')
      return
    }
    clearCode()
    original.value = identity.value
    remembered.value = form.remember
    notify('SMTP 已验证并保存，未发送邮件。')
    emit('connected', { sender: Sender })
  } catch (e) {
    if (current.signal.aborted) return
    // Never display a remote server's reply, which may echo authentication data.
    error(
      e.uncertain
        ? '连接中断，保存结果未确认。请重新打开邮箱设置核对。'
        : form.provider === 'gmail'
          ? '验证或保存失败。请核对 Gmail 地址和应用专用密码，确认账号支持该方式后重试。'
          : '验证或保存失败。请核对服务器设置、邮箱地址和授权码，确认已开启 SMTP 后重试。',
    )
  } finally {
    if (request === current) {
      saving.value = false
      request = null
    }
  }
}
function stop() {
  request?.abort()
  request = null
  saving.value = false
}
function cancelVerification() {
  stop()
  error('已停止等待。保存结果尚未确认，请重新打开邮箱设置核对。')
}
function discard() {
  stop()
  clearCode()
  emit('close')
}
function close() {
  if (saving.value) cancelVerification()
  if (dirty.value) {
    revealed.value = false
    confirmClose.value = true
  } else discard()
}
function guardUnload(e) {
  if (!dirty.value && !saving.value) return
  e.preventDefault()
  e.returnValue = ''
}
onMounted(() => {
  window.addEventListener('beforeunload', guardUnload)
  if (address) load()
})
onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', guardUnload)
  stop()
  clearCode()
})
</script>

<template>
  <Modal title="添加 SMTP 邮箱" @close="close">
    <p v-if="loading" role="status">正在读取 SMTP 设置…</p>
    <p v-else-if="loadFailed" class="error" role="alert">
      未能读取 SMTP 设置。
      <button class="link" @click="load">重试</button>
    </p>
    <form
      v-else
      :id="id"
      class="smtp-form stack"
      autocomplete="off"
      novalidate
      :aria-busy="saving"
      @submit.prevent="save"
      @input="problem = ''"
    >
      <fieldset :disabled="saving">
        <label>
          邮箱服务商
          <select v-model="form.provider" aria-label="邮箱服务商" @change="selectProvider">
            <option v-for="item in providers" :key="item.value" :value="item.value">{{ item.title }}</option>
          </select>
        </label>
        <template v-if="form.provider === 'custom'">
          <label>
            SMTP 服务器
            <input
              v-model="form.host"
              placeholder="smtp.example.org"
              maxlength="253"
              autocapitalize="off"
              spellcheck="false"
              required
            />
          </label>
          <div class="smtp-endpoint">
            <label>
              连接安全
              <select v-model="form.security" aria-label="连接安全" @change="changeSecurity">
                <option value="tls">SSL/TLS</option>
                <option value="starttls">STARTTLS</option>
              </select>
            </label>
            <label>
              端口
              <input type="number" v-model="form.port" inputmode="numeric" min="1" max="65535" required />
            </label>
          </div>
        </template>
        <small v-else class="smtp-summary">
          <LockKeyhole aria-hidden="true" />
          {{ form.host }} · {{ form.port }} · {{ form.security === 'tls' ? 'SSL/TLS' : 'STARTTLS' }}
        </small>
        <label>
          邮箱地址
          <input
            v-model="form.sender"
            type="email"
            :readonly="!!address"
            :autofocus="!address"
            :placeholder="'name@' + (provider.host.slice(5) || 'example.org')"
            autocapitalize="off"
            autocomplete="off"
            spellcheck="false"
            maxlength="254"
            required
          />
        </label>
        <div class="smtp-auto-detect">
          <button class="btn" type="button" :disabled="saving || !form.sender.trim()" @click="detectProvider">
            按邮箱自动配置服务器
          </button>
          <small v-if="setupMessage" role="status">{{ setupMessage }}</small>
        </div>
        <div>
          <label :for="id + '-code'">SMTP 授权码</label>
          <div class="smtp-secret">
            <input
              ref="secret"
              :id="id + '-code'"
              :type="revealed ? 'text' : 'password'"
              :placeholder="
                reuse
                  ? '留空保留原授权码'
                  : form.provider === 'gmail'
                    ? '输入 Google 生成的应用专用密码'
                    : '输入邮箱服务商生成的授权码'
              "
              :required="!reuse"
              :aria-describedby="id + '-help'"
              autocomplete="off"
              spellcheck="false"
              autocapitalize="off"
              @input="hasCode = !!$event.target.value"
            />
            <button
              type="button"
              class="ico"
              :aria-label="revealed ? '隐藏授权码' : '显示授权码'"
              @click="revealed = !revealed"
            >
              <EyeOff v-if="revealed" />
              <Eye v-else />
            </button>
          </div>
          <small :id="id + '-help'" class="smtp-help">
            <template v-if="form.provider === 'gmail'">
              使用 Google 应用专用密码，不是 Google 登录密码。Google
              要求账号已开启两步验证；部分组织或高级保护账号不提供此方式。
              <a :href="provider.help" target="_blank" rel="noopener noreferrer">
                Google 官方帮助
                <ExternalLink />
              </a>
            </template>
            <template v-else-if="provider.help">
              请在{{ provider.title }}网页版开启 SMTP 并生成授权码，不要填写登录密码。
              <a :href="provider.help" target="_blank" rel="noopener noreferrer">
                官方帮助
                <ExternalLink />
              </a>
            </template>
            <template v-else>请核对服务器域名。使用完整邮箱地址登录，只填写该服务器的授权码。</template>
          </small>
          <details class="smtp-setup-guide">
            <summary>服务商开通步骤与官方入口</summary>
            <ol>
              <li v-for="step in setupGuide.steps" :key="step">{{ step }}</li>
            </ol>
            <a v-if="setupGuide.url" :href="setupGuide.url" target="_blank" rel="noopener noreferrer">
              打开官方设置
              <ExternalLink />
            </a>
            <p>自动预填不会更改服务商开通状态。不会降低 TLS 校验或自动启用 Basic Auth。</p>
          </details>
        </div>
        <div>
          <label class="smtp-remember">
            <input type="checkbox" v-model="form.remember" :aria-describedby="id + '-storage'" />
            在此设备上记住 SMTP 授权码
          </label>
          <small :id="id + '-storage'">
            {{
              form.remember
                ? '使用 Windows DPAPI 加密，保存在本机。'
                : '授权码仅在本次运行时使用，退出应用后需重新输入。'
            }}
          </small>
        </div>
      </fieldset>
      <p role="status">
        {{ saving ? '正在验证 SMTP 身份，不会发送邮件…' : '验证只检查 SMTP 登录，不发送邮件。' }}
      </p>
      <p v-if="problem" ref="errorBox" class="error" role="alert">{{ problem }}</p>
    </form>
    <template #foot>
      <button class="btn" @click="saving ? cancelVerification() : close()">
        {{ saving ? '取消验证' : '取消' }}
      </button>
      <button class="btn primary" type="submit" :form="id" :disabled="loading || loadFailed || saving">
        <LoaderCircle v-if="saving" class="spin" />
        验证并保存
      </button>
    </template>
  </Modal>
  <Modal v-if="confirmClose" title="要放弃 SMTP 设置吗？" @close="confirmClose = false">
    <p>本次输入的授权码和未保存的设置会被清除。</p>
    <template #foot>
      <button class="btn" autofocus @click="confirmClose = false">继续编辑</button>
      <button class="btn danger" @click="discard">放弃修改</button>
    </template>
  </Modal>
</template>
