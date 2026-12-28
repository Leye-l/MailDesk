<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import {
  Plus,
  Upload,
  Star,
  MoreHorizontal,
  Search,
  FolderInput,
  FolderPen,
  Trash2,
  PenLine,
  ShieldCheck,
  KeyRound,
  RefreshCw,
  SearchX,
  X,
  ChevronDown,
  Mail,
  Inbox,
  LoaderCircle,
  HardDrive,
  CircleAlert,
} from '@lucide/vue'
import { api, desk, notify, useList, localDate, same, revision } from './api'
import MailboxDialog from './MailboxDialog.vue'
import GroupDialog from './GroupDialog.vue'
import Pager from './Pager.vue'
import Starters from './Starters.vue'
import SMTPAccount from './SMTPAccount.vue'
import AccountCredential from './AccountCredential.vue'
import AccountRefresh from './AccountRefresh.vue'
import AccountRecover from './AccountRecover.vue'
import {
  accountConnectionLabel,
  accountStorageLabel,
  accountPageSummary,
  accountSelection,
  formatAccountCount,
  loginNeedsAction,
  retentionLabel,
} from './credentialState'
import './account-management.css'
const props = defineProps({ params: Object })
const emit = defineEmits(['go'])
const { state, loading, issue, query, group, status, load, reset } = useList('account', props.params?.query)
const select = ref([]),
  modal = ref(props.params?.modal || ''),
  chosen = ref([]),
  busy = ref(false),
  recoverMeta = ref({ running: false, reauthRemaining: 0, availableTotal: 0 })
async function loadRecoverMeta() {
  try {
    const res = await api('authRecoverStatus')
    if (res) {
      recoverMeta.value = {
        running: !!res.running,
        reauthRemaining: Number(res.reauthRemaining) || 0,
        availableTotal: Number(res.availableTotal) || 0,
      }
    }
  } catch {
    // Non-blocking background summary check.
  }
}
onMounted(() => {
  loadRecoverMeta()
})
const filtered = computed(() => query.value.trim() || group.value || status.value)
const pageSummary = computed(() =>
  accountPageSummary(state.value.items, state.value.sessions, state.value.checks),
)
const selection = computed(() => accountSelection(state.value.items, select.value))
const actionsLocked = computed(() => loading.value || busy.value)
const groupLabel = computed(() => (group.value === '/' ? '未分组' : group.value.slice(1)))
watch([query, group, status, state], () => (select.value = []))
function groupChanged(target) {
  modal.value = ''
  group.value = target ? ':' + target : '/'
  load()
}
const all = computed(() => selection.value.all)
function toggleAll() {
  if (actionsLocked.value) return
  select.value = all.value ? [] : state.value.items.map((i) => i.ID)
}
function open(m, i = null) {
  if (actionsLocked.value) return
  chosen.value = i
    ? [i]
    : ['move', 'remove', 'refreshTokens'].includes(m)
      ? state.value.items.filter((r) => select.value.includes(r.ID))
      : []
  modal.value = m
}
async function setDefault(i) {
  if (actionsLocked.value) return
  busy.value = true
  try {
    const was = same(i.Sender, desk.defaultSender)
    await api('default', { Rows: was ? [] : [revision(i)], Item: revision(i) })
    desk.defaultSender = was ? '' : i.Sender
    state.value.defaultSender = desk.defaultSender
    notify(was ? '已取消默认邮箱' : '默认发件人已更新')
  } catch (e) {
    notify(e.message, 'error')
    await load(state.value.page)
  } finally {
    busy.value = false
  }
}
function onChanged() {
  const kind = modal.value
  modal.value = ''
  if (kind === 'one' || kind === 'many') {
    reset()
  } else load(state.value.page)
  loadRecoverMeta()
}
function onRecovered() {
  modal.value = ''
  load(state.value.page)
  loadRecoverMeta()
}
function closeRecover() {
  modal.value = ''
  loadRecoverMeta()
}
function clearQuery() {
  query.value = ''
  load()
}
function searchAccounts() {
  // Local search starts a new request immediately. A delayed search would leave
  // the previous rows actionable between input and the debounce callback.
  load()
}
function clearFilter(key) {
  if (key === 'query') query.value = ''
  else if (key === 'group') group.value = ''
  else status.value = ''
  load()
}
</script>
<template>
  <section class="account-workspace" aria-label="发件邮箱管理">
    <div v-if="issue" class="error between" role="alert">
      {{ issue }}
      <button @click="load()" class="link">重试</button>
    </div>
    <template v-else-if="!loading && !desk.counts.account && !filtered">
      <div class="account-onboarding panel">
        <span class="account-onboarding-icon"><Mail /></span>
        <div class="intro">
          <h2>添加第一个邮箱</h2>
          <p>
            管理你的 QQ、Gmail、163、126、Outlook 或 Microsoft 365 邮箱。
            <br class="desktop-break" />
            微软邮箱使用官方授权，其他邮箱连接 SMTP。
          </p>
          <div class="row">
            <button class="btn primary" @click="open('one')">
              <Plus />
              添加邮箱
            </button>
            <button class="btn" @click="open('many')">
              <Upload />
              导入地址
            </button>
            <button class="btn" @click="open('smtp')">
              <Mail />
              添加 SMTP
            </button>
            <button class="btn" @click="open('credentials')">
              <KeyRound />
              多账号导入
            </button>
          </div>
        </div>
      </div>
      <Starters more @go="(...args) => emit('go', ...args)" />
      <p class="privacy">
        <ShieldCheck />
        邮箱、草稿和模板保存在本机，不会自动发送邮件。
      </p>
    </template>
    <template v-else>
      <dl class="account-overview" aria-label="邮箱列表概览" :aria-busy="loading">
        <div>
          <dt>{{ filtered ? '符合筛选' : '全部邮箱' }}</dt>
          <dd>{{ loading ? '—' : formatAccountCount(state.total) }}</dd>
          <small>{{ filtered ? '按当前条件匹配' : '当前工作区账号数' }}</small>
        </div>
        <div>
          <dt>当前页</dt>
          <dd>{{ loading ? '—' : formatAccountCount(pageSummary.visible) }}</dd>
          <small>当前页展示的邮箱</small>
        </div>
        <div>
          <dt>
            <HardDrive />
            本页已保存
          </dt>
          <dd>{{ loading ? '—' : formatAccountCount(pageSummary.stored) }}</dd>
          <small>加密保留登录的邮箱</small>
        </div>
        <div>
          <dt>
            <CircleAlert />
            本页需处理
          </dt>
          <dd>{{ loading ? '—' : formatAccountCount(pageSummary.attention) }}</dd>
          <small>待连接或需重新授权</small>
        </div>
      </dl>
      <div class="account-tools">
        <div class="fields account-filters">
          <label class="account-filter account-search-filter">
            <span>搜索邮箱</span>
            <div class="find">
              <Search />
              <input
                v-model="query"
                @input="searchAccounts"
                aria-label="搜索邮箱或分组"
                placeholder="搜索邮箱或分组"
                maxlength="128"
              />
              <button v-if="query" aria-label="清空搜索" class="ico" @click="clearQuery">
                <X />
              </button>
            </div>
          </label>
          <label class="account-filter">
            <span>邮箱分组</span>
            <div class="dropdown">
              <select v-model="group" @change="load()" aria-label="筛选分组">
                <option value="">全部分组</option>
                <option value="/">未分组</option>
                <option v-for="g in desk.groups" :key="g" :value="':' + g">{{ g }}</option>
              </select>
              <ChevronDown />
            </div>
          </label>
          <label class="account-filter">
            <span>登录核对记录</span>
            <div class="dropdown">
              <select v-model="status" @change="load()" aria-label="筛选登录核对状态">
                <option value="">核对状态</option>
                <option value="verified">已核对</option>
                <option value="unchecked">未核对</option>
              </select>
              <ChevronDown />
            </div>
          </label>
        </div>
        <div class="row">
          <button class="btn" :disabled="actionsLocked" @click="open('smtp')">
            <Mail />
            单个 SMTP
          </button>
          <button class="btn" :disabled="actionsLocked" @click="open('one')">
            <Plus />
            单个邮箱
          </button>
          <button class="btn" :disabled="actionsLocked" @click="open('many')">
            <Upload />
            仅导地址
          </button>
          <button class="btn" :disabled="actionsLocked" @click="open('recover')">
            <RefreshCw :class="{ spin: recoverMeta.running }" />
            {{ recoverMeta.running ? '正在恢复授权…' : '恢复授权' }}
          </button>
          <button class="btn primary" :disabled="actionsLocked" @click="open('credentials')">
            <KeyRound />
            批量导入账号
          </button>
        </div>
      </div>
      <div
        v-if="recoverMeta.reauthRemaining > 0 || recoverMeta.running"
        class="account-recover-banner"
        role="status"
      >
        <div class="account-recover-banner-text">
          <CircleAlert />
          <span>
            当前工作区有 <strong>{{ formatAccountCount(recoverMeta.reauthRemaining) }}</strong> 个邮箱处于「需要重新授权」（可用
            <strong>{{ formatAccountCount(recoverMeta.availableTotal) }}</strong> 个）；可用本机保存的刷新令牌一键并发复检恢复。
          </span>
        </div>
        <button class="btn primary" type="button" :disabled="actionsLocked" @click="open('recover')">
          <RefreshCw :class="{ spin: recoverMeta.running }" />
          {{ recoverMeta.running ? '查看恢复进度' : '一键恢复授权' }}
        </button>
      </div>
      <div v-if="filtered" class="account-active-filters" aria-label="当前邮箱筛选条件">
        <span>当前条件</span>
        <button
          v-if="query.trim()"
          class="account-filter-chip"
          aria-label="清除邮箱关键字条件"
          @click="clearFilter('query')"
        >
          <span>关键字：{{ query.trim() }}</span>
          <X />
        </button>
        <button
          v-if="group"
          class="account-filter-chip"
          aria-label="清除邮箱分组条件"
          @click="clearFilter('group')"
        >
          <span>分组：{{ groupLabel }}</span>
          <X />
        </button>
        <button
          v-if="status"
          class="account-filter-chip"
          aria-label="清除邮箱核对条件"
          @click="clearFilter('status')"
        >
          <span>{{ status === 'verified' ? '已核对' : '未核对' }}</span>
          <X />
        </button>
        <button class="link" @click="reset">清除全部条件</button>
      </div>
      <div class="group-info" v-if="group.startsWith(':') && !query.trim() && !status && !select.length">
        <span>当前分组：{{ group.slice(1) }}</span>
        <button class="link" :disabled="actionsLocked || !state.total" @click="modal = 'group'">
          <FolderPen />
          管理分组
        </button>
      </div>
      <div class="panel table account-list" :aria-busy="loading">
        <div class="batch" v-if="select.length">
          <label class="check">
            <input
              type="checkbox"
              :checked="all"
              :indeterminate="selection.partial"
              :disabled="actionsLocked"
              @change="toggleAll"
              aria-label="全选当前页"
            />
          </label>
          <span>
            已选 {{ selection.count }} 项
            <small class="account-selection-scope">仅当前页</small>
          </span>
          <div class="batch-account-actions">
            <button class="link" :disabled="actionsLocked" @click="open('move')">
              <FolderInput />
              分组
            </button>
            <button class="link" :disabled="actionsLocked" @click="open('refreshTokens')">
              <RefreshCw />
              刷新令牌
            </button>
            <button class="link bad" :disabled="actionsLocked" @click="open('remove')">
              <Trash2 />
              移除
            </button>
          </div>
          <button class="ico" aria-label="取消选择" @click="select = []"><X /></button>
        </div>
        <div v-else class="account-row labels">
          <label class="check">
            <input
              type="checkbox"
              aria-label="全选当前页"
              :disabled="actionsLocked || !state.items.length"
              :indeterminate="selection.partial"
              @change="toggleAll"
              :checked="all"
            />
          </label>
          <span>发件邮箱与授权</span>
          <span class="hide-narrow">分组</span>
          <span class="hide-narrow">上次核对登录</span>
          <button
            class="ico refresh"
            aria-label="刷新邮箱列表"
            title="刷新列表"
            @click="load(state.page)"
            :disabled="actionsLocked"
          >
            <RefreshCw :class="{ spin: loading }" />
          </button>
        </div>
        <div v-if="loading" class="account-list-loading" role="status">
          <LoaderCircle class="spin" />
          正在读取邮箱列表，暂不可操作旧数据…
        </div>
        <article
          v-for="i in state.items"
          :key="i.ID"
          class="account-row"
          :class="{ selected: select.includes(i.ID) }"
        >
          <label class="check">
            <input
              type="checkbox"
              v-model="select"
              :value="i.ID"
              :disabled="actionsLocked"
              :aria-label="'选择 ' + i.Sender"
            />
          </label>
          <div class="mailbox-name">
            <span class="avatar" :data-hue="i.ID % 4" aria-hidden="true">
              {{ Array.from(i.Sender || '?')[0].toUpperCase() }}
            </span>
            <button
              class="plain text-name"
              :disabled="actionsLocked"
              @click="open('detail', i)"
              :title="i.Sender"
            >
              <strong>{{ i.Sender }}</strong>
              <small
                class="account-token-status"
                :class="{ stale: loginNeedsAction(state.sessions?.[i.ID]) }"
              >
                <span
                  class="account-connection-badge"
                  :data-tone="
                    loginNeedsAction(state.sessions?.[i.ID])
                      ? 'attention'
                      : !state.sessions?.[i.ID] || state.sessions[i.ID].state === 'none'
                        ? 'none'
                        : 'connected'
                  "
                >
                  {{ accountConnectionLabel(state.sessions?.[i.ID]) }}
                </span>
                <span class="account-retention-label" :title="retentionLabel(state.sessions?.[i.ID])">
                  {{ accountStorageLabel(state.sessions?.[i.ID]) }}
                </span>
              </small>
              <small class="only-narrow">
                {{ same(i.Sender, desk.defaultSender) ? '默认 · ' : '' }}{{ i.Label || '未分组' }} ·
                {{ state.checks[i.ID] ? '核对 ' + localDate(state.checks[i.ID], true) : '未核对登录' }}
              </small>
            </button>
            <button
              class="ico star"
              :class="{ on: same(i.Sender, desk.defaultSender) }"
              :title="same(i.Sender, desk.defaultSender) ? '取消默认邮箱' : '设为默认邮箱'"
              :aria-label="
                (same(i.Sender, desk.defaultSender) ? '取消默认邮箱 ' : '设为默认邮箱 ') + i.Sender
              "
              @click="setDefault(i)"
              :disabled="actionsLocked"
            >
              <Star :fill="same(i.Sender, desk.defaultSender) ? 'currentColor' : 'none'" />
            </button>
          </div>
          <span class="hide-narrow plain-group" :title="i.Label">{{ i.Label || '未分组' }}</span>
          <span class="hide-narrow check-date">
            {{ state.checks[i.ID] ? localDate(state.checks[i.ID], true) : '未核对' }}
            <small>{{ state.checks[i.ID] ? '历史核对时间' : '尚无本机核对记录' }}</small>
          </span>
          <div class="row actions">
            <button
              v-if="state.sessions?.[i.ID] && state.sessions[i.ID].state !== 'none'"
              class="link"
              @click="emit('go', 'inbox', { AccountID: i.ID, Email: i.Sender })"
              :aria-label="'查看 ' + i.Sender + ' 收信箱'"
              title="直接打开收信箱拉取邮件"
              :disabled="actionsLocked"
            >
              <Inbox />
              <span>收信</span>
            </button>
            <button
              class="link"
              @click="emit('go', 'write', { Sender: i.Sender })"
              :aria-label="'用 ' + i.Sender + ' 写信'"
              :disabled="actionsLocked"
            >
              <PenLine />
              <span>写信</span>
            </button>
            <button
              class="ico account-token-button"
              :aria-label="'管理授权 ' + i.Sender"
              title="查看与更新邮箱授权"
              @click="open('credential', i)"
              :disabled="actionsLocked"
            >
              <KeyRound />
            </button>
            <button
              class="ico"
              :disabled="actionsLocked"
              :aria-label="'管理 ' + i.Sender"
              title="管理邮箱"
              @click="open('detail', i)"
            >
              <MoreHorizontal />
            </button>
          </div>
        </article>
        <div class="empty" v-if="!loading && !state.items.length">
          <SearchX />
          <h3>没有匹配的邮箱</h3>
          <p>试试其他邮箱、分组或登录核对条件。</p>
          <button class="link" @click="reset">清除筛选</button>
        </div>
        <Pager :state="state" :loading="loading" @load="load" />
      </div>
      <p class="privacy">
        <ShieldCheck />
        星标邮箱用于新邮件的默认发件人。SMTP 授权码可选择加密保存，发送前仍需确认。
      </p>
    </template>
  </section>
  <GroupDialog
    v-if="modal === 'group'"
    :source="group.slice(1)"
    @changed="groupChanged"
    @close="modal = ''"
  />
  <MailboxDialog
    v-if="modal && !['group', 'smtp', 'credential', 'refreshTokens', 'recover'].includes(modal)"
    :kind="modal"
    :rows="chosen"
    :checked="state.checks[chosen[0]?.ID]"
    :signed="!!state.signatures[chosen[0]?.ID]"
    :session="state.sessions?.[chosen[0]?.ID]"
    :group="group.slice(1)"
    @changed="onChanged"
    @credential="open('credential', chosen[0])"
    @close="modal = ''"
    @go="(...args) => emit('go', ...args)"
  />
  <AccountCredential
    v-if="modal === 'credential'"
    :account="chosen[0]"
    @changed="onChanged"
    @close="modal = ''"
  />
  <AccountRefresh v-if="modal === 'refreshTokens'" :rows="chosen" @changed="onChanged" @close="modal = ''" />
  <AccountRecover
    v-if="modal === 'recover'"
    :group="group.startsWith(':') ? group.slice(1) : ''"
    @changed="onRecovered"
    @close="closeRecover"
  />
  <SMTPAccount v-if="modal === 'smtp'" :account="chosen[0]" @connected="onChanged" @close="modal = ''" />
</template>
