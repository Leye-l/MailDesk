<script setup>
import { concurrentMap } from './concurrentWork'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  Plus,
  Search,
  X,
  ListTodo,
  Play,
  Pause,
  CircleStop,
  Trash2,
  Eye,
  RefreshCw,
  Users,
  Mail,
  FileText,
  LoaderCircle,
  ChevronLeft,
  ChevronRight,
  ShieldCheck,
  AlertTriangle,
  Shuffle,
  Clock,
} from '@lucide/vue'
import { api, localDate, notify } from './api'
import { clean } from './mailFormat'
import Modal from './Modal.vue'
import SelectMenu from './SelectMenu.vue'
import { namedMenuOptions, sourceGroupMenuOptions, templateMenuOptions } from './dropdownOptions'
import {
  taskStateNames,
  taskDeliveryNames,
  taskCounts,
  taskFormIssue,
  taskLevelOrders,
  taskSentPolicies,
  defaultTaskPacing,
  taskPacingPresets,
  taskRuleSummary,
  taskAudiencePlan,
  taskPacingLabel,
  taskPacingShortLabel,
  taskEstimatedDuration,
  normalizeDelayMs,
} from './taskFormat'
import { taskStatusFilters } from './listWorkspace'
import './task-management.css'
import EmailHTMLPreview from './EmailHTMLPreview.vue'
import { taskTemplateReadiness, emailTemplateEntry } from './emailTemplate'
import {
  sourceQQGroups,
  sourceQQGroupName,
  sourceQQGroupLabel,
  validSourceQQGroupID,
  taskSourceQQGroup,
  frozenSourceQQGroup,
} from './sourceQQGroups'

const props = defineProps({ params: Object })
const emit = defineEmits(['go'])
const rows = ref([]),
  total = ref(0),
  page = ref(1),
  loading = ref(true),
  issue = ref('')
const query = ref(props.params?.query || ''),
  status = ref(''),
  hasLoaded = ref(false),
  mode = ref(''),
  chosen = ref(null),
  detail = ref(null)
const busy = ref(false),
  detailLoading = ref(false),
  problem = ref(''),
  formLoading = ref(false)
const templates = ref([]),
  customers = ref([]),
  groups = ref([]),
  sourceGroups = ref([])
const customerTotal = ref(0),
  customerPage = ref(1),
  customerQuery = ref(''),
  customerLoading = ref(false),
  customerReady = ref(false),
  eligibleSenderCount = ref(null),
  audienceProblem = ref(''),
  selectionNotice = ref(''),
  customerPageSize = ref(20)
const selectedCustomers = ref({}),
  resourceLimited = ref(false),
  acknowledged = ref(false)
const createUncertain = ref(false)
const createKey = ref('')
const pendingLeave = ref(null),
  initialForm = ref('')
const form = reactive({
  Name: '',
  UseAllAvailableSenders: true,
  LevelOrder: 'level_desc',
  SentPolicy: 'unsent',
  TemplateID: 0,
  RandomTemplateMode: false,
  RandomUseAllReady: true,
  TemplateIDs: [],
  Concurrency: 1,
  DelayMinSec: defaultTaskPacing.minSec,
  DelayMaxSec: defaultTaskPacing.maxSec,
  Goal: 0,
  TargetMode: 'all',
  CustomerGroup: '',
  SourceQQGroupID: '',
  ProbeEmail: '',
})
const probeEmail = computed(() => form.ProbeEmail.trim())
const delayMinMs = computed(() => {
  const n = normalizeDelayMs(form.DelayMinSec)
  return Number.isFinite(n) && n >= 0 ? n : 0
})
const delayMaxMs = computed(() => {
  const n = normalizeDelayMs(form.DelayMaxSec)
  return Number.isFinite(n) && n >= 0 ? n : 0
})
const formPacingLabel = computed(() => taskPacingLabel(delayMinMs.value, delayMaxMs.value))
const formPacingDuration = computed(() =>
  taskEstimatedDuration(
    (plannedCount.value || 0) + (probeEmail.value ? 1 : 0),
    delayMinMs.value,
    delayMaxMs.value,
  ),
)
function applyPacingPreset(preset) {
  form.DelayMinSec = preset.minSec
  form.DelayMaxSec = preset.maxSec
}
function isActivePacingPreset(preset) {
  return (
    normalizeDelayMs(form.DelayMinSec) === Math.round(preset.minSec * 1000) &&
    normalizeDelayMs(form.DelayMaxSec) === Math.round(preset.maxSec * 1000)
  )
}
const selectedTemplate = computed(() => templates.value.find((r) => r.ID === Number(form.TemplateID)))
const templateOptions = computed(() => templateMenuOptions(templates.value))
const templateReadinessList = computed(() =>
  templates.value.map((t) => {
    const check = taskTemplateReadiness(t)
    return { item: t, ready: !check.issue, issue: check.issue }
  }),
)
const readyRandomTemplates = computed(() => templateReadinessList.value.filter((entry) => entry.ready))
const customerGroupOptions = computed(() => namedMenuOptions(groups.value))
const sourceGroupOptions = computed(() => sourceGroupMenuOptions(sourceGroups.value, form.SourceQQGroupID))

const templateState = computed(() =>
  form.RandomTemplateMode ? { issue: '', parameters: {} } : taskTemplateReadiness(selectedTemplate.value),
)
function configureSelectedTemplate() {
  if (selectedTemplate.value) leaveForm('write', emailTemplateEntry(selectedTemplate.value))
}
function toggleRandomTemplateID(id, checked) {
  const next = new Set(form.TemplateIDs)
  if (checked) next.add(id)
  else next.delete(id)
  form.TemplateIDs = [...next]
}
const customerIDs = computed(() => Object.keys(selectedCustomers.value).map(Number))
function formSnapshot() {
  return JSON.stringify([form, [...customerIDs.value].sort((a, b) => a - b)])
}
const unsavedForm = computed(
  () =>
    mode.value === 'create' &&
    !formLoading.value &&
    (createUncertain.value || initialForm.value !== formSnapshot()),
)
function guardUnload(event) {
  if (!unsavedForm.value) return
  event.preventDefault()
  event.returnValue = ''
}
const filtered = computed(() => !!(query.value.trim() || status.value))
const active = (task) => ['running', 'pausing', 'cancelling'].includes(task?.state)
const resumable = (task) => ['paused', 'interrupted'].includes(task?.state) && Number(task?.pending) > 0
const failureCount = (task) => taskCounts(task).failed
const targetCount = computed(() =>
  customerReady.value
    ? form.TargetMode === 'selected'
      ? customerIDs.value.length
      : customerTotal.value
    : null,
)
const audiencePlan = computed(() => taskAudiencePlan(form.Goal, targetCount.value))
const plannedCount = computed(() => audiencePlan.value.planned)
const liveRules = computed(() =>
  taskRuleSummary({ levelOrder: form.LevelOrder, sentPolicy: form.SentPolicy }),
)
const formIssue = computed(() =>
  taskFormIssue({
    ...form,
    ReadyRandomTemplateCount: readyRandomTemplates.value.length,
    CustomerIDs: customerIDs.value,
    EligibleSenderCount: eligibleSenderCount.value,
    SourceQQGroups: sourceGroups.value,
    EligibleCustomerCount: targetCount.value,
  }),
)
const pages = computed(() => Math.max(1, Math.ceil(total.value / 10)))
const detailPages = computed(() =>
  Math.max(1, Math.ceil((detail.value?.total || 0) / (detail.value?.pageSize || 20))),
)
let listController,
  detailController,
  formController,
  customerController,
  timer,
  searchTimer,
  customerTimer,
  disposed = false

function schedulePoll() {
  clearTimeout(timer)
  if (
    disposed ||
    document.hidden ||
    loading.value ||
    (!rows.value.some(active) && !active(detail.value?.task))
  )
    return
  timer = setTimeout(async () => {
    await load(page.value, true)
    if (['detail', 'review'].includes(mode.value) && chosen.value)
      await loadDetail(chosen.value.ID || chosen.value.id, detail.value?.page || 1, true)
    schedulePoll()
  }, 2000)
}
async function load(nextPage = 1, quiet = false) {
  clearTimeout(searchTimer)
  listController?.abort()
  const controller = (listController = new AbortController())
  if (!quiet) loading.value = true
  if (!quiet) issue.value = ''
  try {
    const data = await api(
      'tasksList',
      { Task: { Query: query.value.trim(), Status: status.value, Page: nextPage } },
      controller.signal,
    )
    if (controller !== listController || disposed) return
    rows.value = data.items || []
    total.value = data.total || 0
    page.value = data.page || nextPage
    issue.value = ''
    hasLoaded.value = true
  } catch (error) {
    if (error.name !== 'AbortError' && controller === listController) issue.value = error.message
  } finally {
    if (controller === listController) loading.value = false
    schedulePoll()
  }
}
function searchTasks() {
  clearTimeout(searchTimer)
  clearTimeout(timer)
  listController?.abort()
  listController = null
  loading.value = true
  searchTimer = setTimeout(() => load(), 220)
}
function clearSearch() {
  clearTimeout(searchTimer)
  query.value = ''
  load()
}
function resetFilters() {
  clearTimeout(searchTimer)
  query.value = ''
  status.value = ''
  load()
}
function statusChanged() {
  clearTimeout(searchTimer)
  load()
}
async function loadDetail(id, nextPage = 1, quiet = false) {
  detailController?.abort()
  const controller = (detailController = new AbortController())
  if (!quiet) detailLoading.value = true
  try {
    const data = await api('taskDetail', { Task: { ID: id, Page: nextPage } }, controller.signal)
    if (controller !== detailController || disposed) return
    detail.value = data
    chosen.value = data.task
  } catch (error) {
    if (error.name !== 'AbortError') problem.value = error.message
  } finally {
    if (controller === detailController) detailLoading.value = false
  }
}
async function openDetail(task, review = false) {
  if (loading.value || busy.value) return
  chosen.value = task
  detail.value = null
  acknowledged.value = false
  problem.value = ''
  mode.value = review ? 'review' : 'detail'
  await loadDetail(task.id)
}
function close() {
  if (busy.value) return
  if (unsavedForm.value) {
    pendingLeave.value = { close: true }
    return
  }
  closeNow()
}
function closeNow() {
  pendingLeave.value = null
  mode.value = ''
  chosen.value = null
  detail.value = null
  problem.value = ''
  detailController?.abort()
  formController?.abort()
  customerController?.abort()
  clearTimeout(customerTimer)
}
function leaveForm(view, params = {}) {
  if (busy.value) return
  if (unsavedForm.value) {
    pendingLeave.value = { view, params }
    return
  }
  closeNow()
  emit('go', view, params)
}
function discardForm() {
  const target = pendingLeave.value
  closeNow()
  if (target?.view) emit('go', target.view, target.params)
}
async function allItems(kind, signal) {
  const first = await api('list', { Item: { Kind: kind }, Page: 1 }, signal)
  if (first.total > 1000) resourceLimited.value = true
  const items = [...(first.items || [])],
    login = { ...(first.sessions || {}) }
  const pages = Array.from(
    { length: Math.max(0, Math.min(100, Math.ceil((first.total || 0) / 10)) - 1) },
    (_, n) => n + 2,
  )
  const remaining = await concurrentMap(
    pages,
    (p) => api('list', { Item: { Kind: kind }, Page: p }, signal),
    { signal },
  )
  for (const next of remaining) {
    if (next.total !== first.total) throw Error('资源列表在读取期间变化，请重新打开任务表单')
    items.push(...(next.items || []))
    Object.assign(login, next.sessions || {})
  }
  return { items, sessions: login }
}
function audienceRequest(nextPage = 1, selectedIDs = null) {
  return {
    AllCustomers:
      selectedIDs === null &&
      !(form.TargetMode === 'sourceQQ' && !validSourceQQGroupID(form.SourceQQGroupID)),
    CustomerGroup: selectedIDs === null && form.TargetMode === 'group' ? form.CustomerGroup : '',
    CustomerIDs: selectedIDs || [],
    SourceQQGroupID: taskSourceQQGroup(form),
    LevelOrder: form.LevelOrder,
    SentPolicy: form.SentPolicy,
    UseAllAvailableSenders: true,
    Query: selectedIDs === null && form.TargetMode === 'selected' ? customerQuery.value.trim() : '',
    Page: nextPage,
    PageSize: 20,
  }
}
async function loadCustomers(nextPage = 1) {
  clearTimeout(customerTimer)
  customerController?.abort()
  const controller = (customerController = new AbortController())
  customerLoading.value = true
  customerReady.value = false
  audienceProblem.value = ''
  try {
    const data = await api('taskAudiencePreview', { Task: audienceRequest(nextPage) }, controller.signal)
    if (controller !== customerController || disposed) return
    if (
      !Number.isSafeInteger(data.eligibleSenderCount) ||
      data.eligibleSenderCount < 0 ||
      !Number.isSafeInteger(data.eligibleTotal ?? data.total) ||
      (data.eligibleTotal ?? data.total) < 0
    )
      throw Error('规则预览未返回完整计数，请重试核对')
    customers.value = data.items || []
    customerTotal.value = data.eligibleTotal ?? data.total
    customerPage.value = data.page || nextPage
    customerPageSize.value = data.pageSize || 20
    groups.value = data.groups || []
    sourceGroups.value = sourceQQGroups(data.sourceQQGroups)
    eligibleSenderCount.value = data.eligibleSenderCount
    if (form.Concurrency === 1 && data.eligibleSenderCount > 1 && initialForm.value === '') {
      form.Concurrency = Math.min(10, data.eligibleSenderCount)
    }
    customerReady.value = form.TargetMode !== 'sourceQQ' || validSourceQQGroupID(form.SourceQQGroupID)
  } catch (error) {
    if (error.name !== 'AbortError' && controller === customerController)
      audienceProblem.value = error.message
  } finally {
    if (controller === customerController) customerLoading.value = false
  }
}
function searchCustomers() {
  clearTimeout(customerTimer)
  customerController?.abort()
  customerController = null
  customerLoading.value = true
  customerReady.value = false
  customerTimer = setTimeout(() => loadCustomers(), 220)
}
function targetChanged() {
  const hadSelection = customerIDs.value.length > 0
  selectedCustomers.value = {}
  selectionNotice.value = hadSelection ? '规则或目标范围已变化，原手动选择已清空，请按当前规则重新选择。' : ''
  customerQuery.value = ''
  loadCustomers()
}
function toggleCustomer(row, checked) {
  if (customerLoading.value || !customerReady.value) return
  const selected = { ...selectedCustomers.value }
  if (checked) selected[row.id] = row
  else delete selected[row.id]
  selectedCustomers.value = selected
}
async function validateSeed(ids, signal) {
  const accepted = {}
  const readPage = (nextPage) =>
    api(
      'taskAudiencePreview',
      {
        Task: { ...audienceRequest(nextPage, ids), PageSize: 100 },
      },
      signal,
    )
  const first = await readPage(1)
  const expected = first.total || 0
  const seedPages = Array.from(
    { length: Math.max(0, Math.min(100, Math.ceil(expected / (first.pageSize || 100))) - 1) },
    (_, n) => n + 2,
  )
  const dataPages = [first, ...(await concurrentMap(seedPages, readPage, { signal }))]
  for (const data of dataPages) {
    if (data.total !== first.total) throw Error('客户规则结果在读取期间变化，请重新核对选择')
    for (const customer of data.items || []) accepted[customer.id] = customer
  }
  if (signal?.aborted || disposed) return
  selectedCustomers.value = accepted
  const removed = ids.length - Object.keys(accepted).length
  if (removed > 0)
    selectionNotice.value = `预选中有 ${removed} 位客户不符合当前规则，已排除；请核对余下选择。`
}
async function createForm(seed = [], sourceID = '') {
  mode.value = 'create'
  pendingLeave.value = null
  problem.value = ''
  formLoading.value = true
  resourceLimited.value = false
  const seedIDs = [...new Set((Array.isArray(seed) ? seed : []).map(Number))].filter(
    (id) => Number.isSafeInteger(id) && id > 0,
  )
  selectedCustomers.value = {}
  selectionNotice.value = ''
  audienceProblem.value = ''
  customerReady.value = false
  eligibleSenderCount.value = null
  initialForm.value = ''
  createUncertain.value = false
  createKey.value = crypto.randomUUID()
  customerQuery.value = ''
  Object.assign(form, {
    Name: '',
    UseAllAvailableSenders: true,
    LevelOrder: 'level_desc',
    SentPolicy: 'unsent',
    TemplateID: 0,
    RandomTemplateMode: false,
    RandomUseAllReady: true,
    TemplateIDs: [],
    Concurrency: 1,
    DelayMinSec: defaultTaskPacing.minSec,
    DelayMaxSec: defaultTaskPacing.maxSec,
    Goal: 0,
    TargetMode: sourceID ? 'sourceQQ' : seedIDs.length ? 'selected' : 'all',
    CustomerGroup: '',
    SourceQQGroupID: sourceID,
    ProbeEmail: '',
  })
  formController?.abort()
  const controller = (formController = new AbortController())
  try {
    const content = await allItems('template', controller.signal)
    if (controller !== formController || disposed) return
    templates.value = content.items
    if (seedIDs.length && !sourceID) await validateSeed(seedIDs, controller.signal)
    if (controller !== formController || disposed) return
    await loadCustomers()
  } catch (error) {
    if (error.name !== 'AbortError') problem.value = error.message
  } finally {
    if (controller === formController) {
      initialForm.value = formSnapshot()
      formLoading.value = false
    }
  }
}
watch(
  () => form.TemplateID,
  (id) => {
    if (!id || form.Name.trim() || mode.value !== 'create') return
    const tmpl = templates.value.find((item) => item.ID === id)
    if (!tmpl) return
    const now = new Date()
    const mm = String(now.getMonth() + 1).padStart(2, '0')
    const dd = String(now.getDate()).padStart(2, '0')
    const base = (tmpl.Label || tmpl.Subject || '群发任务').trim()
    form.Name = `${mm}-${dd} · ${base}`.slice(0, 60)
  },
)
watch(
  () => form.RandomTemplateMode,
  (randomOn) => {
    if (!randomOn || form.Name.trim() || mode.value !== 'create') return
    const now = new Date()
    const mm = String(now.getMonth() + 1).padStart(2, '0')
    const dd = String(now.getDate()).padStart(2, '0')
    form.Name = `${mm}-${dd} · 随机模板群发`.slice(0, 60)
  },
)
async function createTask(autoStart = false) {
  if (busy.value || createUncertain.value || customerLoading.value || !customerReady.value) return
  problem.value = formIssue.value || audienceProblem.value
  if (!problem.value && templateState.value?.issue) problem.value = templateState.value.issue
  if (problem.value) return
  busy.value = true
  let submitted = false
  try {
    const before = await api('taskAudiencePreview', {
      Task: {
        ...audienceRequest(1, form.TargetMode === 'selected' ? customerIDs.value : null),
        Query: '',
        Goal: Number(form.Goal),
      },
    })
    eligibleSenderCount.value = before.eligibleSenderCount
    const expected = before.eligibleTotal ?? before.total
    if (expected !== targetCount.value || before.total !== plannedCount.value) {
      if (form.TargetMode === 'selected') {
        await validateSeed(customerIDs.value)
      }
      await loadCustomers()
      problem.value = '客户或排队状态已变化，已重新核对规则；请检查预计人数后再创建。'
      return
    }
    problem.value = formIssue.value
    if (problem.value) return
    const template = selectedTemplate.value
    submitted = true
    const templateSpec = form.RandomTemplateMode
      ? {
          RandomTemplateMode: true,
          TemplateIDs: form.RandomUseAllReady ? [] : form.TemplateIDs,
        }
      : {
          TemplateID: template.ID,
          TemplateUpdated: template.Updated,
          ...templateState.value.parameters,
        }
    const created = await api('taskCreate', {
      Task: {
        CreateKey: createKey.value,
        Name: form.Name.trim(),
        UseAllAvailableSenders: true,
        LevelOrder: form.LevelOrder,
        SentPolicy: form.SentPolicy,
        ...templateSpec,
        Concurrency: Number(form.Concurrency),
        Goal: Number(form.Goal),
        AllCustomers: form.TargetMode !== 'selected',
        CustomerGroup: form.TargetMode === 'group' ? form.CustomerGroup : '',
        SourceQQGroupID: taskSourceQQGroup(form),
        CustomerIDs: form.TargetMode === 'selected' ? customerIDs.value : [],
        ...(probeEmail.value ? { ProbeEmail: probeEmail.value } : {}),
        ...(delayMaxMs.value > 0
          ? { DelayMinMs: delayMinMs.value, DelayMaxMs: delayMaxMs.value }
          : {}),
      },
    })
    const task = created.task || created
    if (autoStart) {
      try {
        const started = await api('taskStart', {
          Task: { ID: task.id, Updated: task.updated, Confirm: true },
        })
        const activeTask = started.task || started
        notify('任务已创建并立即启动，进度会自动更新')
        await load()
        busy.value = false
        await openDetail(activeTask, false)
        return
      } catch (startErr) {
        notify('任务已创建但未自动启动：' + startErr.message, 'error')
      }
    } else {
      notify('任务已保存为待启动草稿')
    }
    await load()
    busy.value = false
    await openDetail(task, !autoStart)
  } catch (error) {
    createUncertain.value = submitted && !!error.uncertain
    problem.value = !submitted
      ? '创建前未能核对规则，请重试核对当前客户与可用邮箱。' + error.message
      : error.uncertain
        ? '未收到创建回执，请关闭后刷新任务列表核对，不要重复创建。'
        : error.message
  } finally {
    busy.value = false
  }
}
async function command(op, task, confirmation = false) {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    const result = await api(op, {
      Task: { ID: task.id, Updated: task.updated, ...(confirmation ? { Confirm: true } : {}) },
    })
    if (op === 'taskDelete') {
      mode.value = ''
      chosen.value = null
      detail.value = null
      notify('任务已删除，不影响已提交邮件')
    } else {
      chosen.value = result.task || result
      mode.value = 'detail'
      await loadDetail(task.id)
      notify(
        op === 'taskStart' || op === 'taskResume'
          ? '任务已启动，进度会自动更新'
          : op === 'taskPause'
            ? '已请求暂停；正在提交的邮件将完成核对'
            : '已请求取消；尚未领取的客户不会继续发送',
      )
    }
    await load(page.value)
  } catch (error) {
    problem.value = error.uncertain
      ? '连接中断，操作结果待核对。请刷新任务列表，不要重复启动或重新创建任务。'
      : error.message
    await load(page.value, true)
    if (task.id) await loadDetail(task.id, detail.value?.page || 1, true)
  } finally {
    busy.value = false
    schedulePoll()
  }
}
function askAction(task, next) {
  chosen.value = task
  problem.value = ''
  mode.value = next
}
function showReview() {
  acknowledged.value = false
  mode.value = 'review'
}
function visibilityChanged() {
  clearTimeout(timer)
  if (!document.hidden) load(page.value, true)
}
onMounted(() => {
  window.addEventListener('beforeunload', guardUnload)
  document.addEventListener('visibilitychange', visibilityChanged)
  load()
  if (props.params?.SourceQQGroupID) createForm([], props.params.SourceQQGroupID)
  else if (props.params?.CustomerIDs?.length) createForm(props.params.CustomerIDs)
})
onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', guardUnload)
  disposed = true
  for (const controller of [listController, detailController, formController, customerController])
    controller?.abort()
  clearTimeout(timer)
  clearTimeout(searchTimer)
  clearTimeout(customerTimer)
  document.removeEventListener('visibilitychange', visibilityChanged)
})
</script>

<template>
  <section class="task-workspace" aria-label="邮件发送任务管理">
    <div class="task-intro">
      <div>
        <span class="task-eyebrow">安排一批邮件，逐封核对结果</span>
        <p>设置客户规则与模板，默认使用全部可用邮箱；先保存任务，明确确认后才会发送。</p>
      </div>
      <span class="task-local">
        <ShieldCheck />
        本机队列
      </span>
    </div>
    <div class="task-toolbar">
      <div class="find task-search">
        <Search />
        <input
          v-model="query"
          aria-label="搜索发送任务"
          placeholder="搜索任务名称"
          maxlength="128"
          @input="searchTasks"
        />
        <button v-if="query" class="ico" aria-label="清空任务搜索" @click="clearSearch"><X /></button>
      </div>
      <div class="task-status-filter">
        <span>任务状态</span>
        <SelectMenu
          label="筛选发送任务状态"
          v-model="status"
          :options="taskStatusFilters"
          @change="statusChanged"
        />
      </div>
      <div class="row">
        <button class="btn" @click="load(page)" :disabled="loading">
          <RefreshCw :class="{ spin: loading }" />
          刷新任务
        </button>
        <button class="btn primary" @click="createForm">
          <Plus />
          新建发送任务
        </button>
      </div>
    </div>
    <div class="task-result-summary" aria-live="polite" aria-atomic="true">
      <span v-if="hasLoaded">
        {{ filtered ? '匹配' : '共' }}
        <strong>{{ total }}</strong>
        个任务
        <template v-if="status">· {{ taskStateNames[status] }}</template>
      </span>
      <button v-if="filtered" class="link" @click="resetFilters">清除任务筛选</button>
    </div>
    <p v-if="issue" class="error" role="alert">
      {{ issue }}
      <button class="link" @click="load(page)">重试</button>
    </p>
    <div
      v-if="loading"
      class="task-load-state"
      :class="{ initial: !hasLoaded }"
      role="status"
      aria-live="polite"
    >
      <LoaderCircle class="spin" />
      <span>{{ hasLoaded ? '正在更新任务列表，完成后可继续操作…' : '正在读取发送任务…' }}</span>
    </div>
    <div v-if="rows.length" class="task-list" :class="{ 'is-updating': loading }" :aria-busy="loading">
      <article v-for="task in rows" :key="task.id" class="panel task-card">
        <div class="task-card-head">
          <button class="plain task-name" :disabled="loading || busy" @click="openDetail(task)">
            <h2>{{ task.name }}</h2>
            <span>{{ task.subject }}</span>
          </button>
          <span class="task-state" :data-state="task.state">
            {{ taskStateNames[task.state] || task.state }}
          </span>
        </div>
        <div class="task-card-context">
          <span>
            <Users />
            {{ task.total }} 位客户
          </span>
          <span>
            <Mail />
            {{ task.senders?.length || 0 }} 个发件邮箱
          </span>
          <span>并发 {{ task.concurrency }}</span>
          <span
            v-if="task.delayMaxMs > 0"
            class="task-pacing-meta"
            :title="taskPacingLabel(task.delayMinMs, task.delayMaxMs)"
          >
            <Clock />
            {{ taskPacingShortLabel(task.delayMinMs, task.delayMaxMs) }}
          </span>
          <span>{{ localDate(task.created, true) }}</span>
          <span
            v-if="frozenSourceQQGroup(task.rules)"
            class="task-source-qq"
            :title="sourceQQGroupLabel(frozenSourceQQGroup(task.rules))"
          >
            来源群：{{ sourceQQGroupName(frozenSourceQQGroup(task.rules)) }} ·
            {{ task.rules.sourceQQGroupID }}
          </span>
          <span
            v-if="task.randomTemplateMode"
            class="task-random-pool-badge"
            :title="(task.randomTemplateNames || []).join('、')"
          >
            <Shuffle />
            随机模板池 · {{ task.randomTemplateCount }} 个模板
          </span>
          <span
            v-if="task.probeEmail"
            class="task-probe-meta"
            :title="`检测邮箱 ${task.probeEmail}，已随机插入发送列表第 ${task.probePosition} 位`"
          >
            检测邮箱：{{ task.probeEmail }}（第 {{ task.probePosition }} 位）
          </span>
        </div>
        <div
          class="task-progress-track"
          role="progressbar"
          :aria-label="task.name + ' 任务进度'"
          :aria-valuenow="taskCounts(task).percent"
          aria-valuemin="0"
          aria-valuemax="100"
        >
          <span :style="{ width: taskCounts(task).percent + '%' }"></span>
        </div>
        <div class="task-card-counts">
          <span>
            <strong>{{ task.accepted || 0 }}</strong>
            已接受
          </span>
          <span>
            <strong>{{ failureCount(task) }}</strong>
            未接受
          </span>
          <span :class="{ bad: task.unknown }">
            <strong>{{ task.unknown || 0 }}</strong>
            待核对
          </span>
          <span class="task-count-remaining">{{ taskCounts(task).done }} / {{ task.total }}</span>
        </div>
        <p v-if="task.note" class="task-note">{{ task.note }}</p>
        <div class="task-card-actions">
          <button class="btn" :disabled="loading || busy" @click="openDetail(task)">
            <Eye />
            查看明细
          </button>
          <button
            v-if="task.state === 'draft'"
            class="btn primary"
            :disabled="loading || busy"
            @click="openDetail(task, true)"
          >
            <Play />
            预览并启动
          </button>
          <button
            v-if="resumable(task)"
            class="btn primary"
            :disabled="loading || busy"
            @click="openDetail(task, true)"
          >
            <Play />
            核对并继续
          </button>
          <button
            v-if="task.state === 'running'"
            class="btn"
            :disabled="loading || busy"
            @click="askAction(task, 'pause')"
          >
            <Pause />
            暂停
          </button>
          <button
            v-if="['draft', 'running', 'paused', 'interrupted'].includes(task.state)"
            class="link bad"
            :disabled="loading || busy"
            @click="askAction(task, 'cancel')"
          >
            取消任务
          </button>
          <button
            v-if="!active(task)"
            class="ico"
            :aria-label="'删除任务 ' + task.name"
            :disabled="loading || busy"
            @click="askAction(task, 'delete')"
          >
            <Trash2 />
          </button>
        </div>
      </article>
    </div>
    <div v-else-if="!loading && !issue" class="empty panel task-empty">
      <ListTodo />
      <h3>{{ filtered ? '没有匹配的任务' : '还没有发送任务' }}</h3>
      <p>
        {{
          filtered
            ? '试试其他任务名称或状态，也可以清除条件查看全部任务。'
            : '先在客户页面保存名单，再设置等级顺序、重发规则、邮件模板和并发数。'
        }}
      </p>
      <button v-if="filtered" class="btn primary" @click="resetFilters">清除筛选</button>
      <button v-else class="btn primary" @click="createForm">
        <Plus />
        创建第一个任务
      </button>
      <button v-if="!filtered" class="link" @click="emit('go', 'customer')">前往客户管理</button>
    </div>
    <div v-if="total" class="task-pagination">
      <span>共 {{ total }} 个任务 · 第 {{ page }} / {{ pages }} 页</span>
      <div>
        <button class="ico" aria-label="上一页任务" :disabled="loading || page <= 1" @click="load(page - 1)">
          <ChevronLeft />
        </button>
        <button
          class="ico"
          aria-label="下一页任务"
          :disabled="loading || page >= pages"
          @click="load(page + 1)"
        >
          <ChevronRight />
        </button>
      </div>
    </div>
    <p class="privacy task-privacy">
      <ShieldCheck />
      已接受只表示服务商接受提交。待核对、失败或限流结果不会自动重试；暂停和取消不能撤回已提交邮件。
    </p>
  </section>

  <Modal v-if="mode === 'create'" title="新建发送任务" wide :locked="busy" @close="close">
    <p v-if="formLoading" class="notice" role="status">
      <LoaderCircle class="spin" />
      正在核对本机可用邮箱、客户规则和模板…
    </p>
    <form v-else id="task-create-form" class="task-form" :inert="busy" @submit.prevent="createTask(true)">
      <label class="task-field">
        任务名称
        <input
          v-model="form.Name"
          maxlength="60"
          autocomplete="off"
          placeholder="例如：12 月客户进度通知"
          required
        />
      </label>
      <fieldset class="task-fieldset">
        <legend>
          <Mail />
          发件邮箱
          <small>每个邮箱同一时刻只提交一封</small>
        </legend>
        <div class="task-sender-summary" role="status">
          <strong>全部可用邮箱（{{ customerReady ? eligibleSenderCount : '核对中' }}个）</strong>
          <p>按本机授权状态核对，创建时自动冻结可用邮箱；运行前仍会复核，当前可用不代表一定提交成功。</p>
        </div>
        <p v-if="customerReady && !eligibleSenderCount" class="warning">
          当前没有可用发件邮箱，请先到邮箱管理核对授权。
        </p>
        <p v-else-if="customerReady && eligibleSenderCount > 10000" class="warning">
          单个任务最多使用 10000 个可用发件邮箱，请先到邮箱管理整理；不会静默截取。
        </p>
        <button class="link" type="button" @click="leaveForm('account')">前往邮箱管理</button>
      </fieldset>
      <div class="task-field">
        <span>邮件模板</span>
        <div class="task-template-mode-switch" role="group" aria-label="邮件模板模式">
          <button
            type="button"
            :aria-pressed="!form.RandomTemplateMode"
            @click="form.RandomTemplateMode = false"
          >
            <FileText />
            固定单个模板
          </button>
          <button
            type="button"
            :aria-pressed="form.RandomTemplateMode"
            @click="form.RandomTemplateMode = true"
          >
            <Shuffle />
            随机从模板库选一个发送（推荐抗风控）
          </button>
        </div>
        <SelectMenu
          v-show="!form.RandomTemplateMode"
          v-model="form.TemplateID"
          label="任务邮件模板"
          :options="templateOptions"
          placeholder="选择已保存的模板"
          search-placeholder="搜索模板名称或主题"
          searchable
          wide
          :required="!form.RandomTemplateMode"
        />
        <div v-if="form.RandomTemplateMode" class="task-random-pool-box">
          <div class="row">
            <label class="task-check">
              <input v-model="form.RandomUseAllReady" type="radio" :value="true" />
              自动从全部已就绪模板随机抽取（当前 {{ readyRandomTemplates.length }} / {{ templates.length }} 个就绪）
            </label>
            <label class="task-check">
              <input v-model="form.RandomUseAllReady" type="radio" :value="false" />
              手动勾选指定模板池
            </label>
          </div>
          <p class="task-rule-note">
            每位收件人创建时都会独立随机抽取 1 个模板并加密冻结，有效降低群发内容相似度与反垃圾聚合判定。
          </p>
          <div v-if="!form.RandomUseAllReady" class="task-random-pool-list">
            <label
              v-for="entry in templateReadinessList"
              :key="entry.item.ID"
              class="task-random-pool-item"
              :class="{ disabled: !entry.ready }"
            >
              <input
                type="checkbox"
                :disabled="!entry.ready"
                :checked="form.TemplateIDs.includes(entry.item.ID)"
                @change="toggleRandomTemplateID(entry.item.ID, $event.target.checked)"
              />
              <span>
                <strong>{{ entry.item.Label || '未命名模板' }}</strong>
                <small>{{ entry.ready ? entry.item.Subject : '需先配置静态参数' }}</small>
              </span>
            </label>
          </div>
          <p v-if="!readyRandomTemplates.length" class="warning">
            模板库暂无可直接发送的已就绪模板（参数模板需先配置并保存静态参数）。
            <button class="link" type="button" @click="leaveForm('template')">前往配置模板</button>
          </p>
        </div>
      </div>
      <p v-if="!templates.length" class="warning">
        还没有自定义模板。
        <button class="link" type="button" @click="leaveForm('template')">前往模板管理</button>
      </p>
      <p v-if="!form.RandomTemplateMode && selectedTemplate" class="task-template-hint">
        <FileText />
        主题：{{ selectedTemplate.Subject || '（未设置，启动前须补齐）' }}
      </p>
      <div v-if="!form.RandomTemplateMode && templateState.issue" class="warning task-template-readiness" role="status">
        <p>{{ templateState.issue }}</p>
        <button class="link" type="button" @click="configureSelectedTemplate">配置所选模板</button>
      </div>
      <fieldset class="task-fieldset">
        <legend>
          <Users />
          任务目标客户
        </legend>
        <div class="task-two-fields task-audience-rules">
          <div class="task-field">
            <span>QQ等级顺序</span>
            <SelectMenu
              label="QQ等级顺序"
              v-model="form.LevelOrder"
              :options="taskLevelOrders"
              @change="targetChanged"
            />
          </div>
          <div class="task-field">
            <span>已发送客户</span>
            <SelectMenu
              label="已发送客户"
              v-model="form.SentPolicy"
              :options="taskSentPolicies"
              @change="targetChanged"
            />
          </div>
        </div>
        <p class="task-rule-note">
          等级未知排最后，同等级按客户编号排序。等级控制客户领取顺序；多并发不保证邮件到达顺序。
        </p>
        <p class="task-rule-note">
          是否已发仅依据本机保留的提交尝试记录，不代表最终送达。两种规则均排除已在其他未结束任务中排队的客户。
        </p>
        <div class="task-target-modes">
          <label class="task-check">
            <input v-model="form.TargetMode" type="radio" value="all" @change="targetChanged" />
            全部客户
          </label>
          <label class="task-check">
            <input v-model="form.TargetMode" type="radio" value="group" @change="targetChanged" />
            按分组
          </label>
          <label class="task-check">
            <input v-model="form.TargetMode" type="radio" value="sourceQQ" @change="targetChanged" />
            按QQ群
          </label>
          <label class="task-check">
            <input v-model="form.TargetMode" type="radio" value="selected" @change="targetChanged" />
            手动选择
          </label>
        </div>
        <div v-if="form.TargetMode === 'group'" class="task-field">
          <span>目标客户分组</span>
          <SelectMenu
            v-model="form.CustomerGroup"
            label="目标客户分组"
            :options="customerGroupOptions"
            placeholder="选择客户分组"
            search-placeholder="搜索客户分组"
            searchable
            required
            @change="targetChanged"
          />
        </div>
        <div v-if="form.TargetMode === 'sourceQQ'" class="task-field task-source-qq-picker">
          <span>目标来源QQ群</span>
          <SelectMenu
            v-model="form.SourceQQGroupID"
            label="目标来源QQ群"
            :options="sourceGroupOptions"
            placeholder="选择来源QQ群"
            search-placeholder="搜索群名或群号"
            searchable
            wide
            required
            @change="targetChanged"
          />
          <small v-if="form.SourceQQGroupID" class="task-source-qq-selection">
            {{
              sourceQQGroupLabel(
                sourceGroups.find((group) => group.id === form.SourceQQGroupID) || {
                  id: form.SourceQQGroupID,
                },
              )
            }}
          </small>
          <small>按客户最近采集记录中的来源群筛选，不是手工客户分组；同名群以群号区分。</small>
        </div>
        <p v-if="form.TargetMode === 'sourceQQ' && !form.SourceQQGroupID" class="notice">
          请选择来源QQ群后核对目标，不会回退到全部客户。
        </p>
        <div v-if="form.TargetMode === 'selected'" class="task-customer-picker">
          <div class="find">
            <Search />
            <input
              v-model="customerQuery"
              aria-label="搜索目标客户"
              placeholder="搜索邮箱、姓名、QQ或昵称"
              @input="searchCustomers"
            />
          </div>
          <p class="task-selection-note">
            已选择 {{ customerIDs.length }} 位客户；翻页保留，修改规则或目标范围会清空。
          </p>
          <p v-if="customerIDs.length >= 10000" class="warning">
            手动选择最多 10000 位客户，请先减少选择再添加。
          </p>
          <div class="task-customer-options" :aria-busy="customerLoading">
            <label v-for="customer in customers" :key="customer.id" class="task-check">
              <input
                type="checkbox"
                :checked="!!selectedCustomers[customer.id]"
                :disabled="
                  customerLoading ||
                  !customerReady ||
                  (!selectedCustomers[customer.id] && customerIDs.length >= 10000)
                "
                :aria-label="'任务客户 ' + customer.email"
                @change="toggleCustomer(customer, $event.target.checked)"
              />
              <span>
                {{ customer.email }}
                <small>
                  {{ [customer.name, customer.group].filter(Boolean).join(' · ') || '未分组' }} · QQ等级
                  {{ customer.qqProfile?.qqLevel ?? '未知' }}
                </small>
              </span>
            </label>
            <p v-if="!customers.length && !customerLoading" class="notice">没有匹配的客户。</p>
          </div>
          <div class="task-customer-pager">
            <span>共 {{ customerTotal }} 位</span>
            <button
              class="ico"
              type="button"
              aria-label="上一页目标客户"
              :disabled="customerLoading || customerPage <= 1"
              @click="loadCustomers(customerPage - 1)"
            >
              <ChevronLeft />
            </button>
            <button
              class="ico"
              type="button"
              aria-label="下一页目标客户"
              :disabled="customerLoading || customerPage * customerPageSize >= customerTotal"
              @click="loadCustomers(customerPage + 1)"
            >
              <ChevronRight />
            </button>
          </div>
        </div>
        <p v-else-if="form.TargetMode !== 'sourceQQ' || form.SourceQQGroupID" class="notice" role="status">
          {{ customerReady ? `当前规则内 ${customerTotal} 位客户。` : '正在核对当前规则内客户…' }}
          先按规则过滤和排序，再取目标数量上限；创建后冻结，资料变化不会重排旧任务。
        </p>
        <p v-if="selectionNotice" class="notice task-selection-notice">{{ selectionNotice }}</p>
        <p v-if="audienceProblem" class="error" role="alert">
          {{ audienceProblem }}
          <button class="link" type="button" @click="loadCustomers()">重新核对规则</button>
        </p>
      </fieldset>
      <div class="task-two-fields">
        <label class="task-field">
          目标数量上限
          <input v-model.number="form.Goal" type="number" min="0" max="10000" step="1" />
          <small>0 表示规则内全部客户；单个任务最多 10000 位，超出时必须填写上限。</small>
        </label>
        <label class="task-field">
          并发数
          <input
            v-model.number="form.Concurrency"
            type="number"
            min="1"
            :max="Math.min(100, Math.max(1, eligibleSenderCount || 0))"
            step="1"
          />
          <small>1–100，且不能超过当前可用发件邮箱数（每个邮箱同一时刻仅发一封）。</small>
        </label>
      </div>
      <fieldset class="task-fieldset task-pacing-fieldset">
        <legend>
          <Clock />
          发送间隔（慢速防拦截）
          <small>全局按随机间隔错峰发送，不因多并发产生突发</small>
        </legend>
        <div class="task-pacing-presets" role="group" aria-label="发送速度预设">
          <button
            v-for="preset in taskPacingPresets"
            :key="preset.id"
            type="button"
            class="task-pacing-preset"
            :aria-pressed="isActivePacingPreset(preset)"
            @click="applyPacingPreset(preset)"
          >
            <strong>{{ preset.label }}</strong>
            <small>{{ preset.desc }}</small>
          </button>
        </div>
        <div class="task-two-fields">
          <label class="task-field">
            最小间隔（秒）
            <input v-model.number="form.DelayMinSec" type="number" min="0" max="60" step="0.5" />
          </label>
          <label class="task-field">
            最大间隔（秒）
            <input v-model.number="form.DelayMaxSec" type="number" min="0" max="60" step="0.5" />
          </label>
        </div>
        <p class="task-rule-note">
          当前节奏：{{ formPacingLabel
          }}<template v-if="formPacingDuration"> · 预计总耗时 {{ formPacingDuration }}</template
          >。暂停或取消时会立即结束等待，不卡顿。
        </p>
      </fieldset>
      <label class="task-field">
        检测邮箱（可选）
        <input
          v-model="form.ProbeEmail"
          type="email"
          maxlength="254"
          autocomplete="off"
          placeholder="例如：check@example.com（留空则不插入）"
        />
        <small>输入一个邮箱用于检测本次发送是否正常；创建任务时随机插入到发送列表中，不写入客户库。</small>
      </label>
      <p class="task-create-summary">
        <strong>
          {{
            customerReady
              ? probeEmail
                ? `预计 ${plannedCount} 位客户 + 1 个检测邮箱（共 ${plannedCount + 1} 封）`
                : `预计 ${plannedCount} 位客户`
              : '正在核对预计人数…'
          }}
        </strong>
        <span>{{ liveRules.levelOrder }} · {{ liveRules.sentPolicy }}</span>
        <span v-if="form.TargetMode === 'sourceQQ' && form.SourceQQGroupID" class="task-source-qq-summary">
          来源群：{{
            sourceQQGroupLabel(
              sourceGroups.find((group) => group.id === form.SourceQQGroupID) || { id: form.SourceQQGroupID },
            )
          }}
        </span>
        <span v-if="probeEmail" class="task-probe-summary">
          检测邮箱：{{ probeEmail }}（随机插入发送列表）
        </span>
        <span>
          全部可用邮箱 {{ customerReady ? eligibleSenderCount : '—' }} 个 · 并发 {{ form.Concurrency
          }}<template v-if="delayMaxMs > 0"> · {{ formPacingLabel }}</template> · 创建后尚未发送
        </span>
      </p>
      <p v-if="customerReady && audiencePlan.issue" class="warning task-audience-limit" role="status">
        {{ audiencePlan.issue }}
      </p>
      <p v-if="formIssue && !audiencePlan.issue" class="task-rule-note">{{ formIssue }}</p>
      <p v-if="resourceLimited" class="warning">此处最多载入 1000 个模板。请先在模板管理整理后再选择。</p>
    </form>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">取消</button>
      <button
        class="btn"
        type="button"
        :disabled="
          busy ||
          createUncertain ||
          formLoading ||
          customerLoading ||
          !customerReady ||
          !!audienceProblem ||
          !!formIssue ||
          !!templateState?.issue ||
          !templates.length
        "
        @click="createTask(false)"
      >
        <ListTodo />
        仅保存待启动
      </button>
      <button
        class="btn primary"
        type="submit"
        form="task-create-form"
        :disabled="
          busy ||
          createUncertain ||
          formLoading ||
          customerLoading ||
          !customerReady ||
          !!audienceProblem ||
          !!formIssue ||
          !!templateState?.issue ||
          !templates.length
        "
      >
        <LoaderCircle v-if="busy" class="spin" />
        <Play v-else />
        创建并立即启动
      </button>
    </template>
  </Modal>

  <Modal
    v-else-if="mode === 'detail' || mode === 'review'"
    :title="mode === 'review' ? '核对发送任务' : '任务详情'"
    wide
    :locked="busy"
    @close="close"
  >
    <p v-if="detailLoading && !detail" class="notice" role="status">
      <LoaderCircle class="spin" />
      正在读取任务快照…
    </p>
    <template v-if="detail?.task">
      <div class="task-detail-heading">
        <h3>{{ detail.task.name }}</h3>
        <span class="task-state" :data-state="detail.task.state">
          {{ taskStateNames[detail.task.state] }}
        </span>
      </div>
      <dl class="task-facts">
        <dt>发件邮箱</dt>
        <dd>
          {{
            detail.task.senders
              ?.slice(0, 4)
              .map((s) => s.sender)
              .join('、')
          }}
          <span v-if="detail.task.senders?.length > 4">等 {{ detail.task.senders.length }} 个邮箱</span>
          <details v-if="detail.task.senders?.length > 4" class="task-sender-list">
            <summary>查看全部 {{ detail.task.senders.length }} 个发件邮箱</summary>
            <p>{{ detail.task.senders.map((s) => s.sender).join('、') }}</p>
          </details>
        </dd>
        <dt>冻结等级顺序</dt>
        <dd>{{ taskRuleSummary(detail.task.rules).levelOrder }}</dd>
        <dt>冻结重发规则</dt>
        <dd>{{ taskRuleSummary(detail.task.rules).sentPolicy }}</dd>
        <dt v-if="detail.task.rules?.useAllAvailableSenders">发件池规则</dt>
        <dd v-if="detail.task.rules?.useAllAvailableSenders">
          创建时全部可用邮箱，共 {{ detail.task.senders?.length || 0 }} 个；不是当前页面重新选择。
        </dd>
        <dt v-if="frozenSourceQQGroup(detail.task.rules)">冻结来源QQ群</dt>
        <dd v-if="frozenSourceQQGroup(detail.task.rules)" class="task-frozen-source-qq">
          {{ sourceQQGroupLabel(frozenSourceQQGroup(detail.task.rules)) }}
        </dd>
        <dt v-if="detail.task.probeEmail">检测邮箱</dt>
        <dd v-if="detail.task.probeEmail" class="task-probe-fact">
          <span>
            {{ detail.task.probeEmail }} · 已随机插入发送列表第 {{ detail.task.probePosition }} /
            {{ detail.task.total }} 位
          </span>
          <span
            v-if="detail.probeRecipient"
            class="task-probe-status"
            :data-state="detail.probeRecipient.state"
          >
            {{ taskDeliveryNames[detail.probeRecipient.state] || detail.probeRecipient.state
            }}<template v-if="detail.probeRecipient.sender"> · {{ detail.probeRecipient.sender }}</template>
          </span>
          <small v-if="detail.probeRecipient?.message">{{ detail.probeRecipient.message }}</small>
        </dd>
        <dt>任务目标</dt>
        <dd>{{ detail.task.total }} 位客户 · 并发 {{ detail.task.concurrency }}</dd>
        <dt>发送间隔</dt>
        <dd>{{ taskPacingLabel(detail.task.delayMinMs, detail.task.delayMaxMs) }}</dd>
        <dt>邮件模板</dt>
        <dd>
          {{ detail.task.templateName }}
          <small v-if="detail.task.randomTemplateNames?.length" class="wrap">
            （{{ detail.task.randomTemplateNames.join('、') }}）
          </small>
        </dd>
        <dt>主题</dt>
        <dd>{{ detail.previewSubject || detail.task.subject }}</dd>
      </dl>
      <p v-if="detail.task.rules" class="task-rule-note">
        以上是本任务创建时冻结的规则与
        {{ detail.task.total }}
        位客户快照；修改新建表单或客户等级不会重新排队。并发控制领取顺序，不保证邮件最终到达顺序。
      </p>
      <p v-if="detail.task.randomTemplateMode && detail.previewRecipient" class="notice task-automatic-preview">
        当前预览收件人：{{ detail.previewRecipient }} · 随机命中模板「{{ detail.previewTemplateName }}」；每位收件人的随机模板与参数已在创建时独立固定。
      </p>
      <p v-else-if="detail.automaticParameters" class="notice task-automatic-preview">
        当前预览收件人：{{
          detail.previewRecipient || '当前页没有可预览收件人'
        }}。每位收件人的邮箱与随机验证码已在创建时独立替换并固定；切换页码会预览该页首位，不会重新生成。
      </p>
      <div v-if="mode === 'review' || detail.automaticParameters || detail.task.randomTemplateMode" class="task-message-preview">
        <EmailHTMLPreview v-if="detail.format === 'EmailHTML'" :body="detail.body || ''" />
        <div
          v-else-if="detail.format === 'HTML'"
          class="rich-content"
          v-html="clean(detail.body || '')"
        ></div>
        <pre v-else>{{ detail.body }}</pre>
      </div>
      <p v-if="detail.task.note" class="warning">{{ detail.task.note }}</p>
      <div class="task-detail-counts">
        <span>
          <strong>{{ detail.task.accepted || 0 }}</strong>
          已接受
        </span>
        <span>
          <strong>{{ failureCount(detail.task) }}</strong>
          未接受
        </span>
        <span>
          <strong>{{ detail.task.unknown || 0 }}</strong>
          待核对
        </span>
        <span>
          <strong>{{ detail.task.pending || 0 }}</strong>
          待发送
        </span>
        <span>
          <strong>{{ detail.task.sending || 0 }}</strong>
          提交中
        </span>
      </div>
      <p v-if="mode === 'review'" class="warning">
        <AlertTriangle />
        确认后会立即向上述客户名单发送。暂停、取消不能撤回已经提交的邮件；失败和待核对项目不会自动重试。
      </p>
      <div class="task-detail-table">
        <div class="task-result-labels">
          <span>收件邮箱 / 发件邮箱</span>
          <span>结果</span>
        </div>
        <article
          v-for="row in detail.items"
          :key="row.id"
          class="task-result-row"
          :class="{ 'is-probe': row.isProbe }"
        >
          <div>
            <strong>
              {{ row.email }}
              <span v-if="row.isProbe" class="task-probe-badge">检测邮箱</span>
            </strong>
            <small>
              {{ row.sender || '尚未分配发件邮箱' }}
              <template v-if="row.templateName"> · 模板：{{ row.templateName }}</template>
            </small>
            <p v-if="row.message">{{ row.message }}</p>
          </div>
          <span class="task-delivery-state" :data-state="row.state">
            {{ taskDeliveryNames[row.state] || row.state }}
          </span>
        </article>
        <p v-if="!detail.items?.length" class="notice">尚无投递条目。</p>
      </div>
      <div class="task-pagination">
        <span>共 {{ detail.total }} 条 · 第 {{ detail.page || 1 }} / {{ detailPages }} 页</span>
        <div>
          <button
            class="ico"
            aria-label="上一页任务明细"
            :disabled="detailLoading || (detail.page || 1) <= 1"
            @click="loadDetail(detail.task.id, detail.page - 1)"
          >
            <ChevronLeft />
          </button>
          <button
            class="ico"
            aria-label="下一页任务明细"
            :disabled="detailLoading || (detail.page || 1) >= detailPages"
            @click="loadDetail(detail.task.id, detail.page + 1)"
          >
            <ChevronRight />
          </button>
        </div>
      </div>
    </template>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">关闭</button>
      <template v-if="detail?.task">
        <button
          v-if="mode === 'review' && detail.task.state === 'draft'"
          class="btn primary"
          :disabled="busy"
          @click="command('taskStart', detail.task, true)"
        >
          <LoaderCircle v-if="busy" class="spin" />
          <Play v-else />
          确认启动任务
        </button>
        <button
          v-else-if="mode === 'review' && resumable(detail.task)"
          class="btn primary"
          :disabled="busy"
          @click="command('taskResume', detail.task, true)"
        >
          <Play />
          确认继续任务
        </button>
        <button
          v-else-if="detail.task.state === 'draft' || resumable(detail.task)"
          class="btn primary"
          :disabled="busy"
          @click="showReview"
        >
          预览并{{ detail.task.state === 'draft' ? '启动' : '继续' }}
        </button>
        <button
          v-if="detail.task.state === 'running'"
          class="btn"
          :disabled="busy"
          @click="askAction(detail.task, 'pause')"
        >
          <Pause />
          暂停
        </button>
        <button
          v-if="['running', 'paused', 'interrupted', 'draft'].includes(detail.task.state)"
          class="btn"
          :disabled="busy"
          @click="askAction(detail.task, 'cancel')"
        >
          <CircleStop />
          取消任务
        </button>
        <button
          class="ico"
          aria-label="刷新任务详情"
          :disabled="busy || detailLoading"
          @click="loadDetail(detail.task.id, detail.page || 1)"
        >
          <RefreshCw />
        </button>
      </template>
    </template>
  </Modal>

  <Modal
    v-else-if="['pause', 'cancel', 'delete'].includes(mode)"
    :title="mode === 'pause' ? '暂停这个任务？' : mode === 'cancel' ? '取消这个任务？' : '删除这个任务？'"
    :locked="busy"
    @close="close"
  >
    <h3 class="wrap">{{ chosen?.name }}</h3>
    <p>
      {{
        mode === 'delete'
          ? '删除任务及本机任务明细，不会撤回已提交邮件，也不会删除客户和模板。此操作不能恢复。'
          : mode === 'pause'
            ? '停止领取新客户，已经开始提交的邮件会继续完成并写入结果。之后可明确确认，仅继续尚未提交的客户。'
            : '停止领取新客户，已提交请求不能撤回。取消完成后不会自动继续发送。'
      }}
    </p>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">返回</button>
      <button
        class="btn"
        :class="mode === 'pause' ? 'primary' : 'danger'"
        :disabled="busy"
        @click="
          command(mode === 'pause' ? 'taskPause' : mode === 'cancel' ? 'taskCancel' : 'taskDelete', chosen)
        "
      >
        <LoaderCircle v-if="busy" class="spin" />
        {{ mode === 'pause' ? '确认暂停' : mode === 'cancel' ? '确认取消任务' : '确认删除任务' }}
      </button>
    </template>
  </Modal>
  <Modal v-if="pendingLeave" title="要放弃任务配置吗？" @close="pendingLeave = null">
    <p v-if="createUncertain">
      创建结果尚未核对。离开后请先刷新任务列表，确认是否已保存，避免重复创建；本次表单不会保留。
    </p>
    <p v-else>本次任务名称、客户选择和规则尚未保存，离开后会丢失。继续编辑可保留当前输入。</p>
    <template #foot>
      <button class="btn" autofocus @click="pendingLeave = null">继续编辑</button>
      <button class="btn danger" @click="discardForm">放弃配置</button>
    </template>
  </Modal>
</template>
