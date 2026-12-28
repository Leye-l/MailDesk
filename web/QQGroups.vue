<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  UsersRound,
  Plug,
  ShieldCheck,
  RefreshCw,
  Search,
  X,
  Download,
  Database,
  LoaderCircle,
  CircleAlert,
  Check,
  ChevronLeft,
  ChevronRight,
  Unplug,
  ListFilter,
} from '@lucide/vue'
import { api, localDate, notify } from './api'
import { createRequestGate } from './requestGate'
import {
  qqRosterActive,
  qqRosterStates,
  qqGroupSelection,
  filterQQGroups,
  qqGroupFetchCounts,
  qqUnfetchedGroupIDs,
  qqDownload,
  qqCount,
  qqRosterViewMemory,
  qqRestoredState,
  qqProgress,
  qqJobGroupSelection,
  qqPreserveDraft,
} from './qqMembers'
import { qqCustomerGroup, qqCustomerSaveReceipt } from './customerQQ'
import './qq-groups.css'

const emit = defineEmits(['go'])
const source = ref(null),
  sourceBusy = ref(true),
  detected = ref(true)
const endpoint = ref('http://127.0.0.1:3000'),
  tokenInput = ref()
const connection = ref(null),
  groups = ref([]),
  groupQuery = ref(''),
  groupFetchFilter = ref('all'),
  selected = ref([])
const busy = ref(''),
  problem = ref(''),
  job = ref(null),
  statusProblem = ref('')
const excludeAdmins = ref(true),
  skipSelf = ref(true),
  skipBots = ref(true),
  customerGroup = ref('QQ群成员')
const results = ref(null),
  resultQuery = ref(''),
  resultBusy = ref(false),
  resultProblem = ref('')
const requests = createRequestGate(),
  resultRequests = createRequestGate(),
  sourceRequests = createRequestGate(),
  pollRequests = createRequestGate()
let pollTimer,
  searchTimer,
  disposed = false
const fetchCounts = computed(() => qqGroupFetchCounts(groups.value))
const visibleGroups = computed(() =>
  filterQQGroups(groups.value, groupQuery.value, groupFetchFilter.value),
)
const selection = computed(() => qqGroupSelection(selected.value, visibleGroups.value))
const running = computed(() => qqRosterActive(job.value?.state))
const snapshotKey = computed(() => (job.value?.state === 'completed' ? job.value.snapshotKey || '' : ''))
const snapshotReady = computed(() => !!snapshotKey.value && !running.value && !sourceBusy.value)
const progress = computed(() => qqProgress(job.value?.completedGroups, job.value?.totalGroups))
const page = computed(() => results.value?.page || 1)
const pages = computed(() =>
  Math.max(1, Math.ceil((results.value?.total || 0) / (results.value?.pageSize || 20))),
)
const saveReceipt = computed(() =>
  job.value?.state === 'completed' ? qqCustomerSaveReceipt(job.value.customerSave) : null,
)
const customerGroupProblem = computed(() => {
  try {
    qqCustomerGroup(customerGroup.value)
    return ''
  } catch (error) {
    return error.message
  }
})
const activeLock = computed(() => sourceBusy.value || !!busy.value || running.value)
if (qqRosterViewMemory.value) {
  const saved = qqRosterViewMemory.value
  connection.value = saved.connection
  groups.value = saved.groups
  groupFetchFilter.value = saved.groupFetchFilter || 'all'
  selected.value = saved.selected
  job.value = saved.job
  results.value = saved.results
  resultQuery.value = saved.resultQuery
  excludeAdmins.value = saved.excludeAdmins
  skipSelf.value = saved.skipSelf
  skipBots.value = saved.skipBots
  customerGroup.value = saved.customerGroup || 'QQ群成员'
}

function connectionID() {
  return connection.value?.connectionID || ''
}
function snapshotRequest() {
  return { ConnectionID: connectionID(), JobID: job.value?.jobID || '', SnapshotKey: snapshotKey.value }
}
function clearSecret() {
  if (tokenInput.value) tokenInput.value.value = ''
}
function invalidateSnapshot() {
  clearTimeout(pollTimer)
  clearTimeout(searchTimer)
  pollRequests.cancel()
  resultRequests.cancel()
  resultBusy.value = false
  job.value = null
  results.value = null
  resultQuery.value = ''
  resultProblem.value = ''
  statusProblem.value = ''
}
async function loadSource() {
  const request = sourceRequests.start()
  sourceBusy.value = true
  try {
    const data = await api('qqRosterSource', {}, request.signal)
    if (!sourceRequests.isCurrent(request)) return
    source.value = data
    detected.value = !!data.found
    if (data.found && data.endpoint) endpoint.value = data.endpoint
  } catch (error) {
    if (sourceRequests.isCurrent(request)) {
      source.value = { found: false }
      detected.value = false
      problem.value = error.message
    }
  } finally {
    if (sourceRequests.isCurrent(request)) sourceBusy.value = false
  }
}
async function restoreState() {
  const request = sourceRequests.start()
  sourceBusy.value = true
  try {
    const data = await api('qqRosterState', {}, request.signal)
    if (!sourceRequests.isCurrent(request)) return
    const restored = qqRestoredState(data)
    const preserveDraft = qqPreserveDraft(connectionID(), job.value?.jobID, restored)
    const previousSelection = [...selected.value]
    invalidateSnapshot()
    selected.value = preserveDraft ? previousSelection : []
    connection.value = restored?.connection || null
    groups.value = restored?.groups || []
    if (restored) {
      if (restored.job) receiveJob(restored.job, true, preserveDraft)
      return
    }
    await loadSource()
  } catch (error) {
    if (!sourceRequests.isCurrent(request)) return
    invalidateSnapshot()
    connection.value = null
    groups.value = selected.value = []
    await loadSource()
  } finally {
    if (sourceRequests.isCurrent(request)) sourceBusy.value = false
  }
}
async function connect() {
  if (activeLock.value || sourceBusy.value) return
  const request = requests.start()
  busy.value = 'connect'
  problem.value = ''
  try {
    const body = detected.value
      ? { UseDetected: true }
      : { Endpoint: endpoint.value.trim(), Token: tokenInput.value?.value || '' }
    const data = await api('qqRosterConnect', { QQ: body }, request.signal)
    if (!requests.isCurrent(request)) return
    if (!data.connected || !data.connectionID) throw Error('未确认本机连接，请重新核对')
    invalidateSnapshot()
    connection.value = data
    groups.value = data.groups || []
    selected.value = []
    notify('本次 QQ 登录核对通过，尚未拉取群成员')
  } catch (error) {
    if (requests.isCurrent(request)) problem.value = error.message
  } finally {
    clearSecret()
    if (requests.isCurrent(request)) busy.value = ''
  }
}
async function refreshGroups() {
  if (activeLock.value || !connectionID()) return
  const request = requests.start()
  busy.value = 'groups'
  problem.value = ''
  // A new identity check invalidates the old roster even if its response fails.
  // It must not leave the previous account's snapshot looking current.
  invalidateSnapshot()
  try {
    const data = await api('qqRosterGroups', { QQ: { ConnectionID: connectionID() } }, request.signal)
    if (!requests.isCurrent(request)) return
    invalidateSnapshot()
    connection.value = data
    groups.value = data.groups || []
    selected.value = []
    notify('已重新核对 QQ 登录与群列表，请重新选择群')
  } catch (error) {
    if (requests.isCurrent(request)) problem.value = error.message
  } finally {
    if (requests.isCurrent(request)) busy.value = ''
  }
}
async function disconnect() {
  if (activeLock.value || !connectionID()) return
  const request = requests.start()
  busy.value = 'disconnect'
  problem.value = ''
  try {
    await api('qqRosterDisconnect', { QQ: { ConnectionID: connectionID() } }, request.signal)
    if (!requests.isCurrent(request)) return
    invalidateSnapshot()
    connection.value = null
    groups.value = selected.value = []
    clearSecret()
  } catch (error) {
    if (requests.isCurrent(request)) problem.value = error.message
  } finally {
    if (requests.isCurrent(request)) busy.value = ''
  }
}
function toggleVisible() {
  if (activeLock.value) return
  const visible = new Set(visibleGroups.value.map((group) => String(group.groupID)))
  selected.value = selection.value.all
    ? selected.value.filter((id) => !visible.has(id))
    : [...new Set([...selected.value, ...visible])]
}
function selectOnlyUnfetched() {
  if (activeLock.value) return
  selected.value = qqUnfetchedGroupIDs(groups.value)
}
function clearSelectedGroups() {
  if (activeLock.value) return
  selected.value = []
}
async function refreshFetchedBadges(completedGroupIDs = []) {
  try {
    const data = await api('qqRosterState', {})
    if (disposed || !data?.connected || data.connectionID !== connectionID() || !Array.isArray(data.groups))
      return
    groups.value = data.groups
    if (completedGroupIDs.length) {
      const done = new Set(completedGroupIDs.map(String))
      selected.value = selected.value.filter((id) => !done.has(id))
    }
  } catch {
    // Non-fatal: local groups list still works if refresh fails.
  }
}
function receiveJob(data, restoreOptions = false, preserveDraft = false) {
  const prevState = job.value?.state
  if (!preserveDraft && (restoreOptions || job.value?.jobID !== data.jobID)) {
    if (Array.isArray(data.groupIDs) || Array.isArray(data.options?.groupIDs))
      selected.value = qqJobGroupSelection(data, groups.value)
    if (data.options) {
      excludeAdmins.value = data.options.excludeAdmins !== false
      skipSelf.value = data.options.skipSelf === true
      skipBots.value = data.options.skipBots === true
      customerGroup.value = data.options.customerGroup || 'QQ群成员'
    }
  }
  job.value = data
  if (data.state === 'completed' && data.snapshotKey) {
    results.value = {
      items: data.items || [],
      total: data.total ?? data.uniqueAccounts ?? 0,
      page: data.page || 1,
      pageSize: data.pageSize || 20,
    }
    if (!restoreOptions && prevState !== 'completed' && data.customerSave) {
      refreshFetchedBadges(data.groupIDs || data.options?.groupIDs || [])
    }
    if (!data.items) loadResults()
    return
  }
  if (qqRosterActive(data.state)) pollTimer = setTimeout(poll, 800)
}
async function start() {
  if (activeLock.value || !connectionID() || !selected.value.length) return
  let saveGroup
  try {
    saveGroup = qqCustomerGroup(customerGroup.value)
  } catch (error) {
    problem.value = error.message
    return
  }
  const request = requests.start()
  busy.value = 'start'
  problem.value = ''
  invalidateSnapshot()
  try {
    const data = await api(
      'qqRosterStart',
      {
        QQ: {
          ConnectionID: connectionID(),
          GroupIDs: [...selected.value],
          ExcludeAdmins: excludeAdmins.value,
          SkipSelf: skipSelf.value,
          SkipBots: skipBots.value,
          MinimumQQLevel: 0,
          ForceLevelRefresh: false,
          AutoSaveCustomers: true,
          CustomerGroup: saveGroup,
          Confirm: true,
        },
      },
      request.signal,
    )
    if (requests.isCurrent(request)) {
      receiveJob(data)
    }
  } catch (error) {
    if (requests.isCurrent(request))
      problem.value = error.uncertain
        ? '拉取及保存状态未确认，请核对最新进度与客户管理，不要重复启动；不会自动发送邮件。'
        : error.message
  } finally {
    if (requests.isCurrent(request)) busy.value = ''
  }
}
async function poll() {
  if (disposed || !job.value?.jobID) return
  clearTimeout(pollTimer)
  const request = pollRequests.start()
  statusProblem.value = ''
  try {
    const data = await api(
      'qqRosterStatus',
      { QQ: { ConnectionID: connectionID(), JobID: job.value.jobID } },
      request.signal,
    )
    if (pollRequests.isCurrent(request)) receiveJob(data)
  } catch (error) {
    if (pollRequests.isCurrent(request))
      statusProblem.value = '未读取到最新进度，请重试核对。后台拉取可能仍在运行。'
  }
}
async function cancel() {
  if (!running.value || busy.value || sourceBusy.value) return
  clearTimeout(pollTimer)
  pollRequests.cancel()
  const request = requests.start()
  busy.value = 'cancel'
  statusProblem.value = ''
  try {
    const data = await api(
      'qqRosterCancel',
      { QQ: { ConnectionID: connectionID(), JobID: job.value.jobID } },
      request.signal,
    )
    if (requests.isCurrent(request)) receiveJob(data)
  } catch (error) {
    if (requests.isCurrent(request)) statusProblem.value = '取消回执未确认，请核对最新进度。'
  } finally {
    if (requests.isCurrent(request)) busy.value = ''
  }
}
async function loadResults(nextPage = 1) {
  if (!snapshotReady.value) return
  clearTimeout(searchTimer)
  const request = resultRequests.start()
  resultBusy.value = true
  resultProblem.value = ''
  try {
    const data = await api(
      'qqRosterList',
      { QQ: { ...snapshotRequest(), Page: nextPage, PageSize: 20, Query: resultQuery.value.trim() } },
      request.signal,
    )
    if (resultRequests.isCurrent(request)) results.value = data
  } catch (error) {
    if (resultRequests.isCurrent(request)) resultProblem.value = error.message
  } finally {
    if (resultRequests.isCurrent(request)) resultBusy.value = false
  }
}
function searchResults() {
  resultRequests.cancel()
  resultBusy.value = true
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => loadResults(), 200)
}
async function download(format) {
  if (!snapshotReady.value || busy.value) return
  const request = requests.start()
  busy.value = 'export'
  resultProblem.value = ''
  try {
    const result = qqDownload(
      await api('qqRosterExport', { QQ: { ...snapshotRequest(), Format: format } }, request.signal),
    )
    if (!requests.isCurrent(request)) return
    const url = URL.createObjectURL(new Blob([result.content], { type: result.mime }))
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = result.filename
    document.body.append(anchor)
    anchor.click()
    anchor.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    notify('已导出快照文件，未发送邮件')
  } catch (error) {
    if (requests.isCurrent(request)) resultProblem.value = error.message
  } finally {
    if (requests.isCurrent(request)) busy.value = ''
  }
}
onMounted(restoreState)
onBeforeUnmount(() => {
  disposed = true
  clearTimeout(pollTimer)
  clearTimeout(searchTimer)
  for (const gate of [requests, resultRequests, sourceRequests, pollRequests]) gate.cancel()
  qqRosterViewMemory.value = {
    connection: connection.value,
    groups: groups.value,
    groupFetchFilter: groupFetchFilter.value,
    selected: selected.value,
    job: job.value,
    results: results.value,
    resultQuery: resultQuery.value,
    excludeAdmins: excludeAdmins.value,
    skipSelf: skipSelf.value,
    skipBots: skipBots.value,
    customerGroup: customerGroup.value,
  }
  clearSecret()
})
</script>

<template>
  <section class="qq-workspace" aria-label="QQ群成员提取">
    <ol class="qq-steps" aria-label="QQ群成员工作流程">
      <li :class="{ done: connection }">
        <span>1</span>
        核对连接
      </li>
      <li :class="{ done: selected.length }">
        <span>2</span>
        选择QQ群
      </li>
      <li :class="{ done: snapshotReady }">
        <span>3</span>
        拉取与过滤
      </li>
      <li :class="{ done: saveReceipt }">
        <span>4</span>
        保存到客户库
      </li>
    </ol>
    <section class="panel qq-connect-card">
      <div class="qq-section-heading">
        <div>
          <h2>
            <Plug />
            本机 LLBot 连接
          </h2>
          <p>只通过本机 OneBot 接口读取登录、群列表与所选群成员。</p>
        </div>
        <button v-if="!connection" class="link" :disabled="sourceBusy || !!busy" @click="loadSource">
          <RefreshCw :class="{ spin: sourceBusy }" />
          重新检测
        </button>
      </div>
      <template v-if="!connection">
        <p v-if="sourceBusy" class="notice" role="status">正在检查本机 LLBot 连接配置…</p>
        <label v-else-if="source?.found" class="qq-check-label">
          <input v-model="detected" type="checkbox" :disabled="!!busy" />
          <span>
            使用已检测的本机配置
            <small>
              {{ source.endpoint }} ·
              {{ source.tokenPresent ? '已检测到 Token，不在页面展示' : '未检测到 Token' }}
            </small>
          </span>
        </label>
        <form class="qq-connect-form" @submit.prevent="connect">
          <label v-if="!detected">
            本机 HTTP 地址
            <input
              v-model="endpoint"
              aria-label="LLBot HTTP 地址"
              placeholder="http://127.0.0.1:3000"
              type="url"
              maxlength="200"
              autocomplete="off"
              :disabled="!!busy"
              required
            />
          </label>
          <label v-if="!detected">
            Access Token（可选）
            <input
              ref="tokenInput"
              aria-label="LLBot Access Token"
              type="password"
              autocomplete="new-password"
              spellcheck="false"
              maxlength="4096"
              :disabled="!!busy"
              placeholder="仅交给本机后端，不回显、不导出"
            />
          </label>
          <button class="btn primary" :disabled="!!busy || sourceBusy || (!detected && !endpoint.trim())">
            <LoaderCircle v-if="busy === 'connect'" class="spin" />
            <ShieldCheck v-else />
            连接并核对登录
          </button>
        </form>
      </template>
      <div v-else class="qq-connection-verified">
        <span class="qq-status-pill">
          <ShieldCheck />
          本次登录核对通过
        </span>
        <strong>
          {{ connection.identity?.nickname || 'QQ 账号' }}
          <small>QQ {{ connection.identity?.userID }}</small>
        </strong>
        <div class="row">
          <button class="btn" :disabled="activeLock" @click="refreshGroups">
            <RefreshCw :class="{ spin: busy === 'groups' }" />
            重新核对与刷新群
          </button>
          <button class="btn" :disabled="activeLock" @click="disconnect">
            <Unplug />
            断开连接
          </button>
        </div>
      </div>
      <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    </section>

    <section v-if="connection" class="panel qq-selection-card">
      <div class="qq-section-heading">
        <div>
          <h2>
            <UsersRound />
            选择要读取的QQ群
          </h2>
          <p>
            已选 {{ qqCount(selected.length) }} 个群 · 未拉取 {{ qqCount(fetchCounts.unfetched) }} 个 · 已拉取
            {{ qqCount(fetchCounts.fetched) }} 个；未拉取的新群优先排在前面，下次可直接只选未拉取。
          </p>
        </div>
      </div>
      <div class="qq-group-toolbar">
        <div class="qq-group-tabs" role="tablist" aria-label="按拉取状态筛选QQ群">
          <button
            type="button"
            class="qq-group-tab"
            :aria-selected="groupFetchFilter === 'all'"
            :disabled="activeLock"
            @click="groupFetchFilter = 'all'"
          >
            全部
            <small>{{ qqCount(fetchCounts.total) }}</small>
          </button>
          <button
            type="button"
            class="qq-group-tab"
            :aria-selected="groupFetchFilter === 'unfetched'"
            :disabled="activeLock"
            @click="groupFetchFilter = 'unfetched'"
          >
            未拉取
            <small>{{ qqCount(fetchCounts.unfetched) }}</small>
          </button>
          <button
            type="button"
            class="qq-group-tab"
            :aria-selected="groupFetchFilter === 'fetched'"
            :disabled="activeLock"
            @click="groupFetchFilter = 'fetched'"
          >
            已拉取
            <small>{{ qqCount(fetchCounts.fetched) }}</small>
          </button>
        </div>
        <div class="qq-group-quick-actions">
          <button
            type="button"
            class="btn qq-pick-unfetched"
            :disabled="activeLock || !fetchCounts.unfetched"
            @click="selectOnlyUnfetched"
          >
            只选未拉取 ({{ qqCount(fetchCounts.unfetched) }})
          </button>
          <button
            v-if="selected.length"
            type="button"
            class="link subdued"
            :disabled="activeLock"
            @click="clearSelectedGroups"
          >
            清空已选
          </button>
        </div>
      </div>
      <div class="qq-group-find find">
        <Search />
        <input
          v-model="groupQuery"
          aria-label="搜索QQ群名称或群号"
          placeholder="搜索群名称或群号"
          maxlength="128"
          :disabled="activeLock"
        />
        <button
          v-if="groupQuery"
          class="ico"
          aria-label="清空QQ群搜索"
          :disabled="activeLock"
          @click="groupQuery = ''"
        >
          <X />
        </button>
      </div>
      <div v-if="visibleGroups.length" class="qq-group-list">
        <label class="qq-group-select-all">
          <input
            type="checkbox"
            aria-label="全选当前可见QQ群"
            :checked="selection.all"
            :indeterminate="selection.partial"
            :disabled="activeLock"
            @change="toggleVisible"
          />
          当前可见 {{ qqCount(visibleGroups.length) }} 个群
        </label>
        <label
          v-for="group in visibleGroups"
          :key="group.groupID"
          class="qq-group-row"
          :class="{ 'is-fetched': !!group.fetched }"
        >
          <input
            v-model="selected"
            :value="String(group.groupID)"
            type="checkbox"
            :aria-label="'选择QQ群 ' + group.groupID"
            :disabled="activeLock"
          />
          <span>
            <span class="qq-group-title-line">
              <strong>{{ group.name || '未命名群' }}</strong>
              <span class="qq-group-badge" :class="group.fetched ? 'fetched' : 'unfetched'">
                {{ group.fetched ? '已拉取' : '未拉取' }}
              </span>
            </span>
            <small>
              群号 {{ group.groupID }}
              <template v-if="group.fetched">
                · 已入库 {{ qqCount(group.savedCount || 0) }} 人
                <template v-if="group.fetchedAt"> · {{ localDate(group.fetchedAt, true) }}</template>
              </template>
            </small>
          </span>
          <small v-if="group.memberCount !== undefined">{{ qqCount(group.memberCount) }} 人</small>
        </label>
      </div>
      <div v-else class="qq-empty">
        <UsersRound />
        <h3>
          {{
            groupQuery
              ? '没有匹配的QQ群'
              : groupFetchFilter === 'unfetched'
                ? '当前全部QQ群都已拉取'
                : groupFetchFilter === 'fetched'
                  ? '还没有拉取过的QQ群'
                  : '当前登录没有可用QQ群'
          }}
        </h3>
        <p>
          {{
            groupQuery
              ? '换个群名或群号试试。'
              : groupFetchFilter === 'unfetched'
                ? '新加群后点上方「重新核对与刷新群」，新群会自动出现在「未拉取」里；如需补拉旧群成员可切回「已拉取」。'
                : groupFetchFilter === 'fetched'
                  ? '勾选群并点击下方「拉取并保存客户」后，拉取过的群会自动归类到这里。'
                  : '请确认 LLBot 已完成登录，再重新核对群列表。'
          }}
        </p>
      </div>
      <div class="qq-filter-options">
        <h3>
          <ListFilter />
          拉取后过滤
        </h3>
        <label class="qq-check-label">
          <input v-model="excludeAdmins" type="checkbox" :disabled="activeLock" />
          <span>
            跨所选群全局排除群主与管理员
            <small>在任意所选群具有该角色的 QQ，会从整个结果中排除。</small>
          </span>
        </label>
        <div class="qq-inline-checks">
          <label>
            <input v-model="skipSelf" type="checkbox" :disabled="activeLock" />
            排除当前登录 QQ
          </label>
          <label>
            <input v-model="skipBots" type="checkbox" :disabled="activeLock" />
            排除接口标记的机器人
          </label>
        </div>
      </div>
      <div class="qq-autosave-options">
        <label for="qq-customer-group">
          保存到客户分组
          <input
            id="qq-customer-group"
            v-model="customerGroup"
            aria-label="保存到客户分组"
            maxlength="24"
            :disabled="activeLock"
            placeholder="QQ群成员 · 最多24字符 / 80字节"
            aria-describedby="qq-autosave-help"
          />
        </label>
        <p id="qq-autosave-help">
          点击下方按钮即开始拉取，成功后将昵称、群名片、QQ号与来源群直接存入本机 SQLite 客户库。数字 QQ
          会补为 @qq.com 地址候选，邮箱尚未验证；这里只保存名单，不创建任务、不自动发信。
        </p>
        <p v-if="customerGroupProblem" class="error" role="alert">{{ customerGroupProblem }}</p>
      </div>
      <div class="qq-start-row">
        <p>
          一次最多选择 200
          个群。全部读取、过滤与身份复核成功后自动保存客户；失败或取消不写入。更改输入不会自动改变当前快照。
        </p>
        <button
          class="btn primary"
          :disabled="activeLock || !selected.length || selected.length > 200 || !!customerGroupProblem"
          @click="start"
        >
          <LoaderCircle v-if="busy === 'start'" class="spin" />
          <Download v-else />
          拉取并保存客户
        </button>
      </div>
    </section>

    <section v-if="job" class="panel qq-job-card" aria-label="QQ群成员拉取进度">
      <div class="qq-section-heading">
        <div>
          <h2>
            <LoaderCircle v-if="running" class="spin" />
            <Check v-else-if="snapshotReady" />
            <CircleAlert v-else />
            {{ saveReceipt ? '已保存到客户库' : qqRosterStates[job.state] || '正在核对进度' }}
          </h2>
          <p>
            已完成 {{ qqCount(job.completedGroups) }} / {{ qqCount(job.totalGroups) }} 个群 · 原始记录
            {{ qqCount(job.rawRows) }} 条
          </p>
        </div>
        <button v-if="running" class="btn" :disabled="!!busy || sourceBusy" @click="cancel">取消拉取</button>
      </div>
      <div class="qq-progress-stage">
        <div>
          <strong>群成员采集</strong>
          <span>{{ qqCount(job.completedGroups) }} / {{ qqCount(job.totalGroups) }} 个群</span>
        </div>
        <progress
          :value="progress"
          max="100"
          :aria-label="'群读取进度 ' + qqCount(job.completedGroups) + '/' + qqCount(job.totalGroups)"
        />
      </div>
      <p v-if="job.phase" class="qq-job-phase" role="status">当前阶段：{{ job.phase }}</p>
      <p v-if="job.options?.autoSaveCustomers" class="qq-frozen-options">
        本次保存分组：{{ job.options.customerGroup || 'QQ群成员' }} · 成功后自动入库
      </p>
      <p v-if="job.error" class="error" role="alert">{{ job.error }}</p>
      <p v-if="statusProblem" class="error" role="alert">
        {{ statusProblem }}
        <button class="link" @click="poll">重新核对进度</button>
      </p>
      <p v-for="warning in job.warnings || []" :key="warning" class="notice">{{ warning }}</p>
      <p v-if="job.state === 'cancelled' || job.state === 'failed'" class="notice">
        本次未完成，本轮未写入客户库。已有客户不受影响；可重新选择并拉取，未创建任务或发送邮件。
      </p>
    </section>

    <section v-if="saveReceipt" class="panel qq-customer-saved" aria-label="客户数据库保存回执">
      <div class="qq-section-heading">
        <div>
          <h2>
            <Database />
            已存入本机客户数据库
          </h2>
          <p>保存于 {{ localDate(saveReceipt.savedAt, true) }}，重启应用后仍可在客户管理查看。</p>
        </div>
        <button class="btn primary" @click="emit('go', 'customer')">
          <UsersRound />
          查看客户管理
        </button>
      </div>
      <dl class="qq-summary">
        <div>
          <dt>本次合格客户</dt>
          <dd>{{ qqCount(saveReceipt.total) }}</dd>
        </div>
        <div>
          <dt>新增客户</dt>
          <dd>{{ qqCount(saveReceipt.added) }}</dd>
        </div>
        <div>
          <dt>更新已有客户资料</dt>
          <dd>{{ qqCount(saveReceipt.updated) }}</dd>
        </div>
      </dl>
      <p class="notice">
        以上为本次保存数量，不是客户库总人数。重复提取更新资料、不重复建客户，也不删除已有客户；未创建任务、未发送邮件。
      </p>
    </section>
    <p v-else-if="snapshotReady && job.options?.autoSaveCustomers" class="warning" role="status">
      未取得完整的客户保存回执，请到客户管理刷新核对；不要仅凭预览判断已经入库。
      <button class="link" @click="emit('go', 'customer')">查看客户管理</button>
    </p>

    <section v-if="snapshotReady" class="qq-results" aria-label="QQ群成员快照预览">
      <dl class="qq-summary">
        <div>
          <dt>原始成员记录</dt>
          <dd>{{ qqCount(job.rawRows) }}</dd>
        </div>
        <div>
          <dt>去重后保留 QQ</dt>
          <dd>{{ qqCount(job.uniqueAccounts) }}</dd>
        </div>
        <div>
          <dt>按规则排除</dt>
          <dd>{{ qqCount(job.excludedAccounts) }}</dd>
        </div>
        <div>
          <dt>无效记录</dt>
          <dd>{{ qqCount(job.invalidRows) }}</dd>
        </div>
      </dl>
      <div class="qq-result-toolbar">
        <div>
          <h2>过滤后的完整快照</h2>
          <p>
            快照到期 {{ localDate(results?.expiresAt || job.expires) }} ·
            导出基于全部保留记录，不受下方搜索和分页影响。
          </p>
        </div>
        <div class="qq-export-actions">
          <button
            v-for="format in ['csv', 'txt', 'json']"
            :key="format"
            class="btn"
            :disabled="!!busy"
            @click="download(format)"
          >
            <Download />
            {{ format.toUpperCase() }}
          </button>
          <button class="btn primary" @click="emit('go', 'customer')">
            <UsersRound />
            查看客户管理
          </button>
        </div>
      </div>
      <p class="qq-candidate-note">
        <CircleAlert />
        数字 QQ 补成的 @qq.com 仅是地址候选，未验证邮箱是否存在、开通或能够收信。TXT 导出为 QQ
        号；这里不会自动发送邮件。
      </p>
      <div class="qq-results-find find">
        <Search />
        <input
          v-model="resultQuery"
          aria-label="搜索成员QQ或昵称"
          placeholder="搜索成员 QQ 或昵称"
          maxlength="128"
          @input="searchResults"
        />
      </div>
      <p v-if="resultProblem" class="error" role="alert">
        {{ resultProblem }}
        <button class="link" @click="loadResults(page)">重新读取</button>
      </p>
      <div class="panel qq-member-list" :aria-busy="resultBusy">
        <p v-if="resultBusy" class="qq-result-loading" role="status">
          <LoaderCircle class="spin" />
          正在读取快照…
        </p>
        <article v-for="member in results?.items || []" :key="member.qq" class="qq-member-row">
          <div>
            <strong>QQ {{ member.qq }}</strong>
            <small>{{ member.name || member.card || member.nickname || '未提供昵称' }}</small>
          </div>
          <div class="qq-member-groups">
            <span v-for="group in member.groups || []" :key="group.id" :title="'群号 ' + group.id">
              {{ group.name || group.id }}
            </span>
          </div>
          <div class="qq-email-candidate">
            <span>{{ member.emailCandidate || '无邮箱候选' }}</span>
            <small>地址候选 · 未验证</small>
          </div>
        </article>
        <div v-if="!resultBusy && !results?.items?.length" class="qq-empty">
          <UsersRound />
          <h3>{{ resultQuery ? '没有匹配的成员' : '没有符合过滤条件的成员' }}</h3>
          <p>搜索只检查当前快照，不会重新读取群成员。</p>
        </div>
        <footer v-if="results" class="qq-pagination">
          <span>共 {{ qqCount(results.total) }} 条 · 当前第 {{ page }} / {{ pages }} 页</span>
          <button
            class="ico"
            aria-label="上一页QQ成员"
            :disabled="resultBusy || page <= 1"
            @click="loadResults(page - 1)"
          >
            <ChevronLeft />
          </button>
          <button
            class="ico"
            aria-label="下一页QQ成员"
            :disabled="resultBusy || page >= pages"
            @click="loadResults(page + 1)"
          >
            <ChevronRight />
          </button>
        </footer>
      </div>
    </section>
    <p class="privacy">
      <ShieldCheck />
      连接核对和成员拉取不会发送 QQ
      消息、邮件或创建发送任务。切换页面会停止等待；仍在运行的拉取请返回后重新核对。
    </p>
  </section>
</template>
