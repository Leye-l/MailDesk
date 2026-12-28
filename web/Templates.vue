<script setup>
import { concurrentMap } from './concurrentWork'
import { computed, ref, onBeforeUnmount } from 'vue'
import {
  Plus,
  Search,
  X,
  FileText,
  Upload,
  Download,
  Copy,
  Eye,
  PenLine,
  Trash2,
  ArrowUpRight,
  LoaderCircle,
  Check,
  ShieldCheck,
  RefreshCw,
} from '@lucide/vue'
import { api, desk, notify, useList, localDate, revision } from './api'
import { clean, textOf } from './mailFormat'
import { parseTemplateJSON, serializeTemplates } from './templateTransfer'
import Modal from './Modal.vue'
import Pager from './Pager.vue'
import Starters from './Starters.vue'
import './template-management.css'
import EmailTemplateFields from './EmailTemplateFields.vue'
import { emailTemplateEntry, emailTemplateConfig, applyDefaultTemplateLink } from './emailTemplate'

const props = defineProps({ params: Object })
const emit = defineEmits(['go'])
const { state, query, loading, issue, load, search, reset } = useList('template', props.params?.query || '')
const mode = ref(''),
  selected = ref(null),
  busy = ref(false),
  problem = ref('')
const importText = ref(''),
  fileName = ref(''),
  importRows = ref([]),
  fileInput = ref()
const selectedIDs = ref([])
const allSelected = computed(
  () => state.value.items.length && state.value.items.every((i) => selectedIDs.value.includes(i.ID)),
)
const selectedRows = computed(() => state.value.items.filter((i) => selectedIDs.value.includes(i.ID)))
const savedCount = computed(() => importRows.value.filter((r) => r.status === 'saved').length)
const pendingCount = computed(() => importRows.value.filter((r) => r.status !== 'saved').length)
const cleanedCount = computed(() => importRows.value.filter((r) => r.cleaned).length)
const previewText = computed(() => (selected.value ? textOf(selected.value) : ''))
const templateValues = ref({})
const templateCopyPools = ref({})
const copyLibrary = ref({ items: [], categories: [], categoryCounts: {}, totalAll: 0 })
const copyPreviewTick = ref(0)
const copySamples = computed(() => {
  const list = copyLibrary.value?.items || []
  const tick = copyPreviewTick.value
  const map = {}
  if (!list.length) return map
  map[''] = list[tick % list.length].content
  const byCat = new Map()
  for (const row of list) {
    if (!row.category) continue
    if (!byCat.has(row.category)) byCat.set(row.category, [])
    byCat.get(row.category).push(row.content)
  }
  for (const [cat, rows] of byCat.entries()) map[cat] = rows[tick % rows.length]
  return map
})
async function loadCopyLibrary() {
  try {
    const res = await api('copiesList', { Copy: { Limit: 500 } })
    if (!destroyed && res) copyLibrary.value = res
  } catch {}
}
const previewLoading = ref(false)
const discardImport = ref(false)
let previewVersion = 0
let destroyed = false
onBeforeUnmount(() => {
  destroyed = true
  previewVersion++
})

async function editable(item) {
  if (item.Format !== 'EmailHTML') return { item, values: {}, copyPools: {} }
  const config = emailTemplateConfig(await api('templateConfig', { Item: revision(item) }))
  return {
    item: {
      ...item,
      Subject: config.Subject,
      Body: config.Body,
      ...(config.ProductStyle ? { ProductStyle: config.ProductStyle } : {}),
      ...(config.CopyPools ? { CopyPools: config.CopyPools } : {}),
    },
    values: config.Values,
    copyPools: config.CopyPools || {},
  }
}

async function open(next, item = null) {
  const current = ++previewVersion
  mode.value = next
  selected.value = item
  problem.value = ''
  templateValues.value = {}
  templateCopyPools.value = {}
  previewLoading.value = next === 'preview' && item?.Format === 'EmailHTML'
  if (previewLoading.value) {
    loadCopyLibrary()
    try {
      const canonical = await editable(item)
      if (current !== previewVersion) return
      selected.value = canonical.item
      templateValues.value = applyDefaultTemplateLink(
        canonical.item,
        canonical.values,
        desk.prefs.DefaultLink,
      )
      templateCopyPools.value = canonical.copyPools || {}
    } catch (error) {
      if (current === previewVersion) problem.value = error.message
    } finally {
      if (current === previewVersion) previewLoading.value = false
    }
  }
  if (next === 'import') {
    importText.value = ''
    fileName.value = ''
    importRows.value = []
  }
}
function close() {
  if (busy.value) return
  if (
    (mode.value === 'import' && importText.value.trim()) ||
    (mode.value === 'import-review' && pendingCount.value)
  ) {
    discardImport.value = true
    return
  }
  finishClose()
}
function finishClose() {
  discardImport.value = false
  const imported = savedCount.value
  previewVersion++
  mode.value = ''
  selected.value = null
  importText.value = ''
  importRows.value = []
  if (imported) {
    reset()
    selectedIDs.value = []
  }
}
function use(item) {
  if (item.Format === 'EmailHTML') {
    const fromPreview = mode.value === 'preview' && selected.value === item
    return emit(
      'go',
      'write',
      emailTemplateEntry(item, {
        values: fromPreview ? templateValues.value : {},
        copyPools: fromPreview ? templateCopyPools.value : item.CopyPools,
      }),
    )
  }
  emit('go', 'write', { Subject: item.Subject, Body: item.Body, Format: item.Format })
}
async function copy(item) {
  if (busy.value) return
  busy.value = true
  try {
    // Open an unsaved copy instead of a fire-and-forget create. The normal editor
    // owns save-key retry handling and lets the user name the new template.
    const suffix = ' · 副本'
    const name = [...item.Label].slice(0, 24 - [...suffix].length).join('') + suffix
    const canonical = await editable(item)
    if (destroyed) return
    emit('go', 'write', {
      Kind: 'template',
      Label: name,
      Subject: canonical.item.Subject,
      Body: canonical.item.Body,
      Format: item.Format,
      ...(item.Format === 'EmailHTML'
        ? {
            TemplateValues: canonical.values,
            ...(canonical.item.ProductStyle ? { ProductStyle: { ...canonical.item.ProductStyle } } : {}),
            ...(canonical.copyPools && Object.keys(canonical.copyPools).length
              ? { CopyPools: { ...canonical.copyPools } }
              : {}),
          }
        : {}),
    })
  } catch (error) {
    if (!destroyed) notify(error.message, 'error')
  } finally {
    busy.value = false
  }
}
async function reload(page = state.value.page) {
  selectedIDs.value = []
  await load(page)
}
function searchTemplates() {
  selectedIDs.value = []
  search()
}
function clearSearch() {
  query.value = ''
  reload(1)
}
function toggleAll() {
  selectedIDs.value = allSelected.value ? [] : state.value.items.map((i) => i.ID)
}
async function remove() {
  if (busy.value) return
  const rows = mode.value === 'remove-many' ? selectedRows.value : [selected.value]
  busy.value = true
  problem.value = ''
  let removed = 0
  try {
    await concurrentMap(
      rows,
      async (row) => {
        await api('delete', { Item: { ...revision(row), Kind: 'template' } })
        removed++
        selectedIDs.value = selectedIDs.value.filter((id) => id !== row.ID)
      },
      { shouldStop: () => destroyed },
    )
    if (destroyed) return
    mode.value = ''
    notify(`已删除 ${removed} 个模板`)
  } catch (error) {
    problem.value = `已删除 ${removed} 个；${error.message}。请关闭弹窗刷新列表后核对。`
  } finally {
    busy.value = false
    if (!destroyed) await load(state.value.page)
  }
}
async function fileChange(event) {
  const file = event.target.files[0]
  event.target.value = ''
  if (!file) return
  problem.value = ''
  try {
    if (file.size > 2 * 1024 * 1024) throw Error('模板文件不能超过 2 MiB')
    const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
    importText.value = text
    fileName.value = file.name
  } catch (error) {
    problem.value = error instanceof TypeError ? '请选择 UTF-8 编码的 JSON 文件' : error.message
  }
}
function inspectImport() {
  problem.value = ''
  try {
    const templates = parseTemplateJSON(importText.value)
    importRows.value = templates.map((original, index) => {
      let body = original.Body
      if (original.Format === 'HTML') {
        const container = document.createElement('template')
        container.innerHTML = clean(body)
        // The backend requires every retained anchor to carry an HTTPS href.
        // A rejected destination becomes ordinary text, not an empty link.
        for (const link of container.content.querySelectorAll('a:not([href])'))
          link.replaceWith(...link.childNodes)
        body = container.innerHTML
      }
      const item = { ...original, Body: body }
      if (!textOf(item).trim()) throw Error(`第 ${index + 1} 条模板：正文在格式清理后为空`)
      return {
        index: index + 1,
        item,
        cleaned: item.Body !== original.Body,
        key: crypto.randomUUID(),
        status: 'pending',
        error: '',
      }
    })
    mode.value = 'import-review'
  } catch (error) {
    problem.value = error.message
  }
}
async function confirmImport() {
  if (busy.value || !pendingCount.value) return
  busy.value = true
  problem.value = ''
  let paused = false
  try {
    await concurrentMap(
      importRows.value,
      async (row) => {
        if (row.status === 'saved') return
        row.status = 'saving'
        row.error = ''
        try {
          const { TemplateConfig, ...Item } = row.item
          await api('save', {
            Item,
            ...(TemplateConfig ? { TemplateConfig } : {}),
            Files: [],
            SaveKey: row.key,
          })
          row.status = 'saved'
        } catch (error) {
          row.status = 'failed'
          row.error = error.message
          if (error.uncertain) {
            paused = true
            problem.value =
              '连接中断，已停止后续派发；正在等待其余在途请求。再次点击将复用同一保存标识核对，不重复创建已保存模板。'
          }
        }
      },
      { shouldStop: () => destroyed || paused },
    )
    if (destroyed) return
    if (paused)
      problem.value =
        '连接中断，已暂停并收齐其他在途结果。再次点击将复用同一保存标识核对，不重复创建已保存模板。'
    if (!pendingCount.value) notify(`已导入 ${savedCount.value} 个模板`)
  } finally {
    busy.value = false
    if (!destroyed) await load(state.value.page)
  }
}
function download(items, name) {
  const json = serializeTemplates(items)
  if (new TextEncoder().encode(json).length > 2 * 1024 * 1024)
    throw Error('导出内容超过 2 MiB，请选择当前页的部分模板分批导出')
  const blob = new Blob([json], { type: 'application/json;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10000)
}
async function exportTemplates() {
  if (busy.value) return
  busy.value = true
  try {
    let items = selectedRows.value
    if (!items.length) {
      const frozenQuery = query.value.trim()
      const first = await api('list', { Item: { Kind: 'template' }, Query: frozenQuery, Page: 1 })
      if (!first.total) throw Error('没有可导出的模板')
      if (first.total > 100) throw Error('单次最多导出 100 个模板，请先搜索缩小范围或选择当前页')
      items = [...first.items]
      const pages = Array.from({ length: Math.max(0, Math.ceil(first.total / 10) - 1) }, (_, n) => n + 2)
      const remaining = await concurrentMap(
        pages,
        (page) => api('list', { Item: { Kind: 'template' }, Query: frozenQuery, Page: page }),
        { shouldStop: () => destroyed },
      )
      if (destroyed) return
      for (const next of remaining) {
        if (next.total !== first.total) throw Error('导出期间模板数量有变化，请刷新后重试')
        items.push(...next.items)
      }
      if (new Set(items.map((i) => i.ID)).size !== first.total)
        throw Error('模板在其他窗口发生变化，请刷新后重试')
    }
    const withConfigs = await concurrentMap(
      items,
      async (item) => {
        if (item.Format === 'EmailHTML') {
          const canonical = await editable(item)
          return {
            ...item,
            TemplateConfig: {
              Subject: canonical.item.Subject,
              Body: canonical.item.Body,
              Values: canonical.values,
              ...(canonical.item.ProductStyle ? { ProductStyle: canonical.item.ProductStyle } : {}),
            },
          }
        }
        return item
      },
      { shouldStop: () => destroyed },
    )
    if (destroyed) return
    download(withConfigs, `MailDesk-templates-${new Date().toISOString().slice(0, 10)}.json`)
    notify(`已导出 ${items.length} 个模板，保留正文和可编辑参数`)
  } catch (error) {
    notify(error.message, 'error')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="template-workspace" aria-label="自定义邮件模板管理">
    <div class="template-intro">
      <div>
        <span class="template-eyebrow">你的内容，随时复用</span>
        <p>配置可复用邮件内容；发件邮箱与客户在发送任务中选择，用户名和验证码按收件人自动处理。</p>
      </div>
      <span class="template-total">
        <FileText />
        <strong>{{ desk.counts.template || 0 }}</strong>
        个自定义模板
      </span>
    </div>
    <div class="account-tools template-toolbar">
      <div class="find template-search">
        <Search />
        <input
          aria-label="搜索模板"
          placeholder="搜索模板名称或主题"
          v-model="query"
          @input="searchTemplates"
          maxlength="512"
        />
        <button v-if="query" class="ico" aria-label="清空搜索" @click="clearSearch">
          <X />
        </button>
      </div>
      <div class="row">
        <button class="btn" @click="open('import')" :disabled="busy">
          <Upload />
          导入 JSON
        </button>
        <button class="btn" @click="exportTemplates" :disabled="busy || loading || !state.total">
          <Download />
          {{ selectedRows.length ? '导出所选' : '导出模板' }}
        </button>
        <button class="btn primary" @click="emit('go', 'write', { Kind: 'template' })">
          <Plus />
          新建模板
        </button>
      </div>
    </div>
    <p v-if="issue" class="error" role="alert">
      {{ issue }}
      <button class="link" @click="reload()">重试</button>
    </p>
    <div class="template-selection" v-if="state.items.length">
      <label class="check">
        <input type="checkbox" aria-label="全选当前页模板" :checked="!!allSelected" @change="toggleAll" />
        {{ selectedRows.length ? `已选 ${selectedRows.length} 个` : '选择当前页' }}
      </label>
      <button v-if="selectedRows.length" class="link bad" @click="open('remove-many')">
        <Trash2 />
        删除所选
      </button>
      <button v-if="selectedRows.length" class="link" @click="selectedIDs = []">取消选择</button>
      <button class="ico" aria-label="刷新模板列表" @click="reload()" :disabled="loading">
        <RefreshCw :class="{ spin: loading }" />
      </button>
    </div>
    <div class="template-grid" :aria-busy="loading" v-if="state.items.length">
      <article
        class="template-card panel"
        v-for="item in state.items"
        :key="item.ID"
        :class="{ chosen: selectedIDs.includes(item.ID) }"
      >
        <div class="template-card-top">
          <span class="template-format">
            <FileText />
            {{
              item.Format === 'EmailHTML' ? '完整HTML · 参数' : item.Format === 'HTML' ? '富文本' : '纯文本'
            }}
          </span>
          <label class="check">
            <input
              type="checkbox"
              :value="item.ID"
              v-model="selectedIDs"
              :aria-label="'选择模板 ' + item.Label"
            />
          </label>
        </div>
        <button class="plain template-title" @click="open('preview', item)">
          <h2>{{ item.Label }}</h2>
          <span>{{ item.Subject || '（未设置主题）' }}</span>
        </button>
        <p class="template-excerpt">{{ textOf(item) }}</p>
        <div class="template-card-meta">
          <small>{{ localDate(item.Updated, true) }}</small>
          <span>{{ textOf(item).length }} 字</span>
        </div>
        <div class="template-card-actions">
          <button
            class="btn primary"
            @click="use(item)"
            :aria-label="(item.Format === 'EmailHTML' ? '配置模板 ' : '使用模板 ') + item.Label"
          >
            <ArrowUpRight />
            {{ item.Format === 'EmailHTML' ? '配置模板' : '用于写信' }}
          </button>
          <button
            class="ico"
            @click="open('preview', item)"
            :aria-label="'预览模板 ' + item.Label"
            title="预览"
          >
            <Eye />
          </button>
          <button
            class="ico"
            @click="item.Format === 'EmailHTML' ? use(item) : emit('go', 'write', item)"
            :aria-label="'编辑 ' + item.Label"
            title="编辑"
          >
            <PenLine />
          </button>
          <button
            class="ico"
            @click="copy(item)"
            :disabled="busy"
            :aria-label="'复制模板 ' + item.Label"
            title="复制"
          >
            <Copy />
          </button>
          <button
            class="ico"
            @click="open('remove', item)"
            :aria-label="'删除模板 ' + item.Label"
            title="删除"
          >
            <Trash2 />
          </button>
        </div>
      </article>
    </div>
    <div class="empty panel" v-else-if="!loading && !issue">
      <FileText />
      <h3>{{ query ? '没有匹配的模板' : '还没有自定义模板' }}</h3>
      <p>
        {{ query ? '换个名称或主题再试，或清除搜索。' : '保存自己的开场、通知或跟进邮件，下次直接使用。' }}
      </p>
      <button v-if="query" class="link" @click="reset()">清除筛选</button>
      <button v-else class="btn primary" @click="emit('go', 'write', { Kind: 'template' })">
        <Plus />
        创建第一个模板
      </button>
    </div>
    <Pager :state="state" :loading="loading" @load="reload" />
    <Starters @go="(...args) => emit('go', ...args)" />
    <p class="privacy">
      <ShieldCheck />
      模板仅保存在本机。导出保留正文、原始模板与已填参数，不含邮箱授权、收件人或发送记录。
    </p>
  </section>

  <Modal v-if="mode === 'preview'" title="模板预览" wide @close="close">
    <div class="template-preview-head">
      <span class="template-format">
        {{
          selected.Format === 'EmailHTML'
            ? '完整HTML邮件模板'
            : selected.Format === 'HTML'
              ? '富文本模板'
              : '纯文本模板'
        }}
      </span>
      <h3>{{ selected.Label }}</h3>
      <p>{{ selected.Subject || '（未设置主题）' }}</p>
    </div>
    <p v-if="previewLoading" class="notice" role="status">正在载入已保存的参数…</p>
    <p v-else-if="problem" class="error" role="alert">
      {{ problem }}
      <button class="link" @click="open('preview', selected)">重新载入</button>
    </p>
    <EmailTemplateFields
      v-else-if="selected.Format === 'EmailHTML'"
      :item="selected"
      v-model="templateValues"
      v-model:copy-pools="templateCopyPools"
      :copy-library="copyLibrary"
      :copy-samples="copySamples"
      @shuffle-copy="copyPreviewTick++"
      @copies-updated="loadCopyLibrary"
      v-model:product-style="selected.ProductStyle"
    />
    <div
      v-else-if="selected.Format === 'HTML'"
      class="template-full-body rich-content"
      v-html="clean(selected.Body)"
    ></div>
    <pre v-else class="template-full-body">{{ previewText }}</pre>
    <p class="notice">
      {{
        selected.Format === 'EmailHTML'
          ? '这里只试填预览，不消耗原占位符。配置并保存模板后，在发送任务选择发件邮箱和目标客户。'
          : '只预览内容，不会发送邮件。用于写信后可继续修改。'
      }}
    </p>
    <template #foot>
      <button class="btn" @click="copy(selected)" :disabled="busy || previewLoading || !!problem">
        <Copy />
        复制为新模板
      </button>
      <button v-if="selected.Format !== 'EmailHTML'" class="btn" @click="emit('go', 'write', selected)">
        <PenLine />
        编辑模板
      </button>
      <button class="btn primary" @click="use(selected)" :disabled="busy || previewLoading || !!problem">
        <ArrowUpRight />
        {{ selected.Format === 'EmailHTML' ? '配置模板' : '用于写信' }}
      </button>
    </template>
  </Modal>
  <Modal
    v-else-if="mode === 'remove' || mode === 'remove-many'"
    :title="mode === 'remove-many' ? '删除所选模板？' : '删除这个模板？'"
    :locked="busy"
    @close="close"
  >
    <h3 class="wrap">
      {{ mode === 'remove-many' ? `当前页已选 ${selectedRows.length} 个模板` : selected.Label }}
    </h3>
    <p>只删除模板，不会删除已应用它的草稿或已提交的邮件。删除后不能恢复。</p>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">取消</button>
      <button class="btn danger" :disabled="busy" @click="remove">
        <LoaderCircle v-if="busy" class="spin" />
        确认删除
      </button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'import'" title="导入邮件模板" wide :locked="busy" @close="close">
    <p>选择 MailDesk 导出的 JSON，或粘贴模板数组。一次最多 100 个、2 MiB；先检查预览，再确认为新模板。</p>
    <button class="template-upload" @click="fileInput.click()">
      <Upload />
      <strong>{{ fileName || '选择 JSON 文件' }}</strong>
      <small>UTF-8 · 最多 2 MiB</small>
    </button>
    <input
      ref="fileInput"
      hidden
      type="file"
      accept=".json,application/json"
      aria-label="选择模板 JSON 文件"
      @change="fileChange"
    />
    <label class="template-json-label" for="template-json">或粘贴模板 JSON</label>
    <textarea
      id="template-json"
      class="template-json"
      v-model="importText"
      spellcheck="false"
      placeholder='[{"name":"跟进邮件","subject":"进度确认","body":"你好，想确认一下当前进度。","format":"Text"}]'
    ></textarea>
    <p class="notice">
      支持名称、主题、正文、格式与可选
      editConfig（可编辑参数）。同名模板另存，不覆盖已有内容；旧版导出文件仍可导入。
    </p>
    <p v-if="problem" class="error" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" @click="close">取消</button>
      <button class="btn primary" @click="inspectImport">检查模板</button>
    </template>
  </Modal>
  <Modal v-else-if="mode === 'import-review'" title="确认导入模板" wide :locked="busy" @close="close">
    <p>共 {{ importRows.length }} 个模板，已保存 {{ savedCount }} 个。导入只创建本机模板，不发送邮件。</p>
    <p class="notice" v-if="cleanedCount">
      {{ cleanedCount }} 个富文本模板含不支持的标签或链接，已清理为支持的格式。下方显示将要保存的正文摘要。
    </p>
    <div class="template-import-list">
      <article v-for="row in importRows" :key="row.key">
        <span class="template-import-number">{{ row.index }}</span>
        <div>
          <strong>{{ row.item.Label }}</strong>
          <p>{{ row.item.Subject || '（未设置主题）' }}</p>
          <small>{{ textOf(row.item).slice(0, 100) }}</small>
          <p v-if="row.error" class="error" role="alert">{{ row.error }}</p>
        </div>
        <span class="template-import-state" :class="{ bad: row.status === 'failed' }">
          <Check v-if="row.status === 'saved'" />
          <LoaderCircle v-else-if="row.status === 'saving'" class="spin" />
          {{ { pending: '待导入', saving: '正在保存', saved: '已保存', failed: '未保存' }[row.status] }}
        </span>
      </article>
    </div>
    <p v-if="problem" class="warning" role="alert">{{ problem }}</p>
    <template #foot>
      <button class="btn" :disabled="busy" @click="close">
        {{ savedCount ? '完成并返回模板库' : '取消' }}
      </button>
      <button class="btn primary" :disabled="busy || !pendingCount" @click="confirmImport">
        <LoaderCircle v-if="busy" class="spin" />
        {{ savedCount ? '继续导入未保存项' : '确认导入' }}
      </button>
    </template>
  </Modal>
  <Modal v-if="discardImport" title="放弃尚未导入的模板？" @close="discardImport = false">
    <p>已输入的内容和未完成的导入进度将被清除。已成功导入的模板仍然保留。</p>
    <template #foot>
      <button class="btn" @click="discardImport = false">继续导入</button>
      <button class="btn danger" @click="finishClose">放弃未导入内容</button>
    </template>
  </Modal>
</template>
