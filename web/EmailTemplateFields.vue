<script setup>
import { computed, useId, ref } from 'vue'
import { Shuffle, RefreshCw, Plus, LoaderCircle } from '@lucide/vue'
import { api, desk, notify } from './api'
import {
  emailAutomaticTemplateState,
  emailTemplateFieldIssue,
  renderEmailLivePreview,
  isCopyLibraryField,
  copyLibraryCategory,
  validCopyCategory,
  validEmailURL,
} from './emailTemplate'
import EmailHTMLPreview from './EmailHTMLPreview.vue'
import ProductTextStyle from './ProductTextStyle.vue'
import Modal from './Modal.vue'
const props = defineProps({
  item: Object,
  modelValue: { type: Object, default: () => ({}) },
  copyPools: { type: Object, default: () => ({}) },
  copyLibrary: {
    type: Object,
    default: () => ({ items: [], categories: [], categoryCounts: {}, totalAll: 0 }),
  },
  copySamples: { type: Object, default: () => ({}) },
  preview: { type: Boolean, default: true },
  context: { type: String, default: 'template' },
  productStyle: { type: Object, default: undefined },
})
const emit = defineEmits([
  'update:modelValue',
  'update:productStyle',
  'update:copyPools',
  'shuffleCopy',
  'copiesUpdated',
])
const activeStyle = computed(() =>
  props.productStyle === undefined ? props.item?.ProductStyle : props.productStyle,
)
const activeCopyPools = computed(() =>
  props.copyPools && typeof props.copyPools === 'object' ? props.copyPools : {},
)
const state = computed(() =>
  emailAutomaticTemplateState(
    { ...props.item, ProductStyle: activeStyle.value },
    props.modelValue,
    activeCopyPools.value,
    props.copySamples,
  ),
)
const livePreview = computed(
  () =>
    state.value.rendered ||
    renderEmailLivePreview(
      { ...props.item, ProductStyle: activeStyle.value },
      props.modelValue,
      activeCopyPools.value,
      props.copySamples,
    ),
)
const styleEditor = ref()
const prefix = useId(),
  controls = new Map()
const hasValues = computed(() =>
  state.value.staticFields.some((field) => {
    if (isBoundToCopyPool(field.name)) return false
    const value = String(props.modelValue[field.name] || '').trim()
    if (!value) return false
    if (field.type === 'url' && value === (desk.prefs.DefaultLink || '')) return false
    return true
  }),
)
const savingDefault = ref(false)
const quickAddOpen = ref(false)
const quickAddText = ref('')
const quickAddCategory = ref('')
const quickAddBusy = ref(false)
const quickAddIssue = ref('')

function isBoundToCopyPool(name) {
  return Object.hasOwn(activeCopyPools.value, name)
}
function boundCategoryOf(name) {
  return activeCopyPools.value[name] || ''
}
function poolCountFor(cat = '') {
  if (!cat) return props.copyLibrary?.totalAll || 0
  return props.copyLibrary?.categoryCounts?.[cat] || 0
}
function previewSampleFor(name) {
  const cat = boundCategoryOf(name)
  const key = cat ? `内容库_${cat}` : '内容库'
  return props.copySamples?.[key] || props.copySamples?.[cat] || props.copySamples?.[''] || ''
}
function toggleCopyPool(field) {
  const nextPools = { ...activeCopyPools.value }
  if (Object.hasOwn(nextPools, field.name)) {
    delete nextPools[field.name]
    emit('update:copyPools', nextPools)
    return
  }
  nextPools[field.name] = ''
  if (props.modelValue[field.name]) {
    const nextValues = { ...props.modelValue }
    delete nextValues[field.name]
    emit('update:modelValue', nextValues)
  }
  if (field.name === '产品名称' && activeStyle.value) emit('update:productStyle', null)
  emit('update:copyPools', nextPools)
}
function changeCopyCategory(name, category) {
  emit('update:copyPools', { ...activeCopyPools.value, [name]: category })
}
function openQuickAdd(category = '') {
  quickAddText.value = ''
  quickAddCategory.value = category || ''
  quickAddIssue.value = ''
  quickAddOpen.value = true
}
async function submitQuickAdd() {
  if (quickAddBusy.value) return
  quickAddIssue.value = ''
  const cat = (quickAddCategory.value || '').trim()
  if (!validCopyCategory(cat)) {
    quickAddIssue.value = '分类名称仅支持 1–34 位中英文、数字或下划线'
    return
  }
  if (!quickAddText.value.trim()) {
    quickAddIssue.value = '请输入至少一条营销文案'
    return
  }
  quickAddBusy.value = true
  try {
    const res = await api('copiesImport', {
      Copy: { RawText: quickAddText.value, Category: cat, Separator: 'blank' },
    })
    notify(`已向内容库添加 ${res.imported} 条营销文案`)
    quickAddOpen.value = false
    emit('copiesUpdated')
  } catch (e) {
    quickAddIssue.value = e.message
  } finally {
    quickAddBusy.value = false
  }
}
async function saveAsDefaultLink(raw) {
  const url = String(raw || '').trim()
  if (!validEmailURL(url) || savingDefault.value) return
  savingDefault.value = true
  try {
    const saved = await api('prefs', { Prefs: { ...desk.prefs, DefaultLink: url } })
    desk.prefs = { ...desk.prefs, ...saved, DefaultLink: saved?.DefaultLink || url }
    notify('已设为默认访问链接，后续打开模板将自动填入')
  } catch (e) {
    notify(e.message, 'error')
  } finally {
    savingDefault.value = false
  }
}
function valueOf(field) {
  return props.modelValue[field.name] || ''
}
function fieldIssue(field) {
  if (isBoundToCopyPool(field.name)) return ''
  const value = valueOf(field)
  return value || hasValues.value ? emailTemplateFieldIssue(field, value) : ''
}
function change(name, value) {
  emit('update:modelValue', { ...props.modelValue, [name]: value })
}
function counter(field) {
  const value = valueOf(field).replace(/\r\n?/g, '\n')
  return `${[...value].length} / ${field.maxLength} 字 · ${new TextEncoder().encode(value).length} / ${field.maxBytes} 字节`
}
function focusFirstIssue() {
  const first = state.value.staticFields.find((field) => fieldIssue(field))
  const input = first && controls.get(first.name)
  if (!input) return styleEditor.value?.focusFirstIssue() || false
  input.focus({ preventScroll: true })
  input.scrollIntoView({ block: 'center', behavior: 'instant' })
  return true
}
defineExpose({ focusFirstIssue })
</script>
<template>
  <section
    class="email-template-fields"
    :class="{ 'with-preview': preview && livePreview }"
    aria-label="HTML模板参数"
  >
    <div class="email-template-inputs">
      <p class="email-parameter-intro">
        文字支持 Enter 换行，预览和邮件正文保留换行；主题中的同一参数会合并为一行。
      </p>
      <div v-if="state.fields.length" class="email-parameter-grid">
        <div v-for="(field, index) in state.staticFields" :key="field.name" class="email-parameter-field">
          <div class="email-field-head">
            <label :for="`${prefix}-${index}`">{{ field.name }}</label>
            <div class="email-field-head-right">
              <button
                v-if="field.multiline"
                type="button"
                class="copy-pool-toggle"
                :class="{ active: isBoundToCopyPool(field.name) }"
                :aria-pressed="isBoundToCopyPool(field.name)"
                @click="toggleCopyPool(field)"
              >
                <Shuffle />
                {{ isBoundToCopyPool(field.name) ? '已绑定内容库' : '从内容库随机抽' }}
              </button>
              <small
                v-if="!isBoundToCopyPool(field.name)"
                :id="`${prefix}-${index}-count`"
                class="email-field-count"
                :class="{ bad: fieldIssue(field) }"
              >
                {{ counter(field) }}
              </small>
            </div>
          </div>
          <div v-if="isBoundToCopyPool(field.name)" class="copy-pool-bound-card">
            <div class="copy-pool-bound-top">
              <span class="copy-pool-bound-badge">
                每封邮件从营销文案库随机抽取 1 条
              </span>
              <span
                class="copy-pool-count-pill"
                :class="{ empty: poolCountFor(boundCategoryOf(field.name)) === 0 }"
              >
                {{
                  poolCountFor(boundCategoryOf(field.name)) > 0
                    ? `可用 ${poolCountFor(boundCategoryOf(field.name))} 条`
                    : '暂无文案'
                }}
              </span>
            </div>
            <div class="copy-pool-bound-controls">
              <select
                :aria-label="field.name + ' 文案库分类'"
                :value="boundCategoryOf(field.name)"
                @change="changeCopyCategory(field.name, $event.target.value)"
              >
                <option value="">全部内容库（{{ copyLibrary?.totalAll || 0 }} 条）</option>
                <option v-for="cat in copyLibrary?.categories || []" :key="cat" :value="cat">
                  分类：{{ cat }}（{{ copyLibrary?.categoryCounts?.[cat] || 0 }} 条）
                </option>
              </select>
              <button
                type="button"
                class="link copy-pool-action"
                :disabled="poolCountFor(boundCategoryOf(field.name)) < 2"
                @click="emit('shuffleCopy')"
              >
                <RefreshCw />
                换一条预览
              </button>
              <button
                type="button"
                class="link copy-pool-action"
                @click="openQuickAdd(boundCategoryOf(field.name))"
              >
                <Plus />
                添加文案
              </button>
              <button type="button" class="link subdued copy-pool-action" @click="toggleCopyPool(field)">
                改手动
              </button>
            </div>
            <p v-if="previewSampleFor(field.name)" class="copy-pool-sample">
              当前预览：{{ previewSampleFor(field.name) }}
            </p>
            <p v-else class="copy-pool-empty-hint">
              当前营销文案库暂无可用文案，点击上方「添加文案」粘贴几条即可用于随机发送。
            </p>
          </div>
          <template v-else>
          <textarea
            v-if="field.multiline"
            :id="`${prefix}-${index}`"
            :ref="(node) => (node ? controls.set(field.name, node) : controls.delete(field.name))"
            :aria-label="field.name"
            :aria-invalid="!!fieldIssue(field)"
            :aria-describedby="
              `${prefix}-${index}-hint ${prefix}-${index}-count` +
              (fieldIssue(field) ? ` ${prefix}-${index}-error` : '')
            "
            :value="valueOf(field)"
            rows="2"
            spellcheck="false"
            :placeholder="'请填写' + field.name + '，支持多行'"
            @input="change(field.name, $event.target.value)"
          ></textarea>
          <input
            v-else
            :id="`${prefix}-${index}`"
            :ref="(node) => (node ? controls.set(field.name, node) : controls.delete(field.name))"
            :aria-label="field.name"
            :aria-invalid="!!fieldIssue(field)"
            :aria-describedby="
              `${prefix}-${index}-hint ${prefix}-${index}-count` +
              (fieldIssue(field) ? ` ${prefix}-${index}-error` : '')
            "
            :value="valueOf(field)"
            :type="field.type === 'url' ? 'url' : 'text'"
            :inputmode="field.type === 'url' ? 'url' : field.type === 'code6' ? 'numeric' : 'text'"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            :placeholder="
              field.type === 'url'
                ? field.name === '重置密码链接'
                  ? 'https://example.org/reset?token=…'
                  : 'https://example.org/…'
                : '请填写' + field.name
            "
            @input="change(field.name, $event.target.value)"
          />
          <div class="email-field-foot">
            <small :id="`${prefix}-${index}-hint`" class="email-field-hint">
              {{
                field.multiline
                  ? 'Enter 换行 · 可拖动调整高度'
                  : field.type === 'url'
                    ? '完整 HTTPS 链接，无空格换行'
                    : '单行文本'
              }}
            </small>
            <div v-if="field.type === 'url'" class="email-link-defaults">
              <button
                v-if="validEmailURL(valueOf(field).trim()) && valueOf(field).trim() !== (desk.prefs.DefaultLink || '')"
                class="link"
                type="button"
                :disabled="savingDefault"
                @click="saveAsDefaultLink(valueOf(field))"
              >
                {{ savingDefault ? '保存中…' : '设为默认链接' }}
              </button>
              <span
                v-else-if="desk.prefs.DefaultLink && valueOf(field).trim() === desk.prefs.DefaultLink"
                class="email-default-badge"
              >
                已用默认链接
              </span>
              <button
                v-if="desk.prefs.DefaultLink && valueOf(field).trim() !== desk.prefs.DefaultLink"
                class="link"
                type="button"
                @click="change(field.name, desk.prefs.DefaultLink)"
              >
                填入默认链接
              </button>
            </div>
          </div>
          <p v-if="fieldIssue(field)" :id="`${prefix}-${index}-error`" class="email-field-error">
            {{ fieldIssue(field) }}
          </p>
          </template>
        </div>
      </div>
      <div v-if="state.automaticFields.length" class="email-automatic-grid">
        <div v-for="field in state.automaticFields" :key="field.name" class="email-automatic-field">
          <strong>{{ field.name }} · 自动参数</strong>
          <span>
            {{
              field.name === '用户名'
                ? '自动使用当前收件人邮箱'
                : field.name === '6位验证码'
                  ? context === 'message'
                    ? '软件随机生成6位，应用到本封后固定'
                    : '每位收件人随机生成6位，创建任务后固定'
                  : isCopyLibraryField(field.name)
                    ? copyLibraryCategory(field.name)
                      ? `每封邮件从内容库「${copyLibraryCategory(field.name)}」随机抽取 1 条，创建任务后固定`
                      : '每封邮件从营销文案库随机抽取 1 条，创建任务后固定'
                    : context === 'message'
                      ? '随机挑选自然礼貌表述，降低模板重复度'
                      : '每封邮件随机挑选自然礼貌表述，降低重复度，创建任务后固定'
            }}
          </span>
        </div>
      </div>
      <ProductTextStyle
        v-if="activeStyle || state.staticFields.some((field) => field.name === '产品名称')"
        ref="styleEditor"
        :model-value="activeStyle"
        @update:model-value="emit('update:productStyle', $event)"
      />
      <p v-if="state.issue && (hasValues || activeStyle)" class="email-template-issue warning" role="status">
        {{ state.issue }}
      </p>
    </div>
    <div v-if="preview && livePreview" class="email-template-live-preview">
      <p v-if="state.automaticFields.length" class="notice email-example-note">
        以下仅为示例预览：reader@example.org / 123456；实际内容由收件人分别替换。
      </p>
      <p class="email-subject-preview" aria-label="发送主题预览">
        主题：{{ livePreview.Subject || '（未设置）' }}
      </p>
      <EmailHTMLPreview :body="livePreview.Body" :scale="0.82" />
    </div>
    <Modal
      v-if="quickAddOpen"
      title="快速添加营销文案到内容库"
      :locked="quickAddBusy"
      @close="quickAddOpen = false"
    >
      <p>支持直接粘贴多段文案，用空行分隔会自动拆分成多条入库，立即用于随机预览和发送。</p>
      <label class="quick-copy-label">
        分类标签（可选）
        <input
          v-model="quickAddCategory"
          maxlength="34"
          placeholder="留空归入全部内容库"
          autocomplete="off"
        />
      </label>
      <label class="quick-copy-label">
        营销文案内容（多条之间留一个空行）
        <textarea
          v-model="quickAddText"
          rows="7"
          placeholder="第一条营销文案…&#10;&#10;第二条营销文案…"
          autofocus
        ></textarea>
      </label>
      <p v-if="quickAddIssue" class="error" role="alert">{{ quickAddIssue }}</p>
      <template #foot>
        <button class="btn" :disabled="quickAddBusy" @click="quickAddOpen = false">取消</button>
        <button class="btn primary" :disabled="quickAddBusy" @click="submitQuickAdd">
          <LoaderCircle v-if="quickAddBusy" class="spin" />
          保存到内容库
        </button>
      </template>
    </Modal>
  </section>
</template>
<style scoped>
.email-template-fields,
.email-template-inputs,
.email-template-live-preview,
.email-parameter-field {
  min-width: 0;
}
.email-template-fields.with-preview {
  display: grid;
  grid-template-columns: minmax(260px, 0.84fr) minmax(300px, 1.16fr);
  gap: 14px;
  align-items: start;
}
.email-template-fields.with-preview .email-parameter-grid {
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
}
.email-template-fields.with-preview .email-parameter-field textarea {
  min-height: 48px;
  max-height: 160px;
}
.email-template-live-preview {
  display: grid;
  gap: 8px;
  position: sticky;
  top: 0;
}
.email-template-live-preview :deep(.email-html-preview) {
  min-height: 400px;
  height: clamp(420px, 58vh, 620px);
}
.email-parameter-intro {
  color: var(--muted);
  font-size: 12px;
  line-height: 1.5;
}
.email-parameter-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px 12px;
  margin: 8px 0;
  align-items: start;
}
.email-parameter-field {
  display: grid;
  gap: 4px;
  align-content: start;
}
.email-field-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.email-field-head-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.copy-pool-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--border);
  background: var(--soft);
  color: var(--accent);
  font-size: 11.5px;
  font-weight: 560;
}
.copy-pool-toggle svg {
  width: 12px;
  height: 12px;
}
.copy-pool-toggle.active {
  background: var(--active);
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
}
.copy-pool-bound-card {
  display: grid;
  gap: 7px;
  padding: 9px 10px;
  border-radius: 9px;
  border: 1px dashed color-mix(in srgb, var(--accent) 45%, var(--border));
  background: var(--soft);
}
.copy-pool-bound-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.copy-pool-bound-badge {
  font-size: 12px;
  font-weight: 600;
  color: var(--accent);
}
.copy-pool-count-pill {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 560;
  background: var(--active);
  color: var(--accent);
}
.copy-pool-count-pill.empty {
  background: var(--warm);
  color: var(--warning);
}
.copy-pool-bound-controls {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.copy-pool-bound-controls select {
  flex: 1 1 140px;
  padding: 4px 8px;
  font-size: 12px;
  min-height: 29px;
}
.copy-pool-action {
  min-height: 26px;
  padding: 2px 6px;
  font-size: 11.5px;
  gap: 4px;
}
.copy-pool-action svg {
  width: 13px;
  height: 13px;
}
.copy-pool-sample {
  font-size: 12px;
  line-height: 1.5;
  color: var(--text);
  background: var(--paper);
  border: 1px solid var(--line);
  border-radius: 7px;
  padding: 6px 8px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.copy-pool-empty-hint {
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--warning);
}
.quick-copy-label {
  display: grid;
  gap: 6px;
  margin-top: 12px;
}
.email-parameter-field label {
  font-size: 12.5px;
  font-weight: 600;
}
.email-field-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  flex-wrap: wrap;
}
.email-parameter-field input,
.email-parameter-field textarea {
  width: 100%;
  min-width: 0;
  margin: 0;
  padding: 6px 10px;
  font-size: 13px;
}
.email-parameter-field textarea {
  min-height: 56px;
  max-height: 220px;
  field-sizing: content;
  line-height: 1.5;
  resize: vertical;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.email-parameter-field [aria-invalid='true'] {
  border-color: var(--coral);
}
.email-field-hint,
.email-field-count {
  color: var(--muted);
  font-size: 11px;
  line-height: 1.4;
  overflow-wrap: anywhere;
}
.email-field-count {
  font-variant-numeric: tabular-nums;
}
.email-link-defaults {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 10px;
  font-size: 11.5px;
}
.email-link-defaults .link {
  min-height: 24px;
  padding: 1px 6px;
  font-size: 11.5px;
}
.email-default-badge {
  color: var(--accent);
  font-weight: 500;
}
.email-field-error {
  color: var(--coral);
  font-size: 11.5px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.email-automatic-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 6px;
  margin: 8px 0 4px;
}
.email-automatic-field {
  display: grid;
  gap: 2px;
  padding: 7px 9px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--soft);
  font-size: 11.5px;
  min-width: 0;
}
.email-automatic-field strong {
  font-size: 12px;
}
.email-automatic-field span {
  color: var(--muted);
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.email-template-issue {
  margin-block: 8px;
  font-size: 12px;
}
.email-subject-preview {
  overflow-wrap: anywhere;
}
@media (max-width: 720px) {
  .email-template-fields.with-preview {
    grid-template-columns: minmax(0, 1fr);
  }
  .email-template-live-preview {
    position: static;
  }
}
@media (max-width: 600px) {
  .email-parameter-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
