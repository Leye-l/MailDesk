<script setup>
import { computed, onMounted, ref } from 'vue'
import {
  BookOpen,
  Plus,
  Upload,
  Search,
  PenLine,
  Trash2,
  Shuffle,
  LoaderCircle,
  X,
} from '@lucide/vue'
import { api, notify, localDate, byteLength } from './api'
import Modal from './Modal.vue'
import { validCopyCategory } from './emailTemplate'

const items = ref([])
const categories = ref([])
const categoryCounts = ref({})
const total = ref(0)
const totalAll = ref(0)
const loading = ref(true)
const issue = ref('')
const activeCategory = ref('')
const query = ref('')
const selectedIDs = ref([])

const modal = ref('')
const busy = ref(false)
const formIssue = ref('')

// Single add/edit form
const editing = ref({ id: 0, title: '', category: '', content: '' })

// Batch import form
const importText = ref('')
const importCategory = ref('')
const importSeparator = ref('blank')

// Delete target
const deleteTarget = ref(null)

let searchTimer = null

async function load() {
  loading.value = true
  issue.value = ''
  try {
    const res = await api('copiesList', {
      Copy: { Category: activeCategory.value, Query: query.value.trim(), Limit: 500 },
    })
    items.value = res.items || []
    categories.value = res.categories || []
    categoryCounts.value = res.categoryCounts || {}
    total.value = res.total || 0
    totalAll.value = res.totalAll || 0
    const visible = new Set(items.value.map((r) => r.id))
    selectedIDs.value = selectedIDs.value.filter((id) => visible.has(id))
  } catch (e) {
    issue.value = e.message
  } finally {
    loading.value = false
  }
}

function scheduleSearch() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(load, 200)
}

function pickCategory(cat) {
  activeCategory.value = cat
  load()
}

function openCreate() {
  editing.value = { id: 0, title: '', category: activeCategory.value, content: '' }
  formIssue.value = ''
  modal.value = 'edit'
}

function openEdit(row) {
  editing.value = {
    id: row.id,
    title: row.title || '',
    category: row.category || '',
    content: row.content || '',
  }
  formIssue.value = ''
  modal.value = 'edit'
}

function openImport() {
  importText.value = ''
  importCategory.value = activeCategory.value
  importSeparator.value = 'blank'
  formIssue.value = ''
  modal.value = 'import'
}

function openDelete(row) {
  deleteTarget.value = row
  formIssue.value = ''
  modal.value = 'delete'
}

function openBatchDelete() {
  if (!selectedIDs.value.length) return
  deleteTarget.value = null
  formIssue.value = ''
  modal.value = 'delete-many'
}

function closeModal() {
  if (busy.value) return
  modal.value = ''
  formIssue.value = ''
}

function toggleSelect(id) {
  if (selectedIDs.value.includes(id)) selectedIDs.value = selectedIDs.value.filter((x) => x !== id)
  else selectedIDs.value = [...selectedIDs.value, id]
}

const allSelected = computed(
  () => items.value.length > 0 && items.value.every((r) => selectedIDs.value.includes(r.id)),
)
function toggleSelectAll() {
  selectedIDs.value = allSelected.value ? [] : items.value.map((r) => r.id)
}

const editingCountText = computed(() => {
  const v = (editing.value.content || '').replace(/\r\n?/g, '\n')
  return `${[...v].length} / 2000 字 · ${byteLength(v)} / 8000 字节`
})

const parsedImportBlocks = computed(() => {
  const raw = (importText.value || '').replace(/\r\n?/g, '\n')
  if (!raw.trim()) return []
  let rawBlocks = []
  if (importSeparator.value === 'line') {
    rawBlocks = raw.split('\n')
  } else if (importSeparator.value === 'divider') {
    const lines = raw.split('\n')
    let cur = []
    for (const line of lines) {
      if (line.trim() === '---' || line.trim() === '===') {
        if (cur.length) {
          rawBlocks.push(cur.join('\n'))
          cur = []
        }
      } else {
        cur.push(line)
      }
    }
    if (cur.length) rawBlocks.push(cur.join('\n'))
  } else {
    const lines = raw.split('\n')
    let cur = []
    for (const line of lines) {
      if (!line.trim()) {
        if (cur.length) {
          rawBlocks.push(cur.join('\n'))
          cur = []
        }
      } else {
        cur.push(line)
      }
    }
    if (cur.length) rawBlocks.push(cur.join('\n'))
  }
  const seen = new Set()
  const out = []
  for (const b of rawBlocks) {
    const t = b.trim()
    if (!t || seen.has(t)) continue
    seen.add(t)
    out.push(t)
  }
  return out
})

async function saveSingle() {
  if (busy.value) return
  formIssue.value = ''
  const cat = (editing.value.category || '').trim()
  if (!validCopyCategory(cat)) {
    formIssue.value = '分类名称仅支持 1–34 位中英文、数字或下划线'
    return
  }
  if (!editing.value.content.trim()) {
    formIssue.value = '请填写营销文案正文'
    return
  }
  busy.value = true
  try {
    await api('copiesSave', {
      Copy: {
        ID: editing.value.id,
        Title: editing.value.title.trim(),
        Category: cat,
        Content: editing.value.content,
      },
    })
    notify(editing.value.id ? '营销文案已更新' : '已添加到内容库')
    modal.value = ''
    await load()
  } catch (e) {
    formIssue.value = e.message
  } finally {
    busy.value = false
  }
}

async function confirmImport() {
  if (busy.value) return
  formIssue.value = ''
  const cat = (importCategory.value || '').trim()
  if (!validCopyCategory(cat)) {
    formIssue.value = '分类名称仅支持 1–34 位中英文、数字或下划线'
    return
  }
  if (!parsedImportBlocks.value.length) {
    formIssue.value = '请粘贴至少一条有效文案'
    return
  }
  busy.value = true
  try {
    const res = await api('copiesImport', {
      Copy: {
        RawText: importText.value,
        Category: cat,
        Separator: importSeparator.value,
      },
    })
    notify(
      res.skipped
        ? `已导入 ${res.imported} 条文案（自动去重 ${res.skipped} 条）`
        : `已批量导入 ${res.imported} 条营销文案`,
    )
    modal.value = ''
    await load()
  } catch (e) {
    formIssue.value = e.message
  } finally {
    busy.value = false
  }
}

async function confirmDelete() {
  if (busy.value) return
  formIssue.value = ''
  busy.value = true
  try {
    const payload =
      modal.value === 'delete-many' ? { IDs: [...selectedIDs.value] } : { ID: deleteTarget.value?.id }
    const res = await api('copiesDelete', { Copy: payload })
    notify(`已删除 ${res.deleted || 0} 条文案`)
    if (modal.value === 'delete-many') selectedIDs.value = []
    modal.value = ''
    await load()
  } catch (e) {
    formIssue.value = e.message
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <section class="copy-library-page">
    <div class="panel copy-hero">
      <div class="copy-hero-copy">
        <div class="copy-hero-title">
          <Shuffle />
          <strong>营销文案随机池</strong>
          <span class="copy-total-pill">共 {{ totalAll }} 条文案</span>
        </div>
        <p>
          在此维护多版本营销文案。编辑模板时，点击「精选内容」等参数右上角的
          <strong>从内容库随机抽</strong>（或在 HTML 源码中写 <code v-pre>{{内容库}}</code> /
          <code v-pre>{{内容库_分类名}}</code>），发送任务会为每封邮件自动随机抽取 1 条，显著降低内容重复风控。
        </p>
      </div>
      <div class="copy-hero-actions">
        <button class="btn" @click="openImport">
          <Upload />
          批量导入
        </button>
        <button class="btn primary" @click="openCreate">
          <Plus />
          新增文案
        </button>
      </div>
    </div>

    <div class="panel copy-toolbar">
      <div class="find copy-search">
        <Search />
        <input
          v-model="query"
          placeholder="搜索文案标题、正文或分类"
          aria-label="搜索营销文案"
          @input="scheduleSearch"
        />
        <button v-if="query" class="ico" aria-label="清空搜索" @click=";(query = ''), load()">
          <X />
        </button>
      </div>
      <div class="copy-cat-pills" role="tablist" aria-label="文案分类筛选">
        <button
          type="button"
          class="copy-cat-pill"
          :aria-selected="activeCategory === ''"
          @click="pickCategory('')"
        >
          全部
          <small>{{ totalAll }}</small>
        </button>
        <button
          v-for="cat in categories"
          :key="cat"
          type="button"
          class="copy-cat-pill"
          :aria-selected="activeCategory === cat"
          @click="pickCategory(cat)"
        >
          {{ cat }}
          <small>{{ categoryCounts[cat] || 0 }}</small>
        </button>
      </div>
    </div>

    <p v-if="issue" class="error" role="alert">
      {{ issue }}
      <button class="link" @click="load">重试</button>
    </p>

    <div v-if="items.length" class="between copy-batch-bar">
      <label class="copy-select-all">
        <input type="checkbox" :checked="allSelected" @change="toggleSelectAll" />
        全选当前列表（共 {{ total }} 条）
      </label>
      <button v-if="selectedIDs.length" class="btn danger copy-batch-del" @click="openBatchDelete">
        <Trash2 />
        删除所选 ({{ selectedIDs.length }})
      </button>
    </div>

    <div v-if="loading" class="panel copy-empty">
      <LoaderCircle class="spin" />
      <p>正在加载内容库…</p>
    </div>

    <div v-else-if="!items.length" class="panel copy-empty">
      <BookOpen />
      <h3>{{ query || activeCategory ? '当前筛选下暂无文案' : '营销文案库还是空的' }}</h3>
      <p>
        {{
          query || activeCategory
            ? '试试切换分类或清空搜索词，或者直接添加一条新文案。'
            : '可以单条新增，或一次粘贴多段文案（空行或 --- 分隔）批量入库，发送时每封邮件随机抽取一条。'
        }}
      </p>
      <div class="row">
        <button class="btn" @click="openImport">
          <Upload />
          批量粘贴文案
        </button>
        <button class="btn primary" @click="openCreate">
          <Plus />
          添加第一条文案
        </button>
      </div>
    </div>

    <div v-else class="copy-grid">
      <article
        v-for="row in items"
        :key="row.id"
        class="panel copy-card"
        :class="{ picked: selectedIDs.includes(row.id) }"
      >
        <div class="copy-card-head">
          <label class="copy-card-check">
            <input
              type="checkbox"
              :checked="selectedIDs.includes(row.id)"
              :aria-label="'选择文案 ' + row.title"
              @change="toggleSelect(row.id)"
            />
            <strong>{{ row.title || '未命名文案' }}</strong>
          </label>
          <span v-if="row.category" class="copy-cat-tag">{{ row.category }}</span>
        </div>
        <p class="copy-card-body">{{ row.content }}</p>
        <div class="copy-card-foot">
          <small>{{ [...row.content].length }} 字 · {{ localDate(row.updated, true) }}</small>
          <div class="copy-card-ops">
            <button class="ico" title="编辑文案" aria-label="编辑文案" @click="openEdit(row)">
              <PenLine />
            </button>
            <button class="ico bad" title="删除文案" aria-label="删除文案" @click="openDelete(row)">
              <Trash2 />
            </button>
          </div>
        </div>
      </article>
    </div>

    <Modal
      v-if="modal === 'edit'"
      :title="editing.id ? '编辑营销文案' : '新增营销文案'"
      wide
      :locked="busy"
      @close="closeModal"
    >
      <div class="copy-form-row">
        <label>
          标题 / 备注（可选）
          <input
            v-model="editing.title"
            maxlength="80"
            placeholder="留空自动提取首句"
            autocomplete="off"
          />
        </label>
        <label>
          分类标签（可选，如：拉新、上新、促活）
          <input
            v-model="editing.category"
            list="copy-category-suggestions"
            maxlength="34"
            placeholder="留空归入全部通用"
            autocomplete="off"
          />
          <datalist id="copy-category-suggestions">
            <option v-for="c in categories" :key="c" :value="c"></option>
          </datalist>
        </label>
      </div>
      <label class="copy-content-label">
        <span class="between">
          <span>营销文案正文（支持多行换行）</span>
          <small>{{ editingCountText }}</small>
        </span>
        <textarea
          v-model="editing.content"
          rows="7"
          placeholder="输入一条完整的营销文案，发送邮件时会自动保留换行…"
          autofocus
        ></textarea>
      </label>
      <p v-if="formIssue" class="error" role="alert">{{ formIssue }}</p>
      <template #foot>
        <button class="btn" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn primary" :disabled="busy" @click="saveSingle">
          <LoaderCircle v-if="busy" class="spin" />
          {{ editing.id ? '保存修改' : '加入内容库' }}
        </button>
      </template>
    </Modal>

    <Modal v-if="modal === 'import'" title="批量导入营销文案" wide :locked="busy" @close="closeModal">
      <div class="copy-import-controls">
        <div class="copy-sep-switch" role="group" aria-label="分段方式">
          <button
            type="button"
            :aria-pressed="importSeparator === 'blank'"
            @click="importSeparator = 'blank'"
          >
            空行分段
          </button>
          <button
            type="button"
            :aria-pressed="importSeparator === 'divider'"
            @click="importSeparator = 'divider'"
          >
            --- 分隔线
          </button>
          <button
            type="button"
            :aria-pressed="importSeparator === 'line'"
            @click="importSeparator = 'line'"
          >
            每行一条
          </button>
        </div>
        <label class="copy-import-cat">
          统一分类（可选）
          <input
            v-model="importCategory"
            list="copy-category-suggestions-import"
            maxlength="34"
            placeholder="留空不设分类"
            autocomplete="off"
          />
          <datalist id="copy-category-suggestions-import">
            <option v-for="c in categories" :key="c" :value="c"></option>
          </datalist>
        </label>
      </div>
      <label class="copy-content-label">
        <span class="between">
          <span>粘贴多段营销文案（单次最多 500 条）</span>
          <small>已识别 {{ parsedImportBlocks.length }} 条</small>
        </span>
        <textarea
          v-model="importText"
          rows="9"
          placeholder="示例：&#10;第一条营销文案内容（支持多行）&#10;第二行亮点说明&#10;&#10;第二条营销文案内容&#10;..."
          autofocus
        ></textarea>
      </label>
      <div v-if="parsedImportBlocks.length" class="copy-import-preview">
        <small>拆分预览（前 {{ Math.min(3, parsedImportBlocks.length) }} 条）：</small>
        <ol>
          <li v-for="(blk, idx) in parsedImportBlocks.slice(0, 3)" :key="idx">{{ blk }}</li>
        </ol>
      </div>
      <p v-if="formIssue" class="error" role="alert">{{ formIssue }}</p>
      <template #foot>
        <button class="btn" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn primary" :disabled="busy || !parsedImportBlocks.length" @click="confirmImport">
          <LoaderCircle v-if="busy" class="spin" />
          导入 {{ parsedImportBlocks.length }} 条文案
        </button>
      </template>
    </Modal>

    <Modal
      v-if="modal === 'delete' || modal === 'delete-many'"
      :title="modal === 'delete-many' ? '批量删除营销文案？' : '删除这条营销文案？'"
      :locked="busy"
      @close="closeModal"
    >
      <p>
        {{
          modal === 'delete-many'
            ? `确定删除已选中的 ${selectedIDs.length} 条文案？已创建的发送任务快照不受影响，删除后无法恢复。`
            : `确定删除「${deleteTarget?.title || '未命名文案'}」？已创建的发送任务快照不受影响。`
        }}
      </p>
      <p v-if="formIssue" class="error" role="alert">{{ formIssue }}</p>
      <template #foot>
        <button class="btn" :disabled="busy" @click="closeModal">取消</button>
        <button class="btn danger" :disabled="busy" @click="confirmDelete">
          <LoaderCircle v-if="busy" class="spin" />
          确认删除
        </button>
      </template>
    </Modal>
  </section>
</template>

<style scoped>
.copy-library-page {
  display: grid;
  gap: 14px;
}
.copy-hero {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 18px;
  padding: 18px 20px;
  flex-wrap: wrap;
}
.copy-hero-copy {
  flex: 1 1 380px;
  display: grid;
  gap: 6px;
  min-width: 0;
}
.copy-hero-title {
  display: flex;
  align-items: center;
  gap: 9px;
  flex-wrap: wrap;
}
.copy-hero-title svg {
  color: var(--accent);
}
.copy-total-pill {
  padding: 2px 9px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 560;
  color: var(--accent);
  background: var(--active);
}
.copy-hero-copy p {
  font-size: 13px;
  line-height: 1.65;
}
.copy-hero-actions {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
.copy-toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
  flex-wrap: wrap;
}
.copy-search {
  flex: 1 1 240px;
  max-width: 340px;
}
.copy-cat-pills {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.copy-cat-pill {
  padding: 5px 11px;
  min-height: 31px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--soft);
  color: var(--text);
  font-size: 12.5px;
  gap: 6px;
}
.copy-cat-pill small {
  font-size: 11px;
  opacity: 0.85;
}
.copy-cat-pill[aria-selected='true'] {
  background: var(--active);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
  color: var(--accent);
}
.copy-batch-bar {
  padding: 2px 4px;
}
.copy-select-all {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--muted);
  cursor: pointer;
}
.copy-select-all input {
  width: 16px;
  height: 16px;
}
.copy-batch-del {
  min-height: 34px;
  padding: 0 12px;
  font-size: 13px;
}
.copy-empty {
  display: grid;
  place-items: center;
  text-align: center;
  gap: 10px;
  padding: 46px 24px;
}
.copy-empty > svg {
  width: 34px;
  height: 34px;
  color: var(--accent);
}
.copy-empty p {
  max-width: 520px;
}
.copy-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(310px, 1fr));
  gap: 14px;
}
.copy-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 15px 16px;
  min-width: 0;
}
.copy-card.picked {
  border-color: var(--focus);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--focus) 16%, transparent);
}
.copy-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
}
.copy-card-check {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  cursor: pointer;
}
.copy-card-check input {
  width: 16px;
  height: 16px;
  flex: none;
}
.copy-card-check strong {
  font-size: 14px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.copy-cat-tag {
  flex: none;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 560;
  background: var(--soft);
  border: 1px solid var(--line);
  color: var(--accent);
}
.copy-card-body {
  font-size: 13px;
  line-height: 1.65;
  color: var(--text);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 5;
  -webkit-box-orient: vertical;
  overflow: hidden;
  flex: 1;
}
.copy-card-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--line);
}
.copy-card-foot small {
  font-size: 11.5px;
}
.copy-card-ops {
  display: inline-flex;
  gap: 2px;
}
.copy-form-row {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  margin-bottom: 12px;
}
.copy-content-label {
  display: grid;
  gap: 6px;
}
.copy-content-label textarea {
  min-height: 150px;
  line-height: 1.65;
}
.copy-import-controls {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.copy-sep-switch {
  display: inline-flex;
  padding: 3px;
  border-radius: 10px;
  background: var(--soft);
  border: 1px solid var(--line);
  gap: 3px;
}
.copy-sep-switch button {
  padding: 5px 11px;
  min-height: 30px;
  border-radius: 7px;
  font-size: 12.5px;
  color: var(--muted);
}
.copy-sep-switch button[aria-pressed='true'] {
  background: var(--paper);
  color: var(--accent);
  box-shadow: 0 1px 3px rgba(15, 23, 42, 0.08);
}
.copy-import-cat {
  flex: 1 1 200px;
  max-width: 260px;
}
.copy-import-preview {
  margin-top: 12px;
  padding: 10px 12px;
  border-radius: 10px;
  background: var(--soft);
  border: 1px solid var(--line);
  display: grid;
  gap: 6px;
}
.copy-import-preview ol {
  padding-left: 18px;
  display: grid;
  gap: 6px;
  font-size: 12.5px;
  color: var(--text);
}
.copy-import-preview li {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 76px;
  overflow: hidden;
}
@media (max-width: 640px) {
  .copy-form-row {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
