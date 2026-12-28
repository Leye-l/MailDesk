<script setup>
import { ref, computed } from 'vue'
import {
  Trash2,
  Search,
  SearchX,
  X,
  History,
  FileText,
  FilePenLine,
  PenLine,
  Plus,
  ChevronRight,
  Paperclip,
  MailCheck,
  ChevronDown,
  Mail,
} from '@lucide/vue'
import { api, notify, localDate, useList, desk, revision } from './api'
import { textOf } from './mailFormat'
import Starters from './Starters.vue'
import Modal from './Modal.vue'
import Pager from './Pager.vue'
import Templates from './Templates.vue'
const props = defineProps({ kind: String, params: Object })
const emit = defineEmits(['go'])
const { state, query, sender, status, loading, issue, load, search, reset } = useList(
  props.kind,
  props.params.query || '',
  props.params.sender || '',
)
const kind = props.kind
const label = { draft: '草稿', template: '模板', log: '发送记录' }[kind]
const item = ref(null),
  mode = ref(''),
  busy = ref(false),
  problem = ref('')
const statusNames = {
  accepted: '已接受',
  unknown: '待核对',
  reported: '已核对',
  rejected: '未接受',
  unauthorized: '未获授权',
  throttled: '已限流',
}
const filtered = computed(() => !!(sender.value || query.value || status.value))
const outcome = (i) => state.value.outcomes[i.ID] || { state: 'unknown' }
const selectedResult = computed(() => item.value && outcome(item.value))
const smtpResult = computed(() => selectedResult.value?.transport === 'smtp')
async function updateReport(undo) {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    await api(undo ? 'undoReport' : 'reportSent', {
      Item: revision(item.value),
      ReportedAt: selectedResult.value.reportedAt || '',
    })
    mode.value = ''
    notify(undo ? '已撤销登记，恢复为待核对' : '已在本机登记，原始提交结果已保留')
    await load(state.value.page)
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
async function openDraft() {
  if (busy.value) return
  busy.value = true
  try {
    const result = await api('linkedDraft', { Item: revision(item.value) })
    if (result.revised) notify('草稿在提交后有新修改，已打开最新版本。')
    emit('go', 'write', result.item)
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
function select(i, m) {
  item.value = i
  mode.value = m
  problem.value = ''
}
function use(i) {
  emit('go', 'write', { Subject: i.Subject, Body: i.Body, Format: i.Format })
}
function open(i) {
  if (kind === 'log') select(i, 'detail')
  else emit('go', 'write', i)
}
async function remove() {
  if (busy.value) return
  busy.value = true
  try {
    await api('delete', { Item: { ...revision(item.value), Kind: kind } })
    mode.value = ''
    notify('已删除这条' + label)
    await load(state.value.page)
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
function clearQuery() {
  query.value = ''
  load()
}
function clearSender() {
  sender.value = ''
  load()
}
</script>
<template>
  <Templates v-if="kind === 'template'" :params="params" @go="(...args) => emit('go', ...args)" />
  <template v-else>
    <div v-if="desk.counts[kind] || filtered || kind === 'template'" class="account-tools">
      <div :class="kind === 'log' ? 'fields' : 'library-find'">
        <div class="find">
          <Search />
          <input
            :aria-label="'搜索' + label"
            :placeholder="kind === 'template' ? '搜索模板名称或主题' : '搜索发件人、收件人或主题'"
            v-model="query"
            @input="search"
            maxlength="512"
          />
          <button class="ico" v-if="query" aria-label="清空搜索" @click="clearQuery">
            <X />
          </button>
        </div>
        <div class="dropdown" v-if="kind === 'log'">
          <select v-model="status" @change="load()" aria-label="筛选发送状态">
            <option value="">全部状态</option>
            <option v-for="(text, code) in statusNames" :key="code" :value="code">{{ text }}</option>
          </select>
          <ChevronDown />
        </div>
      </div>
      <button
        class="btn primary"
        v-if="kind === 'template'"
        @click="emit('go', 'write', { Kind: 'template' })"
      >
        <Plus />
        新建模板
      </button>
      <button class="btn" v-else-if="kind === 'log'" @click="load(state.page)">刷新记录</button>
    </div>
    <div class="sender-filter" v-if="sender">
      <button class="chip" @click="clearSender" aria-label="清除发件人筛选">
        <Mail />
        <span :title="sender">发件人：{{ sender }}</span>
        <X />
      </button>
    </div>
    <div v-if="issue" class="error" role="alert">
      {{ issue }}
      <button class="link" @click="load()">重试</button>
    </div>
    <div v-else-if="state.items.length" class="panel table" :aria-busy="loading">
      <article v-for="i in state.items" :key="i.ID" class="mail-row">
        <span class="mail-type">
          <component :is="kind === 'template' ? FileText : kind === 'log' ? History : FilePenLine" />
        </span>
        <button class="plain text-name" @click="open(i)">
          <strong>{{ kind === 'template' ? i.Label : i.Subject || '（无主题）' }}</strong>
          <small v-if="kind === 'draft'">
            {{ i.Recipient ? '收件人：' + i.Recipient : '还未填写收件人'
            }}{{ i.Sender ? ' · 来自 ' + i.Sender : '' }}
          </small>
          <small v-else-if="kind === 'template'">{{ i.Subject || textOf(i).slice(0, 100) }}</small>
          <small v-else>{{ i.Sender }} → {{ i.Recipient }}</small>
          <small class="only-narrow">{{ localDate(i.Updated, true) }}</small>
        </button>
        <small class="file-count" v-if="state.fileCounts[i.ID]">
          <Paperclip />
          {{ state.fileCounts[i.ID] }}
        </small>
        <span
          v-if="kind === 'log'"
          class="badge"
          :class="{ accepted: outcome(i).state === 'accepted', reported: outcome(i).state === 'reported' }"
        >
          {{ statusNames[outcome(i).state] }}
        </span>
        <small class="hide-narrow">{{ localDate(i.Updated, true) }}</small>
        <button v-if="kind === 'template'" class="link" @click="use(i)" :aria-label="'使用模板 ' + i.Label">
          使用
        </button>
        <button
          class="ico"
          @click="open(i)"
          :aria-label="(kind === 'log' ? '查看详情 ' : '编辑 ') + (i.Label || i.Subject || label)"
          :title="kind === 'log' ? '查看详情' : '编辑'"
        >
          <ChevronRight v-if="kind === 'log'" />
          <PenLine v-else />
        </button>
        <button
          class="ico"
          :aria-label="'删除' + label + ' ' + (i.Subject || i.Label || i.ID)"
          @click="select(i, 'remove')"
          title="删除"
        >
          <Trash2 />
        </button>
      </article>
      <Pager :state="state" :loading="loading" @load="load" />
    </div>
    <div class="empty panel" v-else-if="!loading">
      <component
        :is="filtered ? SearchX : kind === 'draft' ? FilePenLine : kind === 'log' ? History : FileText"
      />
      <h3>{{ filtered ? '没有匹配的记录' : '还没有' + (kind === 'template' ? '自定义模板' : label) }}</h3>
      <p v-if="!filtered">
        {{
          kind === 'draft'
            ? desk.prefs.Autosave
              ? '写信时，草稿会自动保存在这里。'
              : '在写信页点击「保存草稿」，稍后可以继续编辑。'
            : kind === 'log'
              ? '提交后的结果会记录在这里，不包含邮件正文。'
              : '创建自己的模板，或直接使用下方的常用模板。'
        }}
      </p>
      <button class="link" v-if="filtered" @click="reset">清除筛选</button>
      <button v-else-if="kind !== 'template'" class="btn primary" @click="emit('go', 'write')">
        <PenLine />
        写一封邮件
      </button>
      <button class="btn" v-if="sender" @click="emit('go', 'write', { Sender: sender })">
        <PenLine />
        用此邮箱写信
      </button>
    </div>
    <Starters v-if="kind === 'template'" @go="(...args) => emit('go', ...args)" />
    <p v-if="kind === 'log' && state.items.length" class="privacy">
      <MailCheck />
      已接受仅表示发件服务器接收了提交请求，不代表收件人已收到邮件。
    </p>
    <Modal v-if="mode === 'remove'" :title="'删除这条' + label + '？'" :locked="busy" @close="mode = ''">
      <h3 class="wrap">{{ (kind === 'template' ? item.Label : item.Subject) || '（无主题）' }}</h3>
      <p>
        {{
          kind === 'log'
            ? '仅移除本机记录，不会撤回邮件。'
            : kind === 'draft'
              ? '正文与草稿附件将同时删除。此操作无法撤销。'
              : '删除后将无法再使用该模板。'
        }}
      </p>
      <p
        v-if="
          kind === 'log' && ['unknown', 'reported'].includes(selectedResult.state) && selectedResult.draftID
        "
        class="warning"
      >
        {{
          smtpResult ? '请先核对收件结果或 SMTP 服务商记录。' : '请先核对微软邮箱的「已发送」。'
        }}删除后，关联草稿将不再提醒你核对这次提交。
      </p>
      <p v-if="problem" role="alert" class="error">{{ problem }}</p>
      <template #foot>
        <button class="btn" @click="mode = ''">取消</button>
        <button class="btn danger" @click="remove" :disabled="busy">确认删除</button>
      </template>
    </Modal>
    <Modal
      v-else-if="mode === 'report'"
      :title="smtpResult ? '已核对这次 SMTP 提交结果？' : '已在「已发送」中找到这封邮件？'"
      :locked="busy"
      @close="select(item, 'detail')"
    >
      <h3 class="wrap">{{ item.Subject }}</h3>
      <dl>
        <dt>发件人</dt>
        <dd>{{ item.Sender }}</dd>
        <dt>收件人</dt>
        <dd>{{ item.Recipient }}</dd>
        <dt>提交时间</dt>
        <dd>{{ new Date(item.Updated).toLocaleString('zh-CN') }}</dd>
      </dl>
      <p>
        {{
          smtpResult
            ? '请通过收件结果或服务商记录核对地址、主题和时间。SMTP 不一定保存到已发送。'
            : '请核对微软邮箱里的收发地址、主题和时间。'
        }}登记只更新本机记录，不会发送或删除邮件，也不代表最终送达。
      </p>
      <p v-if="problem" role="alert" class="error">{{ problem }}</p>
      <template #foot>
        <button class="btn" :disabled="busy" autofocus @click="select(item, 'detail')">取消</button>
        <button class="btn primary" :disabled="busy" @click="updateReport(false)">确认登记</button>
      </template>
    </Modal>
    <Modal v-else-if="mode === 'detail'" title="提交详情" :locked="busy" @close="mode = ''">
      <h3 class="wrap">{{ item.Subject }}</h3>
      <dl>
        <dt>发件人</dt>
        <dd>{{ item.Sender }}</dd>
        <dt>收件人</dt>
        <dd>{{ item.Recipient }}</dd>
        <dt>时间</dt>
        <dd>{{ new Date(item.Updated).toLocaleString('zh-CN') }}</dd>
      </dl>
      <p :class="selectedResult.state === 'accepted' ? 'notice' : 'warning'">{{ item.Label }}</p>
      <p v-if="selectedResult.transport === 'smtp'" class="notice">
        发送通道：SMTP。部分服务商不会自动将邮件保存到「已发送」；请结合收件结果、退信或服务商记录核对，结果不明时不要直接重发。
      </p>
      <template v-if="selectedResult.state === 'unknown'">
        <p>
          {{
            smtpResult
              ? '请先核对收件结果、退信或 SMTP 服务商记录。确认这次提交已被处理后，可以在本机登记。'
              : '请先在微软邮箱中核对「已发送」。如果找到了这封邮件，可以在本机登记，避免重复发送。'
          }}
        </p>
        <button class="link report-link" :disabled="busy" @click="select(item, 'report')">
          <MailCheck />
          {{ smtpResult ? '登记已核对' : '登记已发送' }}
        </button>
      </template>
      <template v-else-if="selectedResult.state === 'reported'">
        <p class="notice">
          人工核对 · {{ localDate(selectedResult.reportedAt, true) }}
          <br />
          {{
            smtpResult
              ? '你已登记人工核对这次 SMTP 提交。这不是服务端的送达凭证。'
              : '你已登记在「已发送」中找到这封邮件。这不是送达凭证。'
          }}
        </p>
        <button class="link report-link" :disabled="busy" @click="updateReport(true)">撤销登记</button>
      </template>
      <p v-else-if="selectedResult.state === 'accepted'">
        已接受不代表已送达。{{
          smtpResult ? '请核对收件箱、退信或服务商记录。' : '可在发件邮箱中查看「已发送」和退信。'
        }}
      </p>
      <p v-if="selectedResult.revised">关联草稿在提交后有新修改。打开后将显示最新版本。</p>
      <p v-if="problem" role="alert" class="error">{{ problem }}</p>
      <template #foot>
        <button class="btn" :disabled="busy" @click="mode = ''">关闭</button>
        <button class="btn primary" :disabled="busy" v-if="selectedResult.draftID" @click="openDraft">
          打开关联草稿
        </button>
        <button
          class="btn"
          v-else-if="selectedResult.state !== 'accepted'"
          @click="emit('go', 'draft', { query: item.Subject })"
        >
          按主题查找草稿
        </button>
      </template>
    </Modal>
  </template>
</template>
