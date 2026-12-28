<script setup>
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import {
  Inbox,
  ShieldAlert,
  Send,
  Search,
  RefreshCw,
  Square,
  Copy,
  Paperclip,
  ChevronLeft,
  ChevronRight,
  MailOpen,
  LoaderCircle,
  X,
  CheckCircle2,
  AlertCircle,
  Code2,
  FileText,
  PenLine,
} from '@lucide/vue'
import { api, notify } from './api'
import EmailHTMLPreview from './EmailHTMLPreview.vue'
import './inbox.css'

const props = defineProps({ params: { type: Object, default: () => ({}) } })
const emit = defineEmits(['go'])

const folders = [
  ['inbox', '收件箱', Inbox],
  ['junk', '垃圾箱', ShieldAlert],
  ['sent', '已发送', Send],
]

const folder = ref('inbox')
const accountQuery = ref('')
const accountGroup = ref('')
const onlyConnected = ref(true)
const accountPage = ref(1)
const accountPageSize = 50
const accounts = ref([])
const accountTotal = ref(0)
const connectedTotal = ref(0)
const totalMessages = ref(0)
const groups = ref([])
const accountsLoading = ref(false)

const selectedAccountId = ref(0)
const selectedAccountEmail = ref('')
const syncingAccountId = ref(0)

const msgQuery = ref('')
const msgPage = ref(1)
const msgPageSize = 30
const messages = ref([])
const msgTotal = ref(0)
const msgsLoading = ref(false)

const selectedMessageId = ref(0)
const detail = ref(null)
const detailLoading = ref(false)
const detailError = ref('')
const viewMode = ref('html')

const batchConcurrency = ref(16)
const syncState = ref({
  running: false,
  folder: 'inbox',
  concurrency: 16,
  total: 0,
  completed: 0,
  succeeded: 0,
  failed: 0,
  messagesFetched: 0,
  errors: [],
})

let accountSearchTimer = null
let msgSearchTimer = null
let syncPollTimer = null
let syncPollTick = 0
let disposed = false

const syncPercent = computed(() => {
  if (!syncState.value.total) return 0
  return Math.min(100, Math.round((syncState.value.completed / syncState.value.total) * 100))
})

const selectedAccountObj = computed(() =>
  accounts.value.find((a) => a.id === selectedAccountId.value) || null,
)

function formatShortTime(iso) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const now = new Date()
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  const hh = String(d.getHours()).padStart(2, '0')
  const mm = String(d.getMinutes()).padStart(2, '0')
  if (sameDay) return `${hh}:${mm}`
  return `${d.getMonth() + 1}/${d.getDate()} ${hh}:${mm}`
}

function protocolLabel(proto) {
  switch (proto) {
    case 'outlook':
      return 'Outlook REST'
    case 'graph':
      return 'Microsoft Graph'
    case 'imap-xoauth2':
      return 'IMAP XOAUTH2'
    case 'imap-login':
      return 'IMAP'
    default:
      return proto || ''
  }
}

async function loadAccounts(page = accountPage.value, quiet = false) {
  if (!quiet) accountsLoading.value = true
  try {
    const data = await api('inboxAccounts', {
      Inbox: {
        Folder: folder.value,
        Query: accountQuery.value.trim(),
        Group: accountGroup.value,
        OnlyConnected: onlyConnected.value,
        Page: page,
        PageSize: accountPageSize,
      },
    })
    if (disposed) return
    accounts.value = data.items || []
    accountTotal.value = data.total || 0
    accountPage.value = data.page || 1
    connectedTotal.value = data.connectedTotal || 0
    totalMessages.value = data.totalMessages || 0
    groups.value = data.groups || []
    if (data.sync) {
      syncState.value = data.sync
      if (data.sync.running) scheduleSyncPoll()
    }
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    accountsLoading.value = false
  }
}

async function loadMessages(page = msgPage.value, quiet = false) {
  if (!quiet) msgsLoading.value = true
  try {
    const data = await api('inboxMessages', {
      Inbox: {
        AccountID: selectedAccountId.value,
        Folder: folder.value,
        Query: msgQuery.value.trim(),
        Page: page,
        PageSize: msgPageSize,
      },
    })
    if (disposed) return
    messages.value = data.items || []
    msgTotal.value = data.total || 0
    msgPage.value = data.page || 1
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    msgsLoading.value = false
  }
}

async function openMessage(msg, refreshBody = false) {
  selectedMessageId.value = msg.id
  detailError.value = ''
  detailLoading.value = true
  try {
    const data = await api('inboxMessageDetail', {
      Inbox: { MessageID: msg.id, RefreshBody: refreshBody },
    })
    if (disposed || selectedMessageId.value !== msg.id) return
    detail.value = data
    viewMode.value = data.bodyHtml ? 'html' : 'text'
    // Update snippet/extractedCode in list cache if newly loaded.
    const idx = messages.value.findIndex((m) => m.id === msg.id)
    if (idx >= 0) {
      messages.value[idx] = {
        ...messages.value[idx],
        bodyLoaded: true,
        snippet: data.snippet || messages.value[idx].snippet,
        extractedCode: data.extractedCode || messages.value[idx].extractedCode,
      }
    }
  } catch (e) {
    detailError.value = e.message
  } finally {
    detailLoading.value = false
  }
}

async function syncOne(acc) {
  if (syncingAccountId.value) return
  syncingAccountId.value = acc.id
  try {
    const res = await api('inboxSyncOne', {
      Inbox: { AccountID: acc.id, Folder: folder.value, Limit: 20 },
    })
    notify(`${acc.email} 同步完成，拉取 ${res.fetched} 封邮件（${protocolLabel(res.protocol)}）`)
    await Promise.all([loadAccounts(accountPage.value, true), loadMessages(1, true)])
  } catch (e) {
    notify(`${acc.email} 同步失败：${e.message}`, 'error')
    await loadAccounts(accountPage.value, true)
  } finally {
    syncingAccountId.value = 0
  }
}

async function startBatchSync() {
  const c = Math.max(1, Math.min(64, Math.trunc(Number(batchConcurrency.value) || 16)))
  batchConcurrency.value = c
  syncPollTick = 0
  try {
    const snap = await api('inboxSyncAllStart', {
      Inbox: {
        Folder: folder.value,
        Group: accountGroup.value,
        Limit: 15,
        Concurrency: c,
      },
    })
    syncState.value = snap
    notify(`已启动 ${snap.concurrency} 并发同步，共 ${snap.total} 个已连接账号（163/QQ 自动控速防封）`)
    scheduleSyncPoll()
  } catch (e) {
    notify(e.message, 'error')
  }
}

async function stopBatchSync() {
  try {
    syncState.value = await api('inboxSyncCancel')
    notify('已请求停止批量同步')
  } catch (e) {
    notify(e.message, 'error')
  }
}

function scheduleSyncPoll() {
  clearTimeout(syncPollTimer)
  syncPollTimer = setTimeout(async () => {
    if (disposed) return
    try {
      const snap = await api('inboxSyncStatus')
      if (disposed) return
      const wasRunning = syncState.value.running
      syncState.value = snap
      if (snap.running) {
        // Refresh full lists every 3rd poll (~3.6s) during high-concurrency sync
        // so browser polling never competes with 64 concurrent sync writers.
        if (++syncPollTick % 3 === 0) {
          await Promise.all([loadAccounts(accountPage.value, true), loadMessages(msgPage.value, true)])
        }
        scheduleSyncPoll()
      } else if (wasRunning) {
        syncPollTick = 0
        await Promise.all([loadAccounts(accountPage.value, true), loadMessages(1, true)])
        notify(
          `批量同步结束：成功 ${snap.succeeded} 个，失败 ${snap.failed} 个，共拉取 ${snap.messagesFetched} 封邮件`,
        )
      }
    } catch {
      // ignore transient poll error
    }
  }, 1200)
}

function selectFolder(next) {
  if (folder.value === next) return
  folder.value = next
  selectedMessageId.value = 0
  detail.value = null
  detailError.value = ''
  loadAccounts(1)
  loadMessages(1)
}

function selectAccount(id, email = '', acc = null) {
  selectedAccountId.value = id
  selectedAccountEmail.value = email
  selectedMessageId.value = 0
  detail.value = null
  detailError.value = ''
  loadMessages(1)
  // Auto-sync connected accounts that have never been synced yet so 1 click shows mail.
  if (acc && acc.connected && !acc.lastSync && !acc.messageCount && !syncingAccountId.value) {
    syncOne(acc)
  }
}

function onAccountSearchInput() {
  clearTimeout(accountSearchTimer)
  accountSearchTimer = setTimeout(() => loadAccounts(1), 220)
}

function onMsgSearchInput() {
  clearTimeout(msgSearchTimer)
  msgSearchTimer = setTimeout(() => loadMessages(1), 220)
}

async function copyCode(code, event) {
  if (event) event.stopPropagation()
  try {
    await navigator.clipboard.writeText(code)
    notify(`已复制验证码：${code}`)
  } catch {
    notify('复制失败，请手动选中复制', 'error')
  }
}

async function copyText(text, label) {
  try {
    await navigator.clipboard.writeText(text)
    notify(`已复制${label}：${text}`)
  } catch {
    notify('复制失败，请手动选中复制', 'error')
  }
}

watch([accountGroup, onlyConnected], () => loadAccounts(1))

onMounted(async () => {
  if (props.params?.AccountID) {
    selectedAccountId.value = props.params.AccountID
    selectedAccountEmail.value = props.params.Email || ''
  }
  await Promise.all([loadAccounts(1), loadMessages(1)])
  if (props.params?.AccountID && !messages.value.length) {
    const target = accounts.value.find((a) => a.id === props.params.AccountID)
    if (target?.connected && !target.lastSync) {
      syncOne(target)
    } else if (props.params.Email) {
      syncOne({ id: props.params.AccountID, email: props.params.Email, connected: true })
    }
  }
})

onBeforeUnmount(() => {
  disposed = true
  clearTimeout(accountSearchTimer)
  clearTimeout(msgSearchTimer)
  clearTimeout(syncPollTimer)
})
</script>

<template>
  <section class="inbox-workspace" aria-label="多账号收信箱">
    <div class="inbox-toolbar">
      <div class="inbox-folders" role="group" aria-label="邮件文件夹">
        <button
          v-for="[key, label, Icon] in folders"
          :key="key"
          class="inbox-folder-btn"
          :aria-pressed="folder === key"
          @click="selectFolder(key)"
        >
          <Icon />
          {{ label }}
        </button>
      </div>

      <div class="inbox-toolbar-right">
        <div class="find inbox-search">
          <Search />
          <input
            v-model="msgQuery"
            aria-label="搜索全部邮件主题、发件人或内容"
            placeholder="搜索主题、发件人、验证码或账号…"
            maxlength="128"
            @input="onMsgSearchInput"
          />
          <button
            v-if="msgQuery"
            class="ico"
            aria-label="清空邮件搜索"
            @click="
              msgQuery = '';
              loadMessages(1)
            "
          >
            <X />
          </button>
        </div>

        <label class="inbox-concurrency" title="同时同步的账号协程数（1–64；163/QQ 会自动按主机限流防封）">
          <span>并发</span>
          <input
            v-model.number="batchConcurrency"
            type="number"
            min="1"
            max="64"
            step="1"
            :disabled="syncState.running"
          />
        </label>

        <button v-if="!syncState.running" class="btn primary" @click="startBatchSync">
          <RefreshCw />
          并发同步{{ accountGroup ? `「${accountGroup}」` : '全部已连接账号' }}
        </button>
        <button v-else class="btn danger" @click="stopBatchSync">
          <Square />
          停止同步
        </button>
      </div>
    </div>

    <div v-if="syncState.running || syncState.total > 0" class="inbox-sync-banner" role="status">
      <div class="inbox-sync-head">
        <span>
          <LoaderCircle v-if="syncState.running" class="spin" />
          <CheckCircle2 v-else />
          {{ syncState.running ? '正在并发拉取多账号邮件' : syncState.cancelled ? '批量同步已停止' : '最近一次批量同步完成' }}：
          <strong>{{ syncState.completed }} / {{ syncState.total }}</strong>
          （成功 {{ syncState.succeeded }} · 失败 {{ syncState.failed }} · 同步 {{ syncState.messagesFetched }} 封 ·
          {{ syncState.concurrency }} 并发）
        </span>
        <span>{{ syncPercent }}%</span>
      </div>
      <div class="inbox-progress-track">
        <div class="inbox-progress-fill" :style="{ width: syncPercent + '%' }"></div>
      </div>
      <details v-if="syncState.errors?.length" class="inbox-sync-errors">
        <summary>查看失败详情（{{ syncState.errors.length }} 条）</summary>
        <ul>
          <li v-for="err in syncState.errors" :key="err.accountId">
            <strong>{{ err.email }}</strong>：{{ err.error }}
          </li>
        </ul>
      </details>
    </div>

    <div class="inbox-grid">
      <!-- Left Pane: Accounts -->
      <aside class="inbox-pane" aria-label="邮箱账号列表">
        <div class="inbox-pane-head">
          <div class="inbox-pane-title">
            <span>邮箱账号</span>
            <small class="muted">已连接 {{ connectedTotal }}</small>
          </div>
          <div class="find">
            <Search />
            <input
              v-model="accountQuery"
              aria-label="筛选邮箱账号"
              placeholder="搜索邮箱地址…"
              maxlength="128"
              @input="onAccountSearchInput"
            />
          </div>
          <div class="inbox-account-filters">
            <select v-model="accountGroup" aria-label="按分组筛选账号">
              <option value="">全部分组</option>
              <option v-for="g in groups" :key="g" :value="g">{{ g }}</option>
            </select>
            <label class="inbox-check-inline">
              <input v-model="onlyConnected" type="checkbox" />
              仅已连接
            </label>
          </div>
        </div>

        <div class="inbox-scroll">
          <div
            class="inbox-account-row"
            :class="{ active: selectedAccountId === 0 }"
            @click="selectAccount(0, '')"
          >
            <div class="inbox-account-main">
              <span class="inbox-account-email">全部账号（聚合视图）</span>
              <span class="inbox-account-meta">查看当前文件夹所有已同步邮件</span>
            </div>
            <span class="inbox-count-badge">{{ totalMessages }}</span>
          </div>

          <div
            v-for="acc in accounts"
            :key="acc.id"
            class="inbox-account-row"
            :class="{ active: selectedAccountId === acc.id }"
          >
            <div class="inbox-account-main" @click="selectAccount(acc.id, acc.email, acc)">
              <span class="inbox-account-email" :title="acc.email">{{ acc.email }}</span>
              <span class="inbox-account-meta">
                <span class="inbox-pill" :class="acc.connected ? 'ok' : 'warn'">
                  {{ acc.connected ? (acc.mode === 'smtp' ? 'SMTP' : 'OAuth') : '未连接' }}
                </span>
                <span v-if="acc.lastError" class="inbox-pill err" :title="acc.lastError">同步异常</span>
                <span v-else-if="acc.lastSync">{{ formatShortTime(acc.lastSync) }}</span>
              </span>
            </div>
            <div class="inbox-account-actions">
              <span v-if="acc.messageCount" class="inbox-count-badge">{{ acc.messageCount }}</span>
              <button
                class="ico"
                :disabled="!acc.connected || syncingAccountId === acc.id"
                :title="acc.connected ? '立即同步该邮箱' : '请先在邮箱管理连接授权'"
                :aria-label="'同步 ' + acc.email"
                @click.stop="syncOne(acc)"
              >
                <RefreshCw :class="{ spin: syncingAccountId === acc.id }" />
              </button>
            </div>
          </div>

          <div v-if="!accounts.length && !accountsLoading" class="inbox-empty">
            <p>没有匹配的邮箱账号</p>
            <button class="link" @click="emit('go', 'account')">前往邮箱管理添加或连接</button>
          </div>
        </div>

        <div class="inbox-pager">
          <span>共 {{ accountTotal }} 个</span>
          <div class="row">
            <button
              class="ico"
              aria-label="账号上一页"
              :disabled="accountPage <= 1 || accountsLoading"
              @click="loadAccounts(accountPage - 1)"
            >
              <ChevronLeft />
            </button>
            <span>{{ accountPage }}</span>
            <button
              class="ico"
              aria-label="账号下一页"
              :disabled="accountPage * accountPageSize >= accountTotal || accountsLoading"
              @click="loadAccounts(accountPage + 1)"
            >
              <ChevronRight />
            </button>
          </div>
        </div>
      </aside>

      <!-- Middle Pane: Messages -->
      <section class="inbox-pane" aria-label="邮件列表">
        <div class="inbox-pane-head">
          <div class="inbox-pane-title">
            <span class="inbox-account-email" :title="selectedAccountEmail || '全部账号'">
              {{ selectedAccountId ? selectedAccountEmail : '全部账号邮件' }}
            </span>
            <div class="row">
              <button
                v-if="selectedAccountObj?.connected"
                class="ico"
                title="同步当前账号"
                aria-label="同步当前账号"
                :disabled="syncingAccountId === selectedAccountObj.id"
                @click="syncOne(selectedAccountObj)"
              >
                <RefreshCw :class="{ spin: syncingAccountId === selectedAccountObj.id }" />
              </button>
              <small class="muted">{{ msgTotal }} 封</small>
            </div>
          </div>
        </div>

        <div class="inbox-scroll">
          <div v-if="msgsLoading && !messages.length" class="inbox-empty">
            <LoaderCircle class="spin" />
            <span>正在读取本地缓存邮件…</span>
          </div>

          <button
            v-for="m in messages"
            :key="m.id"
            class="inbox-msg-row"
            :class="{ active: selectedMessageId === m.id }"
            @click="openMessage(m, false)"
          >
            <div class="inbox-msg-top">
              <span class="inbox-msg-from">
                <i v-if="!m.isRead" class="inbox-unread-dot" aria-label="未读"></i>
                {{ m.fromName || m.fromEmail || '未知发件人' }}
              </span>
              <span class="inbox-msg-time">{{ formatShortTime(m.receivedAt) }}</span>
            </div>
            <div class="inbox-msg-subject">{{ m.subject || '（无主题）' }}</div>
            <div v-if="m.snippet" class="inbox-msg-snippet">{{ m.snippet }}</div>
            <div class="inbox-msg-foot">
              <span v-if="!selectedAccountId" class="inbox-pill">{{ m.accountEmail }}</span>
              <span v-if="m.hasAttachments" class="inbox-pill"><Paperclip /> 附件</span>
              <span
                v-if="m.extractedCode"
                class="inbox-code-chip"
                title="点击复制验证码"
                @click="copyCode(m.extractedCode, $event)"
              >
                <Copy /> 验证码 {{ m.extractedCode }}
              </span>
            </div>
          </button>

          <div v-if="!messages.length && !msgsLoading" class="inbox-empty">
            <MailOpen />
            <p>{{ syncingAccountId ? '正在登录服务器拉取邮件…' : '暂无已同步的邮件' }}</p>
            <button
              v-if="selectedAccountObj?.connected"
              class="btn primary"
              :disabled="syncingAccountId === selectedAccountObj.id"
              @click="syncOne(selectedAccountObj)"
            >
              <RefreshCw :class="{ spin: syncingAccountId === selectedAccountObj.id }" />
              立即同步此邮箱
            </button>
            <button v-else-if="!syncState.running" class="btn primary" @click="startBatchSync">
              <RefreshCw />
              并发同步全部已连接账号
            </button>
          </div>
        </div>

        <div class="inbox-pager">
          <span>第 {{ msgPage }} 页</span>
          <div class="row">
            <button
              class="ico"
              aria-label="邮件上一页"
              :disabled="msgPage <= 1 || msgsLoading"
              @click="loadMessages(msgPage - 1)"
            >
              <ChevronLeft />
            </button>
            <button
              class="ico"
              aria-label="邮件下一页"
              :disabled="msgPage * msgPageSize >= msgTotal || msgsLoading"
              @click="loadMessages(msgPage + 1)"
            >
              <ChevronRight />
            </button>
          </div>
        </div>
      </section>

      <!-- Right Pane: Reader -->
      <article class="inbox-pane reader" aria-label="邮件正文预览">
        <div v-if="detailLoading" class="inbox-empty">
          <LoaderCircle class="spin" />
          <span>正在拉取并解密邮件正文…</span>
        </div>

        <div v-else-if="detailError" class="inbox-empty">
          <AlertCircle />
          <p class="error">{{ detailError }}</p>
          <button
            v-if="selectedMessageId"
            class="btn"
            @click="openMessage({ id: selectedMessageId }, true)"
          >
            重新拉取正文
          </button>
        </div>

        <div v-else-if="detail" class="inbox-reader-body">
          <div class="inbox-reader-head">
            <div class="inbox-reader-subject">{{ detail.subject || '（无主题）' }}</div>
            <div class="inbox-reader-meta">
              <div>
                发件人：<strong>{{ detail.fromName ? `${detail.fromName} <${detail.fromEmail}>` : detail.fromEmail }}</strong>
              </div>
              <div>收信账号：<strong>{{ detail.accountEmail }}</strong></div>
              <div v-if="detail.toText">收件人：{{ detail.toText }}</div>
              <div class="row">
                <span>时间：{{ formatShortTime(detail.receivedAt) }}</span>
                <span v-if="detail.protocol" class="inbox-pill ok">{{ protocolLabel(detail.protocol) }}</span>
              </div>
            </div>
          </div>

          <div v-if="detail.extractedCode" class="inbox-code-banner">
            <div>
              <small class="muted">自动识别验证码</small>
              <div><code>{{ detail.extractedCode }}</code></div>
            </div>
            <button class="btn primary" @click="copyCode(detail.extractedCode)">
              <Copy />
              复制验证码
            </button>
          </div>

          <div class="inbox-reader-tools">
            <div v-if="detail.bodyHtml" class="inbox-folders">
              <button
                class="inbox-folder-btn"
                :aria-pressed="viewMode === 'html'"
                @click="viewMode = 'html'"
              >
                <Code2 />
                安全 HTML
              </button>
              <button
                class="inbox-folder-btn"
                :aria-pressed="viewMode === 'text'"
                @click="viewMode = 'text'"
              >
                <FileText />
                纯文本
              </button>
            </div>
            <div class="row">
              <button class="btn" @click="copyText(detail.accountEmail, '邮箱')">
                <Copy />
                复制收信邮箱
              </button>
              <button class="btn" @click="emit('go', 'write', { Sender: detail.accountEmail })">
                <PenLine />
                用此号写信
              </button>
              <button class="btn" @click="openMessage(detail, true)">
                <RefreshCw />
                刷新正文
              </button>
            </div>
          </div>

          <EmailHTMLPreview v-if="detail.bodyHtml && viewMode === 'html'" :body="detail.bodyHtml" />
          <pre v-else class="inbox-plain-body">{{ detail.bodyText || detail.snippet || '（正文为空）' }}</pre>
        </div>

        <div v-else class="inbox-empty">
          <MailOpen />
          <p>选择一封邮件查看正文</p>
          <small>支持 Outlook REST、Microsoft Graph、IMAP XOAUTH2 与 SMTP 对应的 IMAP 协议；HTML 正文在隔离沙箱中安全渲染，正文缓存经 Windows DPAPI 加密。</small>
        </div>
      </article>
    </div>
  </section>
</template>
