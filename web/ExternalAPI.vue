<script setup>
import { ref, computed, onMounted } from 'vue'
import {
  KeyRound,
  Copy,
  Eye,
  EyeOff,
  RotateCw,
  CheckCircle2,
  AlertCircle,
  Terminal,
  ShieldCheck,
  Activity,
} from '@lucide/vue'
import { api, notify } from './api'
import Modal from './Modal.vue'

const status = ref({
  enabled: true,
  requireKey: false,
  hasKey: false,
  key: '',
  updated: '',
  baseUrl: 'http://127.0.0.1:23180/v1',
})
const loading = ref(true)
const saving = ref(false)
const revealKey = ref(false)
const confirmRotate = ref(false)
const activeLang = ref('python')
const testResult = ref(null)
const testError = ref('')
const testing = ref(false)

const displayKey = computed(() => {
  if (!status.value.key) return '尚未生成（开启密钥鉴权后自动生成）'
  if (revealKey.value) return status.value.key
  return status.value.key.slice(0, 10) + '••••••••••••••••••••••••••••' + status.value.key.slice(-6)
})

const snippetKey = computed(() => (revealKey.value && status.value.key ? status.value.key : '<YOUR_API_KEY>'))

const curlSnippet = computed(() => {
  const base = status.value.baseUrl
  const auth = status.value.requireKey ? ` -H "Authorization: Bearer ${snippetKey.value}"` : ''
  return `# 1. 健康检查
curl${auth} "${base}/health"

# 2. 实时拉取指定 163/Outlook 账号最新邮件并自动提取验证码
curl${auth} \\
  "${base}/inbox/latest?email=yourname@163.com&folder=inbox&refresh=1"

# 3. 批量并发同步收件箱
curl -X POST${auth} -H "Content-Type: application/json" \\
  -d '{"all": true, "folder": "inbox", "limit": 15, "concurrency": 6, "async": true}' \\
  "${base}/inbox/sync"

# 4. 调用已连接账号发送邮件
curl -X POST${auth} -H "Content-Type: application/json" \\
  -d '{"sender":"yourname@163.com","recipient":"user@qq.com","subject":"通知","body":"您好，这是一封测试邮件。","format":"Text"}' \\
  "${base}/send"`
})

const pythonSnippet = computed(() => {
  const base = status.value.baseUrl
  const headerInit = status.value.requireKey
    ? `HEADERS = {"Authorization": "Bearer ${snippetKey.value}"}\n`
    : 'HEADERS = {}\n'
  return `import requests

BASE = "${base}"
${headerInit}
# 1. 实时刷新并获取 163/Outlook 邮箱最新验证码
r = requests.get(
    f"{BASE}/inbox/latest",
    headers=HEADERS,
    params={"email": "yourname@163.com", "folder": "inbox", "refresh": "1"},
    timeout=30,
).json()
if r["ok"] and r["data"]["found"]:
    print("验证码:", r["data"]["extractedCode"])
    print("主题:", r["data"]["message"]["subject"])

# 2. 同步指定账号（或 all=True 并发同步全部账号）
sync_res = requests.post(
    f"{BASE}/inbox/sync",
    headers=HEADERS,
    json={"email": "yourname@163.com", "folder": "inbox", "limit": 20},
    timeout=30,
).json()
print("同步结果:", sync_res)

# 3. 发送单封邮件
send_res = requests.post(
    f"{BASE}/send",
    headers=HEADERS,
    json={
        "sender": "yourname@163.com",
        "recipient": "user@qq.com",
        "subject": "验证码通知",
        "body": "您的验证码是 123456，5 分钟内有效。",
        "format": "Text",
    },
    timeout=30,
).json()
print("发送结果:", send_res)`
})

const endpoints = [
  ['GET', '/v1/health', '服务状态、版本号、已连接账号数与缓存邮件数'],
  ['GET', '/v1/accounts', '分页查询邮箱账号及最近收信同步状态（不含密钥）'],
  ['POST', '/v1/inbox/sync', '同步单个账号或高并发批量同步全部账号收件箱'],
  ['GET', '/v1/inbox/sync/status', '查询当前批量同步进度、成功/失败计数与错误明细'],
  ['POST', '/v1/inbox/sync/cancel', '停止进行中的收信箱批量同步任务'],
  ['GET', '/v1/inbox/messages', '搜索/分页读取已同步邮件（支持按 account_id / email / query 过滤）'],
  ['GET', '/v1/inbox/message', '读取单封邮件完整正文（纯文本 + HTML + 自动提取验证码）'],
  ['GET', '/v1/inbox/latest', '一站式查询最新邮件并提取验证码（refresh=1 时实时同步）'],
  ['POST', '/v1/send', '使用指定已连接账号发送纯文本/HTML 邮件并记录发送日志'],
  ['GET', '/v1/customers', '分页查询客户管理名单'],
  ['GET', '/v1/templates', '分页查询已保存的邮件模板'],
  ['GET / POST', '/v1/tasks', '查询发送任务列表或创建新的高并发批量发送任务（并发 1–100）'],
  ['POST', '/v1/tasks/{id}/start|pause|resume|cancel', '启动、暂停、继续或取消指定发送任务'],
]

async function loadStatus() {
  loading.value = true
  try {
    status.value = await api('externalAPIStatus')
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    loading.value = false
  }
}

async function saveConfig(next) {
  saving.value = true
  testResult.value = null
  testError.value = ''
  try {
    status.value = await api('externalAPISave', {
      ExternalAPI: {
        Enabled: next.enabled,
        RequireKey: next.requireKey,
      },
    })
    notify('外部 API 配置已更新')
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    saving.value = false
  }
}

async function rotateKey() {
  confirmRotate.value = false
  saving.value = true
  testResult.value = null
  testError.value = ''
  try {
    status.value = await api('externalAPIRotate')
    revealKey.value = true
    notify('已生成新的 API Key，旧密钥立即失效')
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    saving.value = false
  }
}

async function copyText(text, label) {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    notify(`已复制${label}`)
  } catch {
    notify('复制失败，请手动选中复制', 'error')
  }
}

async function runHealthTest() {
  testing.value = true
  testResult.value = null
  testError.value = ''
  try {
    const headers = status.value.requireKey && status.value.key
      ? { Authorization: `Bearer ${status.value.key}` }
      : {}
    const res = await fetch('/v1/health', { method: 'GET', headers })
    const body = await res.json()
    if (!res.ok || !body.ok) {
      testError.value = body.error || `HTTP ${res.status}`
    } else {
      testResult.value = body.data
    }
  } catch (e) {
    testError.value = e.message || '请求失败'
  } finally {
    testing.value = false
  }
}

onMounted(loadStatus)
</script>

<template>
  <section class="extapi-wrap" aria-label="外部 REST API 管理">
    <div class="panel settings-card">
      <h2>
        <KeyRound />
        外部 REST API 配置
      </h2>
      <p>
        本机第三方程序、Python 脚本或 AI 工具可直接通过固定地址调用收信箱、验证码提取、单封发信与批量任务接口。默认免 Key 本机直连，仅监听 <code>127.0.0.1</code> 且自动拦截跨站网页请求。
      </p>

      <div class="setting-row">
        <span>
          启用外部 REST API
          <small>仅监听本机回环地址 127.0.0.1，不对外网暴露。</small>
        </span>
        <button
          class="toggle"
          role="switch"
          aria-label="启用外部 REST API"
          :aria-checked="status.enabled"
          :disabled="loading || saving"
          @click="saveConfig({ enabled: !status.enabled, requireKey: status.requireKey })"
        >
          <span />
        </button>
      </div>

      <div class="setting-row">
        <span>
          启用 API Key 鉴权（可选）
          <small>关闭时本机调用无需任何请求头；开启后需传 Authorization: Bearer &lt;key&gt; 或 X-API-Key。</small>
        </span>
        <button
          class="toggle"
          role="switch"
          aria-label="启用 API Key 鉴权"
          :aria-checked="status.requireKey"
          :disabled="loading || saving"
          @click="saveConfig({ enabled: status.enabled, requireKey: !status.requireKey })"
        >
          <span />
        </button>
      </div>

      <div class="extapi-fields">
        <div class="extapi-field">
          <span class="extapi-label">接口根地址（固定端口）</span>
          <div class="extapi-copy-box">
            <code>{{ status.baseUrl }}</code>
            <button class="btn" @click="copyText(status.baseUrl, '接口根地址')">
              <Copy />
              复制地址
            </button>
          </div>
        </div>

        <div v-if="status.requireKey" class="extapi-field">
          <span class="extapi-label">API Key（请求头：Authorization: Bearer &lt;key&gt; 或 X-API-Key）</span>
          <div class="extapi-copy-box">
            <code class="extapi-key-text">{{ displayKey }}</code>
            <div class="row">
              <button
                v-if="status.key"
                class="ico"
                :aria-label="revealKey ? '隐藏 API Key' : '显示 API Key'"
                :title="revealKey ? '隐藏密钥' : '显示完整密钥'"
                @click="revealKey = !revealKey"
              >
                <EyeOff v-if="revealKey" />
                <Eye v-else />
              </button>
              <button
                v-if="status.key"
                class="btn"
                @click="copyText(status.key, 'API Key')"
              >
                <Copy />
                复制密钥
              </button>
              <button class="btn" :disabled="saving" @click="confirmRotate = true">
                <RotateCw />
                {{ status.hasKey ? '轮换密钥' : '生成密钥' }}
              </button>
            </div>
          </div>
        </div>
      </div>

      <div class="extapi-actions">
        <button
          class="btn primary"
          :disabled="!status.enabled || (status.requireKey && !status.key) || testing"
          @click="runHealthTest"
        >
          <Activity />
          {{ testing ? '测试中…' : '测试 API 连通性' }}
        </button>
        <span class="muted">
          <ShieldCheck />
          {{ status.requireKey ? '已开启密钥鉴权' : '当前为免 Key 本机直连模式' }} · 不返回任何账号密码或 OAuth 令牌。
        </span>
      </div>

      <div v-if="testResult" class="notice extapi-test-ok" role="status">
        <CheckCircle2 />
        <div>
          <strong>连接正常</strong> · {{ testResult.service }} {{ testResult.version }} · 共
          {{ testResult.accounts }} 个邮箱（已连接 {{ testResult.connectedAccounts }} 个）· 已缓存
          {{ testResult.cachedMessages }} 封邮件
        </div>
      </div>
      <p v-if="testError" class="error" role="alert">
        <AlertCircle />
        {{ testError }}
      </p>
    </div>

    <div class="panel settings-card">
      <h2>
        <Terminal />
        快速接入示例
      </h2>
      <div class="extapi-code-bar">
        <div class="choices">
          <button :aria-pressed="activeLang === 'python'" @click="activeLang = 'python'">Python (requests)</button>
          <button :aria-pressed="activeLang === 'curl'" @click="activeLang = 'curl'">cURL</button>
        </div>
        <button
          class="btn"
          @click="copyText(activeLang === 'python' ? pythonSnippet : curlSnippet, '示例代码')"
        >
          <Copy />
          复制代码
        </button>
      </div>
      <pre class="extapi-code"><code>{{ activeLang === 'python' ? pythonSnippet : curlSnippet }}</code></pre>
    </div>

    <div class="panel settings-card">
      <h2>接口列表（全部返回 JSON：{"ok": true, "data": ...}）</h2>
      <div class="extapi-table-wrap">
        <table class="extapi-table">
          <thead>
            <tr>
              <th>方法</th>
              <th>路径</th>
              <th>说明</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="[method, path, desc] in endpoints" :key="path">
              <td><span class="extapi-method">{{ method }}</span></td>
              <td><code>{{ path }}</code></td>
              <td>{{ desc }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>

  <Modal v-if="confirmRotate" title="重新生成 API Key？" @close="confirmRotate = false">
    <p>生成新密钥后，旧密钥会立即失效，正在使用旧密钥的外部脚本需要同步更新。</p>
    <template #foot>
      <button class="btn" @click="confirmRotate = false">取消</button>
      <button class="btn danger" @click="rotateKey">确认重新生成</button>
    </template>
  </Modal>
</template>

<style scoped>
.extapi-wrap {
  display: grid;
  gap: 16px;
  max-width: 980px;
}

.extapi-fields {
  display: grid;
  gap: 14px;
  margin-top: 14px;
}

.extapi-field {
  display: grid;
  gap: 6px;
}

.extapi-label {
  font-size: 13px;
  color: var(--muted);
}

.extapi-copy-box {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 10px;
  background: var(--soft);
  border: 1px solid var(--line);
}

.extapi-key-text {
  word-break: break-all;
  font-size: 13.5px;
}

.extapi-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 14px;
  margin-top: 16px;
}

.extapi-actions .muted {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
}

.extapi-test-ok {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 12px;
}

.extapi-code-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin: 10px 0;
}

.extapi-code {
  margin: 0;
  padding: 14px 16px;
  border-radius: 10px;
  background: var(--soft);
  border: 1px solid var(--line);
  overflow-x: auto;
  font-size: 13px;
  line-height: 1.6;
}

.extapi-table-wrap {
  overflow-x: auto;
  margin-top: 10px;
}

.extapi-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}

.extapi-table th,
.extapi-table td {
  text-align: left;
  padding: 10px 10px;
  border-bottom: 1px solid var(--line);
}

.extapi-table th {
  color: var(--muted);
  font-weight: 600;
  font-size: 12.5px;
}

.extapi-method {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 6px;
  font-size: 12px;
  font-weight: 650;
  background: var(--active);
  color: var(--accent);
  white-space: nowrap;
}
</style>
