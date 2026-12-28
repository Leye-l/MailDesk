<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  Users,
  Plus,
  Upload,
  Search,
  X,
  PenLine,
  Trash2,
  RefreshCw,
  LoaderCircle,
  ArrowUpRight,
  MailCheck,
  History,
  ChevronLeft,
  ChevronRight,
  SlidersHorizontal,
} from '@lucide/vue'
import { api, localDate, notify } from './api'
import Modal from './Modal.vue'
import SelectMenu from './SelectMenu.vue'
import { namedMenuOptions, sourceGroupMenuOptions } from './dropdownOptions'
import Pager from './Pager.vue'
import { createRequestGate } from './requestGate'
import { mailProviders, mailboxSuffixes, providerLabel } from './mailProviders'
import { customerListScope, pageSelection, retainVisibleSelection } from './listWorkspace'
import {
  customerQQProfile,
  customerDisplayName,
  customerDeleteRows,
  customerAttemptCount,
} from './customerQQ'
import {
  customerDeliveryFilters,
  customerDeliveryStates,
  deliveryStats,
  deliveryBadge,
  deliveryBreakdown,
} from './customerDelivery'
import './customers.css'
import {
  sourceQQGroups,
  sourceQQGroupName,
  sourceQQGroupLabel,
  customerSourceQQGroups,
  validSourceQQGroupID,
} from './sourceQQGroups'

const emit = defineEmits(['go'])
const data = ref({ items: [], total: 0, page: 1, groups: [], sourceQQGroups: [] })
const query = ref(''),
  group = ref(''),
  sourceQQGroupID = ref(''),
  provider = ref(''),
  deliveryStatus = ref(''),
  loading = ref(false),
  issue = ref('')
const mode = ref(''),
  busy = ref(false),
  problem = ref(''),
  selectedIDs = ref([])
const current = ref(null),
  email = ref(''),
  name = ref(''),
  customerGroup = ref('')
const text = ref(''),
  format = ref('txt'),
  suffix = ref(''),
  customSuffix = ref(''),
  fileName = ref(''),
  fileInput = ref()
const preview = ref(null),
  importRequest = ref(null)
const history = ref(null),
  historyLoading = ref(false)
const filtersExpanded = ref(false),
  hasLoaded = ref(false)
const confirmDiscard = ref(false),
  initialForm = ref('')
function formSnapshot() {
  return JSON.stringify(
    mode.value === 'edit'
      ? [email.value, name.value, customerGroup.value]
      : [text.value, format.value, suffix.value, customSuffix.value, customerGroup.value, fileName.value],
  )
}
const unsavedForm = computed(
  () => ['edit', 'import', 'import-review'].includes(mode.value) && initialForm.value !== formSnapshot(),
)
function guardUnload(event) {
  if (!unsavedForm.value) return
  event.preventDefault()
  event.returnValue = ''
}
const historySummary = computed(() => ({ delivery: history.value?.delivery || current.value?.delivery }))
const currentQQ = computed(() => customerQQProfile(current.value))
const filtered = computed(
  () =>
    !!(query.value.trim() || group.value || sourceQQGroupID.value || provider.value || deliveryStatus.value),
)
const listLocked = computed(() => loading.value || !!issue.value)
const historyPages = computed(() =>
  Math.max(1, Math.ceil((history.value?.total || 0) / (history.value?.pageSize || 20))),
)
const selectedRows = computed(() => data.value.items.filter((row) => selectedIDs.value.includes(row.id)))
const customerRows = computed(() =>
  data.value.items.map((row) => ({
    ...row,
    qqView: customerQQProfile(row),
    sourceGroups: customerSourceQQGroups(row),
  })),
)
const selection = computed(() => pageSelection(selectedIDs.value, data.value.items))
const all = computed(() => selection.value.all)
const sourceGroups = computed(() => sourceQQGroups(data.value.sourceQQGroups))
const selectedSourceGroup = computed(() =>
  sourceGroups.value.find((group) => group.id === sourceQQGroupID.value),
)
const currentSourceGroups = computed(() => customerSourceQQGroups(current.value))
const customerGroupOptions = computed(() => namedMenuOptions(data.value.groups, '全部分组'))
const sourceGroupOptions = computed(() =>
  sourceGroupMenuOptions(sourceGroups.value, sourceQQGroupID.value, true),
)
const providerOptions = [{ value: '', label: '全部邮箱类型' }, ...mailProviders]

const filterCount = computed(
  () => [group.value, sourceQQGroupID.value, provider.value, deliveryStatus.value].filter(Boolean).length,
)
const filterChips = computed(() => [
  ...(query.value.trim() ? [{ key: 'query', label: `搜索：${query.value.trim()}` }] : []),
  ...(group.value ? [{ key: 'group', label: `分组：${group.value}` }] : []),
  ...(sourceQQGroupID.value
    ? [
        {
          key: 'sourceQQGroupID',
          label: `来源QQ群：${sourceQQGroupName(selectedSourceGroup.value || { id: sourceQQGroupID.value })}（${sourceQQGroupID.value}）`,
        },
      ]
    : []),
  ...(provider.value ? [{ key: 'provider', label: providerLabel(provider.value) }] : []),
  ...(deliveryStatus.value
    ? [
        {
          key: 'deliveryStatus',
          label:
            customerDeliveryFilters.find((item) => item.value === deliveryStatus.value)?.label ||
            deliveryStatus.value,
        },
      ]
    : []),
])
const appliedSuffix = computed(() => (suffix.value === 'custom' ? customSuffix.value.trim() : suffix.value))
const listRequests = createRequestGate(),
  historyRequests = createRequestGate()
let delay,
  displayedScope = ''

async function load(page = 1) {
  clearTimeout(delay)
  const request = listRequests.start()
  loading.value = true
  issue.value = ''
  const scope = {
    query: query.value,
    group: group.value,
    sourceQQGroupID: sourceQQGroupID.value,
    provider: provider.value,
    deliveryStatus: deliveryStatus.value,
    page,
  }
  if (customerListScope(scope) !== displayedScope) selectedIDs.value = []
  try {
    const result = await api(
      'customersList',
      {
        Customers: {
          Query: query.value.trim(),
          Group: group.value,
          SourceQQGroupID: sourceQQGroupID.value,
          Provider: provider.value,
          DeliveryStatus: deliveryStatus.value,
          Page: page,
        },
      },
      request.signal,
    )
    if (listRequests.isCurrent(request)) {
      selectedIDs.value = retainVisibleSelection(selectedIDs.value, result.items)
      data.value = result
      displayedScope = customerListScope({ ...scope, page: result.page })
      hasLoaded.value = true
    }
  } catch (error) {
    if (error.name !== 'AbortError' && listRequests.isCurrent(request)) issue.value = error.message
  } finally {
    if (listRequests.isCurrent(request)) loading.value = false
  }
}
function search() {
  clearTimeout(delay)
  listRequests.cancel()
  loading.value = true
  selectedIDs.value = []
  delay = setTimeout(() => load(), 200)
}
function clearSearch() {
  query.value = ''
  load()
}
function reset() {
  query.value = ''
  group.value = ''
  sourceQQGroupID.value = ''
  provider.value = ''
  deliveryStatus.value = ''
  load()
}
function removeFilter(key) {
  if (key === 'query') query.value = ''
  if (key === 'group') group.value = ''
  if (key === 'sourceQQGroupID') sourceQQGroupID.value = ''
  if (key === 'provider') provider.value = ''
  if (key === 'deliveryStatus') deliveryStatus.value = ''
  load()
}
function toggleAll() {
  if (listLocked.value) return
  selectedIDs.value = all.value ? [] : data.value.items.map((row) => row.id)
}
function open(next, row = null) {
  if (row && listLocked.value) return
  historyRequests.cancel()
  history.value = null
  historyLoading.value = false
  mode.value = next
  current.value = row
  problem.value = ''
  if (next === 'edit') {
    email.value = row?.email || ''
    name.value = row?.name || ''
    customerGroup.value = row?.group || group.value
  }
  if (next === 'import') {
    text.value = ''
    format.value = 'txt'
    suffix.value = ''
    customSuffix.value = ''
    customerGroup.value = group.value
    fileName.value = ''
    preview.value = null
    importRequest.value = null
  }
  confirmDiscard.value = false
  initialForm.value = formSnapshot()
}
function close() {
  if (busy.value) return
  if (unsavedForm.value) {
    confirmDiscard.value = true
    return
  }
  discardForm()
}
function discardForm() {
  confirmDiscard.value = false
  const completed = mode.value === 'import-done'
  mode.value = ''
  text.value = ''
  preview.value = null
  importRequest.value = null
  historyRequests.cancel()
  history.value = null
  historyLoading.value = false
  if (completed) load()
}
async function showDelivery(row, page = 1) {
  if (current.value?.id !== row.id || mode.value !== 'delivery') history.value = null
  current.value = row
  mode.value = 'delivery'
  problem.value = ''
  historyLoading.value = true
  const request = historyRequests.start()
  try {
    const result = await api('customersDelivery', { Customers: { ID: row.id, Page: page } }, request.signal)
    if (historyRequests.isCurrent(request)) history.value = result
  } catch (error) {
    if (error.name !== 'AbortError' && historyRequests.isCurrent(request)) problem.value = error.message
  } finally {
    if (historyRequests.isCurrent(request)) historyLoading.value = false
  }
}
async function save() {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    await api('customersSave', {
      Customers: {
        ID: current.value?.id || 0,
        Updated: current.value?.updated || '',
        Email: email.value.trim(),
        Name: name.value.trim(),
        Group: customerGroup.value.trim(),
      },
    })
    mode.value = ''
    notify(current.value ? '客户已更新' : '客户已添加')
    await load(data.value.page)
  } catch (error) {
    problem.value = error.uncertain ? '未收到保存回执，请先关闭并刷新名单核对，避免重复添加。' : error.message
  } finally {
    busy.value = false
  }
}
async function remove() {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  const rows = current.value ? [current.value] : [...selectedRows.value]
  try {
    const result = await api('customersDelete', { Customers: { Rows: customerDeleteRows(rows) } })
    mode.value = ''
    notify(`已删除 ${result.deleted} 个客户，不影响已创建任务的收件快照`)
    await load(data.value.page)
  } catch (error) {
    problem.value = error.message
  } finally {
    busy.value = false
  }
}
async function fileChange(event) {
  const file = event.target.files[0]
  event.target.value = ''
  if (!file) return
  problem.value = ''
  try {
    if (file.size > 2 * 1024 * 1024) throw Error('客户文件不能超过 2 MiB')
    const content = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
    if (!content.trim()) throw Error('所选文件为空')
    text.value = content
    fileName.value = file.name
    format.value = file.name.toLowerCase().endsWith('.csv') ? 'csv' : 'txt'
  } catch (error) {
    problem.value = error instanceof TypeError ? '请选择 UTF-8 编码的 TXT 或 CSV' : error.message
  }
}
async function inspect(autoCommit = false) {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    const payload = {
      Text: text.value,
      Format: format.value,
      Suffix: appliedSuffix.value,
      Group: customerGroup.value.trim(),
    }
    preview.value = await api('customersPreview', { Customers: payload })
    importRequest.value = { ...payload, PreviewKey: preview.value.previewKey }
    // When every line is valid and there are new customers, import directly in
    // one click instead of forcing a second confirmation dialog.
    if (autoCommit && preview.value.added > 0 && !preview.value.invalid?.length) {
      const done = await api('customersImport', { Customers: importRequest.value })
      text.value = ''
      importRequest.value = null
      preview.value = null
      mode.value = ''
      notify(
        `已导入 ${done.added} 位客户` +
          (done.duplicates ? `（跳过重复 ${done.duplicates} 条）` : ''),
      )
      await load()
      return
    }
    mode.value = 'import-review'
  } catch (error) {
    problem.value = error.message
  } finally {
    busy.value = false
  }
}
async function confirmImport() {
  if (busy.value || !importRequest.value) return
  busy.value = true
  problem.value = ''
  try {
    preview.value = await api('customersImport', { Customers: importRequest.value })
    text.value = ''
    importRequest.value = null
    mode.value = 'import-done'
    notify(`已导入 ${preview.value.added} 个客户`)
  } catch (error) {
    problem.value = error.uncertain
      ? '未收到导入回执，请关闭后刷新名单核对，再重新检查文件；不要盲目重复提交。'
      : error.message
  } finally {
    busy.value = false
  }
}
function backImport() {
  if (busy.value) return
  mode.value = 'import'
  preview.value = null
  importRequest.value = null
  problem.value = ''
}
function sendToSourceGroup(id) {
  if (listLocked.value || !validSourceQQGroupID(id)) return
  emit('go', 'task', { SourceQQGroupID: id })
}
function createTask() {
  if (listLocked.value || !selectedRows.value.length) return
  emit('go', 'task', { CustomerIDs: selectedRows.value.map((row) => row.id) })
}
onMounted(() => window.addEventListener('beforeunload', guardUnload))
onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', guardUnload)
  clearTimeout(delay)
  listRequests.cancel()
  historyRequests.cancel()
})
load()
</script>

<template>
  <section class="customer-workspace" aria-label="客户邮箱管理">
    <div class="customer-intro">
      <div>
        <span class="customer-eyebrow">本机客户库 · 名单与发送状态一处查看</span>
        <p>紧凑查看昵称、QQ账号、等级、来源QQ群和发送次数；来源按真实采集记录展示。</p>
      </div>
      <span class="customer-total" aria-live="polite" aria-atomic="true">
        <Users />
        <span>{{ filtered ? '匹配' : '共' }}</span>
        <strong>{{ loading ? '…' : data.total }}</strong>
        位客户
      </span>
    </div>
    <div class="customer-toolbar">
      <div class="customer-find find">
        <Search />
        <input
          aria-label="搜索客户邮箱、姓名、QQ号或昵称"
          placeholder="搜索邮箱、姓名、QQ号或昵称"
          v-model="query"
          @input="search"
          maxlength="128"
        />
        <button v-if="query" class="ico" aria-label="清空客户搜索" @click="clearSearch"><X /></button>
      </div>
      <button
        class="btn customer-filter-toggle"
        :aria-expanded="filtersExpanded"
        aria-controls="customer-filter-fields"
        @click="filtersExpanded = !filtersExpanded"
      >
        <SlidersHorizontal />
        筛选{{ filterCount ? ` · ${filterCount}` : '' }}
      </button>
      <div id="customer-filter-fields" class="customer-filter-fields" :class="{ expanded: filtersExpanded }">
        <div class="customer-filter">
          <span>客户分组</span>
          <SelectMenu
            label="筛选客户分组"
            v-model="group"
            :options="customerGroupOptions"
            searchable
            search-placeholder="搜索客户分组"
            @change="load()"
          />
        </div>
        <div class="customer-filter customer-source-filter">
          <span>来源QQ群</span>
          <SelectMenu
            label="筛选来源QQ群"
            v-model="sourceQQGroupID"
            :options="sourceGroupOptions"
            searchable
            wide
            search-placeholder="搜索群名或群号"
            @change="load()"
          />
        </div>
        <div class="customer-filter">
          <span>邮箱类型</span>
          <SelectMenu
            label="筛选客户邮箱类型"
            v-model="provider"
            :options="providerOptions"
            @change="load()"
          />
        </div>
        <div class="customer-filter">
          <span>发送记录</span>
          <SelectMenu
            label="筛选客户发送记录"
            v-model="deliveryStatus"
            :options="customerDeliveryFilters"
            @change="load()"
          />
        </div>
      </div>
      <div class="customer-toolbar-actions">
        <button
          v-if="sourceQQGroupID"
          class="btn"
          :disabled="listLocked || !selectedSourceGroup || !data.total"
          @click="sendToSourceGroup(sourceQQGroupID)"
        >
          <ArrowUpRight />
          按此QQ群发信
        </button>
        <button class="btn" @click="open('import')">
          <Upload />
          导入客户
        </button>
        <button class="btn primary" @click="open('edit')">
          <Plus />
          新增客户
        </button>
      </div>
    </div>
    <div v-if="filtered" class="customer-active-filters" aria-label="当前客户筛选条件">
      <button
        v-for="item in filterChips"
        :key="item.key"
        class="customer-filter-chip"
        :aria-label="'移除筛选 ' + item.label"
        @click="removeFilter(item.key)"
      >
        <span>{{ item.label }}</span>
        <X />
      </button>
      <button class="link" @click="reset">清除筛选</button>
    </div>
    <p class="customer-delivery-note">
      <MailCheck />
      已接受仅表示服务商接收提交，不代表最终送达。统计来自当前本机可用记录。
    </p>
    <p v-if="issue" class="error" role="alert">
      {{ issue }}
      <button class="link" @click="load()">重试</button>
    </p>
    <div
      v-if="loading"
      class="customer-load-state"
      :class="{ initial: !hasLoaded }"
      role="status"
      aria-live="polite"
    >
      <LoaderCircle class="spin" />
      <span>{{ hasLoaded ? '正在更新客户列表，完成后可继续操作…' : '正在读取客户名单…' }}</span>
    </div>
    <div
      v-if="data.items.length"
      class="panel customer-table"
      :class="{ 'is-updating': loading }"
      :aria-busy="loading"
    >
      <div class="customer-batch">
        <label class="customer-checkbox">
          <input
            type="checkbox"
            aria-label="全选当前页客户"
            :checked="all"
            :indeterminate="selection.partial"
            :disabled="listLocked"
            @change="toggleAll"
          />
          {{
            selectedRows.length
              ? `本页已选 ${selectedRows.length} / ${data.items.length}`
              : `本页 ${data.items.length} 位客户`
          }}
        </label>
        <div v-if="selectedRows.length" class="customer-batch-actions">
          <button class="link" :disabled="listLocked" @click="createTask">
            <ArrowUpRight />
            创建发送任务
          </button>
          <button class="link bad" :disabled="listLocked" @click="open('remove')">
            <Trash2 />
            删除所选
          </button>
          <button
            class="link customer-clear-selection"
            aria-label="取消客户选择"
            :disabled="loading"
            @click="selectedIDs = []"
          >
            取消选择
          </button>
        </div>
        <button
          class="ico customer-refresh"
          aria-label="刷新客户列表"
          @click="load(data.page)"
          :disabled="loading"
        >
          <RefreshCw :class="{ spin: loading }" />
        </button>
      </div>
      <div class="customer-table-heading" aria-hidden="true">
        <span></span>
        <span>昵称 / 姓名</span>
        <span>QQ账号</span>
        <span>等级</span>
        <span>来源QQ群</span>
        <span>客户邮箱</span>
        <span title="实际提交次数，不是服务商已接受次数">发送次数</span>
        <span>操作</span>
      </div>
      <article
        v-for="row in customerRows"
        :key="row.id"
        class="customer-row"
        :class="{ selected: selectedIDs.includes(row.id) }"
      >
        <label class="customer-checkbox">
          <input
            type="checkbox"
            v-model="selectedIDs"
            :value="row.id"
            :aria-label="'选择客户 ' + row.email"
            :disabled="listLocked"
          />
        </label>
        <div class="customer-identity">
          <button
            class="customer-name-link"
            :title="customerDisplayName(row) + ' · 查看客户详情'"
            :aria-label="'查看客户详情 ' + row.email"
            :disabled="listLocked"
            @click="open('detail', row)"
          >
            {{ customerDisplayName(row) }}
          </button>
        </div>
        <div class="customer-qq-number customer-data-cell" :title="row.qqView?.qq || '无QQ资料'">
          <span class="customer-cell-label">QQ</span>
          <strong>{{ row.qqView?.qq || '—' }}</strong>
        </div>
        <div
          class="customer-qq-level customer-data-cell"
          :title="row.qqView?.qqLevel != null ? 'QQ账号等级 ' + row.qqView.qqLevel : 'QQ账号等级未核对'"
        >
          <span class="customer-cell-label">级</span>
          <strong :class="{ 'customer-known-level': row.qqView?.qqLevel != null }">
            {{ row.qqView?.qqLevel ?? '—' }}
          </strong>
        </div>
        <div
          class="customer-source-qq-cell"
          :title="row.sourceGroups.map(sourceQQGroupLabel).join('；') || '未记录来源QQ群'"
        >
          <span class="customer-cell-label">来源群</span>
          <button
            v-if="row.sourceGroups.length"
            class="customer-source-name"
            :aria-label="'查看来源QQ群 ' + row.email"
            :disabled="listLocked"
            @click="open('sources', row)"
          >
            <span>{{ sourceQQGroupName(row.sourceGroups[0]) }}</span>
            <small v-if="row.sourceGroups.length > 1">+{{ row.sourceGroups.length - 1 }} 群</small>
          </button>
          <span v-else class="customer-no-source">—</span>
        </div>
        <div
          class="customer-email-cell customer-data-cell"
          :title="row.email + (row.qqView?.candidateEmail ? ' · QQ地址候选，未验证' : '')"
        >
          <strong>{{ row.email }}</strong>
        </div>
        <div
          class="customer-delivery-summary customer-attempt-count"
          :title="
            customerAttemptCount(row) === '—'
              ? '发送次数未记录'
              : '实际提交 ' + customerAttemptCount(row) + ' 次，不代表最终送达'
          "
        >
          <span class="customer-cell-label">发送</span>
          <strong>{{ customerAttemptCount(row) }}</strong>
        </div>
        <div class="customer-row-actions">
          <button
            class="ico"
            :aria-label="'查看发送记录 ' + row.email"
            title="查看客户发送记录"
            :disabled="listLocked"
            @click="showDelivery(row)"
          >
            <History />
          </button>
          <button
            class="ico"
            :aria-label="'编辑客户 ' + row.email"
            title="编辑客户"
            :disabled="listLocked"
            @click="open('edit', row)"
          >
            <PenLine />
          </button>
          <button
            class="ico"
            :aria-label="'删除客户 ' + row.email"
            title="删除客户"
            :disabled="listLocked"
            @click="open('remove', row)"
          >
            <Trash2 />
          </button>
        </div>
      </article>
      <Pager :state="data" :loading="loading" @load="load" />
    </div>
    <div v-else-if="!loading && !issue" class="empty panel">
      <Users />
      <h3>{{ filtered ? '没有匹配的客户' : '还没有客户' }}</h3>
      <p>
        {{
          filtered
            ? '换个邮箱、姓名、QQ号、昵称、分组、来源QQ群或发送记录条件再试。'
            : '可从QQ群成员拉取并自动保存，也可以手工新增或导入 TXT / CSV 名单。'
        }}
      </p>
      <button v-if="filtered" class="link" @click="reset">清除筛选</button>
      <button v-else class="btn primary" @click="open('import')">
        <Upload />
        导入第一批客户
      </button>
    </div>
    <p class="privacy">
      <MailCheck />
      客户名单不包含登录凭据。删除本机记录会影响统计；排队、提交与已接受不是最终送达凭证。
    </p>
  </section>

  <Modal v-if="mode === 'sources'" title="来源QQ群" @close="close">
    <h3 class="wrap">{{ customerDisplayName(current) }}</h3>
    <p class="notice">
      该客户最近一次采集记录中的来源群。选择某群创建发送任务，同一客户不会因属于多个群而重复入队。
    </p>
    <ul class="customer-detail-groups customer-source-dialog-list">
      <li v-for="source in currentSourceGroups" :key="source.id">
        <strong>{{ sourceQQGroupName(source) }}</strong>
        <span>群号 {{ source.id }}</span>
        <button
          class="link"
          :aria-label="'按QQ群 ' + source.id + ' 发信'"
          :disabled="listLocked"
          @click="sendToSourceGroup(source.id)"
        >
          按此群发信
          <ArrowUpRight />
        </button>
      </li>
    </ul>
    <p v-if="!currentSourceGroups.length" class="notice">未记录来源QQ群。</p>
    <template #foot><button class="btn" @click="close">关闭</button></template>
  </Modal>
  <Modal v-if="mode === 'detail'" title="客户详情" wide @close="close">
    <div class="customer-detail-heading">
      <h3>{{ customerDisplayName(current) }}</h3>
      <p>{{ current.email }}</p>
    </div>
    <dl class="customer-detail-fields">
      <div>
        <dt>客户姓名（可编辑）</dt>
        <dd>{{ current.name || '未填写' }}</dd>
      </div>
      <div>
        <dt>客户分组</dt>
        <dd>{{ current.group || '未分组' }}</dd>
      </div>
      <div>
        <dt>QQ昵称</dt>
        <dd>{{ currentQQ?.nickname || '—' }}</dd>
      </div>
      <div>
        <dt>群名片</dt>
        <dd>{{ currentQQ?.card || '—' }}</dd>
      </div>
      <div>
        <dt>QQ账号</dt>
        <dd>{{ currentQQ?.qq || '—' }}</dd>
      </div>
      <div class="customer-qq-level">
        <dt>QQ账号等级</dt>
        <dd>{{ currentQQ?.qqLevel ?? '未核对' }}</dd>
      </div>
      <div>
        <dt>原等级核对时间</dt>
        <dd>{{ localDate(currentQQ?.levelCheckedAt, true) }}</dd>
      </div>
      <div>
        <dt>等级来源</dt>
        <dd>{{ currentQQ?.levelSource || '—' }}</dd>
      </div>
      <div>
        <dt>首次采集时间</dt>
        <dd>{{ localDate(currentQQ?.firstSeen, true) }}</dd>
      </div>
      <div>
        <dt>最近采集时间</dt>
        <dd>{{ localDate(currentQQ?.lastSeen, true) }}</dd>
      </div>
      <div>
        <dt>邮箱类型</dt>
        <dd>{{ providerLabel(current.provider) }}</dd>
      </div>
      <div>
        <dt>客户更新时间</dt>
        <dd>{{ localDate(current.updated, true) }}</dd>
      </div>
    </dl>
    <p v-if="currentQQ?.candidateEmail" class="notice customer-candidate-email">
      QQ地址候选 · 未验证：不代表邮箱已开通、存在或能够收信。
    </p>
    <section class="customer-detail-section customer-source-groups">
      <h3>最近来源群</h3>
      <p>该QQ最近一次采集的来源集合，不是历次来源群的并集。</p>
      <ul v-if="currentQQ?.groups.length" class="customer-detail-groups">
        <li v-for="sourceGroup in currentQQ.groups" :key="sourceGroup.id">
          <strong>{{ sourceQQGroupName(sourceGroup) }}</strong>
          <span>{{ sourceGroup.id }}{{ sourceGroup.role ? ' · ' + sourceGroup.role : '' }}</span>
          <button
            class="link"
            :aria-label="'按QQ群 ' + sourceGroup.id + ' 发信'"
            :disabled="listLocked"
            @click="sendToSourceGroup(sourceGroup.id)"
          >
            按此群发信
          </button>
        </li>
      </ul>
      <p v-else>—</p>
    </section>
    <section class="customer-detail-section">
      <h3>发送状态</h3>
      <div class="customer-detail-delivery">
        <strong>实际发送次数：{{ customerAttemptCount(current) }}</strong>
        <span class="customer-delivery-badge" :data-state="deliveryBadge(current).tone">
          {{ deliveryBadge(current).text }}
        </span>
        <p>{{ deliveryBreakdown(current) }}</p>
        <template v-if="deliveryStats(current).lastAttemptAt">
          <p>
            最近结果：{{ customerDeliveryStates[deliveryStats(current).lastState] || '待核对' }} ·
            {{ localDate(deliveryStats(current).lastAttemptAt, true) }}
          </p>
          <p v-if="deliveryStats(current).lastSender">发件邮箱：{{ deliveryStats(current).lastSender }}</p>
        </template>
        <p v-else>{{ customerAttemptCount(current) === '—' ? '尚未取得提交记录汇总' : '尚无提交记录' }}</p>
      </div>
    </section>
    <template #foot>
      <button class="btn" @click="close">关闭</button>
      <button class="btn" :disabled="listLocked" @click="open('edit', current)">
        <PenLine />
        编辑客户
      </button>
      <button class="btn primary" :disabled="listLocked" @click="showDelivery(current)">
        <History />
        查看发送记录
      </button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'edit'" :title="current ? '编辑客户' : '新增客户'" :locked="busy" @close="close">
    <form id="customer-form" class="customer-form" :inert="busy" @submit.prevent="save">
      <label for="customer-email">
        客户邮箱
        <input
          id="customer-email"
          v-model="email"
          type="email"
          maxlength="254"
          autocomplete="off"
          placeholder="customer@example.org"
          required
        />
      </label>
      <label for="customer-name">
        客户姓名（可选，不改QQ昵称）
        <input id="customer-name" v-model="name" maxlength="80" autocomplete="off" />
      </label>
      <label for="customer-group">
        客户分组（可选）
        <input id="customer-group" v-model="customerGroup" maxlength="24" list="customer-known-groups" />
      </label>
      <datalist id="customer-known-groups"><option v-for="g in data.groups" :key="g" :value="g" /></datalist>
      <p class="notice">客户姓名与QQ昵称独立保存；编辑不会更改QQ资料或已创建任务里的收件人快照。</p>
      <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    </form>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">取消</button>
      <button class="btn primary" form="customer-form" type="submit" :disabled="busy">
        <LoaderCircle v-if="busy" class="spin" />
        保存客户
      </button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'remove'" title="删除客户？" :locked="busy" @close="close">
    <h3 class="wrap">{{ current ? current.email : `当前页已选 ${selectedRows.length} 位客户` }}</h3>
    <p>仅删除客户名单中的记录，不影响已经创建的任务或已发送邮件。此操作不能撤销。</p>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">取消</button>
      <button class="btn danger" :disabled="busy" @click="remove">确认删除客户</button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'import'" title="导入客户邮箱" wide :locked="busy" @close="close">
    <p>支持 UTF-8 TXT / CSV，最多 10,000 条、2 MiB。先检查预览，确认后才写入客户名单。</p>
    <button class="customer-upload" @click="fileInput.click()">
      <Upload />
      <strong>{{ fileName || '选择 TXT 或 CSV 文件' }}</strong>
      <small>也可直接粘贴下方文本</small>
    </button>
    <input
      ref="fileInput"
      type="file"
      hidden
      accept=".txt,.csv,text/plain,text/csv"
      aria-label="选择客户名单文件"
      @change="fileChange"
    />
    <div class="customer-import-options">
      <label for="customer-format">
        文件格式
        <select id="customer-format" v-model="format" aria-label="文件格式">
          <option value="txt">TXT · 每行一个邮箱</option>
          <option value="csv">CSV · 邮箱、姓名、分组</option>
        </select>
      </label>
      <label for="customer-suffix">
        缺少后缀时补齐
        <select id="customer-suffix" v-model="suffix" aria-label="缺少后缀时补齐">
          <option value="">不补齐，缺后缀记为无效</option>
          <option v-for="item in mailboxSuffixes" :key="item.domain" :value="item.domain">
            {{ item.label }}
          </option>
          <option value="custom">自定义后缀</option>
        </select>
      </label>
      <label v-if="suffix === 'custom'" for="customer-custom-suffix">
        自定义邮箱后缀
        <input
          id="customer-custom-suffix"
          v-model="customSuffix"
          placeholder="company.example"
          maxlength="253"
        />
      </label>
      <label for="customer-import-group">
        默认客户分组（可选）
        <input
          id="customer-import-group"
          v-model="customerGroup"
          maxlength="24"
          placeholder="CSV 行内分组优先"
        />
      </label>
    </div>
    <p class="notice">
      只补齐完全没有 @ 的条目。例如 12345 → 12345@qq.com；已有完整邮箱保持原样，name@ 等异常地址不会被改写。
    </p>
    <label class="customer-text-label" for="customer-import-text">
      客户名单
      <textarea
        id="customer-import-text"
        v-model="text"
        spellcheck="false"
        rows="7"
        :placeholder="
          format === 'csv'
            ? 'email,name,group\n12345,张三,意向客户\nreader@example.org,李四,老客户'
            : '12345\nreader@example.org'
        "
      />
    </label>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">取消</button>
      <button class="btn" :disabled="busy || !text.trim()" @click="inspect(false)">先检查预览</button>
      <button class="btn primary" :disabled="busy || !text.trim()" @click="inspect(true)">
        <LoaderCircle v-if="busy" class="spin" />
        一键导入
      </button>
    </template>
  </Modal>
  <Modal
    v-else-if="mode === 'import-review' || mode === 'import-done'"
    :title="mode === 'import-done' ? '客户导入完成' : '确认导入客户'"
    wide
    :locked="busy"
    @close="close"
  >
    <div class="customer-import-stats">
      <span>
        <strong>{{ preview.added }}</strong>
        {{ mode === 'import-done' ? '已新增' : '待新增' }}
      </span>
      <span>
        <strong>{{ preview.completed }}</strong>
        补齐后缀
      </span>
      <span>
        <strong>{{ preview.duplicates }}</strong>
        跳过重复
      </span>
      <span>
        <strong>{{ preview.invalid.length }}</strong>
        无效
      </span>
    </div>
    <p class="notice">已有客户不覆盖。只有下列待新增条目会加入名单；补齐邮箱后缀的地址已标记。</p>
    <ul class="customer-import-preview" aria-label="客户导入预览">
      <li v-for="row in preview.rows.slice(0, 100)" :key="row.line">
        <span class="customer-import-line">第 {{ row.line }} 行</span>
        <strong>{{ row.email }}</strong>
        <small>
          {{ row.name }}{{ row.group ? ' · ' + row.group : '' }}{{ row.completed ? ' · 已补齐后缀' : '' }}
        </small>
      </li>
    </ul>
    <p v-if="preview.rows.length > 100" class="notice">
      仅展示前 100 条，确认将导入全部 {{ preview.rows.length }} 条。
    </p>
    <div v-if="preview.invalid.length" class="warning customer-import-errors">
      <strong>以下行将跳过</strong>
      <p v-for="row in preview.invalid.slice(0, 100)" :key="row.line">
        第 {{ row.line }} 行：{{ row.reason }}
      </p>
      <p v-if="preview.invalid.length > 100">仅展示前 100 条错误。</p>
    </div>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button v-if="mode === 'import-review'" class="btn" :disabled="busy" @click="backImport">
        返回修改
      </button>
      <button v-else class="btn primary" @click="close">完成</button>
      <button
        v-if="mode === 'import-review'"
        class="btn primary"
        :disabled="busy || !preview.added"
        @click="confirmImport"
      >
        <LoaderCircle v-if="busy" class="spin" />
        确认导入客户
      </button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'delivery'" title="客户发送记录" wide @close="close">
    <div class="customer-history-heading">
      <span class="customer-mail-kind">{{ providerLabel(current.provider) }}</span>
      <h3>{{ history?.email || current.email }}</h3>
    </div>
    <div class="customer-history-totals">
      <span>
        <strong>{{ deliveryStats(historySummary).attempts }}</strong>
        累计提交
      </span>
      <span>
        <strong>{{ deliveryStats(historySummary).accepted }}</strong>
        已接受
      </span>
      <span>
        <strong>{{ deliveryStats(historySummary).unknown }}</strong>
        待核对
      </span>
      <span>
        <strong>{{ deliveryStats(historySummary).queued }}</strong>
        任务待发送
      </span>
    </div>
    <p class="notice">
      按此客户当前邮箱汇总手动发信与发送任务，关联的同一次提交只计一次。已接受不代表送达；人工核对也不是服务端接受凭证。
    </p>
    <p v-if="problem" class="error" role="alert">
      {{ problem }}
      <button class="link" @click="showDelivery(current, history?.page || 1)">重新读取</button>
    </p>
    <p v-if="historyLoading" class="notice" role="status">
      <LoaderCircle class="spin" />
      正在读取客户发送记录…
    </p>
    <ol v-else-if="history?.items?.length" class="customer-history-list" aria-label="客户提交明细">
      <li
        v-for="(item, index) in history.items"
        :key="[item.source, item.logID, item.taskID, item.updated, index].join(':')"
      >
        <div class="customer-history-event">
          <span class="customer-delivery-badge" :data-state="item.state">
            {{ customerDeliveryStates[item.state] || '待核对' }}
          </span>
          <small>{{ item.source === 'task' ? '发送任务' : '发送记录' }}</small>
          <time>{{ localDate(item.updated, true) }}</time>
        </div>
        <strong>{{ item.subject || '（无主题）' }}</strong>
        <p>{{ item.sender ? '发件人：' + item.sender : '尚未分配发件人' }}</p>
        <small v-if="item.reportedAt">
          此记录于 {{ localDate(item.reportedAt, true) }} 由用户人工核对，不等于服务商接受或送达。
        </small>
        <small v-if="item.taskID">
          任务 #{{ item.taskID }}
          <template v-if="item.logID">· 发送记录 #{{ item.logID }}</template>
        </small>
      </li>
    </ol>
    <div v-else-if="!problem" class="customer-history-empty">
      <History />
      <h3>无发送记录</h3>
      <p>当前本机没有可用的提交或任务记录，不能据此判断邮箱在其他位置的收件情况。</p>
    </div>
    <div class="customer-history-pagination" v-if="history && history.total > history.pageSize">
      <span>共 {{ history.total }} 条 · {{ history.page }} / {{ historyPages }}</span>
      <button
        class="ico"
        aria-label="上一页客户发送记录"
        :disabled="historyLoading || history.page <= 1"
        @click="showDelivery(current, history.page - 1)"
      >
        <ChevronLeft />
      </button>
      <button
        class="ico"
        aria-label="下一页客户发送记录"
        :disabled="historyLoading || history.page >= historyPages"
        @click="showDelivery(current, history.page + 1)"
      >
        <ChevronRight />
      </button>
    </div>
    <template #foot><button class="btn" @click="close">关闭记录</button></template>
  </Modal>
  <Modal v-if="confirmDiscard" title="要放弃客户编辑吗？" @close="confirmDiscard = false">
    <p>本次未保存的客户资料或尚未导入的名单会丢失；已保存的客户不受影响。</p>
    <template #foot>
      <button class="btn" autofocus @click="confirmDiscard = false">继续编辑</button>
      <button class="btn danger" @click="discardForm">放弃修改</button>
    </template>
  </Modal>
</template>
