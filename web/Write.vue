<script setup>
import { computed, ref, reactive, onMounted, onBeforeUnmount, nextTick, watch } from 'vue'
import {
  Paperclip,
  Send,
  PenLine,
  LayoutTemplate,
  ArrowLeft,
  Check,
  Save,
  Upload,
  X,
  RefreshCw,
  LoaderCircle,
  ShieldCheck,
} from '@lucide/vue'
import { api, desk, notify, byteLength, shortSize, revision, localDate, same } from './api'
import { htmlOf, textOf, sizeOf, allowedFiles, readAttachments } from './mailFormat'
import AddressBox from './AddressBox.vue'
import RichEditor from './RichEditor.vue'
import Delivery from './Delivery.vue'
import TemplatePicker from './TemplatePicker.vue'
import MailboxDialog from './MailboxDialog.vue'
import Modal from './Modal.vue'
import EmailHTMLPreview from './EmailHTMLPreview.vue'
import EmailTemplateFields from './EmailTemplateFields.vue'
import {
  emailAutomaticTemplateState,
  emailTemplateFields,
  renderEmailLivePreview,
  renderEmailRecipientTemplate,
  generateEmailCode,
  emailTemplateSaveSnapshot,
  emailTemplateConfig,
  retainEmailTemplateValues,
  retainEmailCopyPools,
  applyDefaultTemplateLink,
  isCopyLibraryField,
  copyLibraryCategory,
} from './emailTemplate'

const props = defineProps({ params: Object })
const emit = defineEmits(['go', 'sync'])
const source = props.params || {}
const isTemplate = source.Kind === 'template'
const mail = reactive({
  ID: source.ID || 0,
  Updated: source.Updated || '',
  Kind: isTemplate ? 'template' : 'draft',
  Sender: isTemplate ? '' : (source.Sender ?? desk.defaultSender),
  Recipient: isTemplate ? '' : source.Recipient || '',
  Subject: source.Subject || '',
  Body: source.Body || '',
  Format: source.Format || 'HTML',
  Label: isTemplate ? source.Label || '' : '',
  ProductStyle: source.ProductStyle ? { ...source.ProductStyle } : null,
})
if (!source.Format && source.Body) mail.Body = htmlOf(source)
const files = ref([]),
  ready = ref(false),
  pick = ref(),
  editor = ref(),
  bodyKey = ref(0),
  to = ref(),
  subject = ref(),
  sender = ref()
const issue = ref(''),
  saveIssue = ref(''),
  problem = ref(''),
  modal = ref(''),
  busy = ref(false),
  drag = ref(false),
  savedTime = ref(''),
  saving = ref(false),
  delivery = ref(null)
const count = ref(textOf(mail).length),
  dirty = ref(false)
const signatureAccount = ref(null)
const inserted = ref([])
const initialTemplateValues = source.TemplateValues ?? source.Values
const templateValues = ref(
    applyDefaultTemplateLink(
      mail,
      initialTemplateValues &&
        typeof initialTemplateValues === 'object' &&
        !Array.isArray(initialTemplateValues)
        ? initialTemplateValues
        : {},
      desk.prefs.DefaultLink,
    ),
  ),
  templateReplacement = ref(null)
const templateCopyPools = ref(
  source.CopyPools && typeof source.CopyPools === 'object' && !Array.isArray(source.CopyPools)
    ? { ...source.CopyPools }
    : {},
)
const copyLibrary = ref({ items: [], categories: [], categoryCounts: {}, totalAll: 0 })
const copyPreviewTick = ref(0)
async function loadCopyLibrary() {
  try {
    const res = await api('copiesList', { Copy: { Limit: 500 } })
    if (!destroyed && res) copyLibrary.value = res
  } catch {
    // Copy library is optional until the user binds a template field to it.
  }
}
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
  for (const [cat, rows] of byCat.entries()) {
    map[cat] = rows[tick % rows.length]
  }
  return map
})
function pickRandomCopyForField(fieldName) {
  const list = copyLibrary.value?.items || []
  const cat = copyLibraryCategory(fieldName)
  const pool = cat ? list.filter((r) => r.category === cat) : list
  if (!pool.length) return ''
  const arr = new Uint32Array(1)
  crypto.getRandomValues(arr)
  return pool[arr[0] % pool.length].content
}
const emailState = computed(() =>
  mail.Format === 'EmailHTML'
    ? emailAutomaticTemplateState(mail, templateValues.value, templateCopyPools.value, copySamples.value)
    : null,
)
const liveEmailPreview = computed(() =>
  mail.Format === 'EmailHTML'
    ? renderEmailLivePreview(mail, templateValues.value, templateCopyPools.value, copySamples.value)
    : null,
)
const previewScale = ref(0.85)
const parameterEditor = ref(),
  saveError = ref(),
  lastValidEmailPreview = ref(null)
watch(
  emailState,
  (state) => {
    if (state?.rendered) lastValidEmailPreview.value = state.rendered
  },
  { immediate: true },
)
const previewBody = computed(
  () =>
    emailState.value?.rendered?.Body ||
    liveEmailPreview.value?.Body ||
    lastValidEmailPreview.value?.Body ||
    mail.Body,
)
const previewSubject = computed(
  () =>
    emailState.value?.rendered?.Subject ||
    liveEmailPreview.value?.Subject ||
    lastValidEmailPreview.value?.Subject ||
    mail.Subject,
)
const recipientParametersFor = ref('')
const configRecovered = ref(false)
let originalSignatureCheck

// Match complete lines, not a name or contact detail embedded in prose.
function normalizedLines(value) {
  return value.replace(/\r\n?/g, '\n')
}
function signatureAtEnd(body, text) {
  return ('\n' + body.trimEnd()).endsWith('\n' + text)
}
function signatureBlock(body, text) {
  return ('\n' + body.trimEnd() + '\n').includes('\n' + text + '\n')
}
function rememberSignature(sender, text) {
  inserted.value = inserted.value.filter((s) => s.text !== text).concat({ sender, text })
}
const signatureWarning = computed(() => {
  const others = inserted.value.filter((s) => !same(s.sender, mail.Sender))
  if (!others.length || !mail.Sender) return ''
  const body = normalizedLines(textOf(mail))
  const stale = others.find((s) => signatureBlock(body, s.text))
  return stale ? '正文仍包含 ' + stale.sender + ' 的签名。更换发件邮箱后，请核对署名和联系方式。' : ''
})
const actualSize = computed(() => files.value.reduce((sum, f) => sum + sizeOf(f), 0))
const auto = computed(
  () =>
    !isTemplate && desk.prefs.Autosave && !(mail.Format === 'EmailHTML' && emailState.value?.fields.length),
)
let timer,
  revisionNumber = 0,
  writer = null,
  destroyed = false,
  pendingSave = null
const needsCopy = ref(false)
const label = computed(() => {
  if (saving.value) return '正在保存…'
  if (saveIssue.value) return '保存失败'
  if (dirty.value) return auto.value ? '等待自动保存' : '尚未保存'
  if (savedTime.value) return '已保存 ' + savedTime.value
  if (mail.ID) return '上次保存 ' + localDate(mail.Updated, true)
  return auto.value ? '已开启自动保存' : ''
})
async function loadFiles() {
  problem.value = ''
  try {
    if (mail.ID && !isTemplate) files.value = await api('files', { Item: revision(mail) })
    if (mail.ID && isTemplate && mail.Format === 'EmailHTML') {
      const config = emailTemplateConfig(await api('templateConfig', { Item: revision(mail) }))
      if (destroyed) return
      mail.Subject = config.Subject
      mail.Body = config.Body
      templateValues.value = config.Values
      templateValues.value = applyDefaultTemplateLink(mail, templateValues.value, desk.prefs.DefaultLink)
      templateCopyPools.value = config.CopyPools ? { ...config.CopyPools } : {}
      mail.ProductStyle = config.ProductStyle || null
      configRecovered.value = config.recovered
      count.value = textOf(mail).length
    }
    ready.value = true
    await nextTick()
    if (!mail.ID && mail.Sender && !mail.Recipient && !isTemplate && matchMedia('(min-width:800px)').matches)
      to.value?.focus()
  } catch (e) {
    problem.value = e.message
  }
}
function touched() {
  if (!ready.value) return
  clearTimeout(timer)
  if (
    !isTemplate &&
    !mail.ID &&
    !pendingSave &&
    !needsCopy.value &&
    !saving.value &&
    !mail.Subject.trim() &&
    !count.value &&
    !mail.Recipient &&
    !files.value.length
  ) {
    dirty.value = false
    issue.value = ''
    saveIssue.value = ''
    return
  }
  dirty.value = true
  revisionNumber++
  issue.value = ''
  if (auto.value && !needsCopy.value) timer = setTimeout(() => flush().catch(() => {}), 1400)
}
function changeBody(text, length) {
  mail.Body = text
  count.value = length
  touched()
}
function changeTemplateValues(values) {
  templateValues.value = values
  if (isTemplate) touched()
}
function changeCopyPools(pools) {
  templateCopyPools.value = pools
  if (isTemplate) touched()
}
function changeProductStyle(style) {
  mail.ProductStyle = style
  if (isTemplate) touched()
}
function editAddress(key, v) {
  mail[key] = v
  if (key === 'Sender') checkOriginalSignature()
  touched()
}
function freeze() {
  const { ProductStyle, ...plain } = mail
  return {
    Item: {
      ...plain,
      ...(isTemplate && mail.Format === 'EmailHTML' && ProductStyle
        ? { ProductStyle: { ...ProductStyle } }
        : {}),
      ...(isTemplate && mail.Format === 'EmailHTML' && Object.keys(templateCopyPools.value).length
        ? { CopyPools: { ...templateCopyPools.value } }
        : {}),
      Subject: mail.Subject.trim(),
      Sender: mail.Sender.trim(),
      Recipient: mail.Recipient.trim(),
    },
    Files: files.value.map((f) => ({ ...f })),
  }
}
function checkSize() {
  if (mail.Format === 'EmailHTML' && !isTemplate) {
    if (emailState.value?.issue) throw Error(emailState.value.issue)
    if (emailTemplateFields(mail).length) throw Error('请先填写参数并点击“应用参数到正文”')
  }
  if (byteLength(mail.Subject) > 512) throw Error('邮件主题超过 512 字节，请缩短后重试')
  if (byteLength(mail.Body) > 65536) throw Error('正文超过 64 KiB，请缩短或改为附件')
}
// At most one draft POST is active. Preserve input entered during an in-flight
// save. Only the server-assigned revision and ID are merged into the editor;
// canonical template source and static input values remain available to edit.
async function processQueue() {
  saving.value = true
  try {
    while (dirty.value && !destroyed) {
      if (needsCopy.value) throw Error(saveIssue.value)
      // If the response was lost, retry the same snapshot with the same key.
      // Later edits follow as a new revision only after the ID is known.
      if (!pendingSave) {
        checkSize()
        const snapshot = freeze()
        if (isTemplate && mail.Format === 'EmailHTML')
          Object.assign(snapshot, emailTemplateSaveSnapshot(snapshot.Item, templateValues.value))
        pendingSave = {
          seq: revisionNumber,
          request: { ...snapshot, SaveKey: crypto.randomUUID() },
        }
      }
      const { seq, request } = pendingSave
      const first = !request.Item.ID
      const item = await api('save', request)
      pendingSave = null
      mail.ID = item.ID
      mail.Updated = item.Updated
      if (first) emit('sync')
      dirty.value = seq !== revisionNumber
      savedTime.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
      saveIssue.value = ''
    }
  } catch (e) {
    if (!e.uncertain) pendingSave = null
    if (/已更改或删除|已在其他窗口更改或删除/.test(e.message)) needsCopy.value = true
    saveIssue.value = e.message
    throw e
  } finally {
    saving.value = false
  }
}
async function flush() {
  clearTimeout(timer)
  if (writer) await writer
  if (!dirty.value) return
  if (!writer) {
    writer = processQueue().finally(() => {
      writer = null
    })
  }
  await writer
}
async function save(copy = false) {
  if (busy.value || !ready.value || saving.value) return
  if (isTemplate && (!mail.Label.trim() || !textOf(mail).trim())) {
    issue.value = '请填写模板名和正文，再保存模板。'
    return
  }
  if (!mail.Subject.trim() && !count.value && !files.value.length && !mail.Recipient && !mail.ID) {
    issue.value = '请先填写主题、正文或收件人。'
    return
  }
  busy.value = true
  try {
    if (copy) {
      mail.ID = 0
      mail.Updated = ''
      needsCopy.value = false
      pendingSave = null
    }
    if (!mail.ID || copy || isTemplate) dirty.value = true
    await flush()
    notify(isTemplate ? '模板已保存' : copy ? '已另存为新草稿' : '草稿已保存')
    if (isTemplate) {
      busy.value = false
      emit('go', 'template')
    }
  } catch {
    busy.value = false
    await nextTick()
    if (!parameterEditor.value?.focusFirstIssue()) {
      saveError.value?.focus({ preventScroll: true })
      saveError.value?.scrollIntoView({ block: 'center', behavior: 'instant' })
    }
  } finally {
    busy.value = false
  }
}
async function canLeave() {
  if (busy.value || delivery.value || modal.value) return 'blocked'
  if (auto.value && dirty.value && !saveIssue.value) {
    try {
      await flush()
    } catch {}
  }
  if (saving.value) return 'blocked'
  return dirty.value ? 'ask' : 'ok'
}
function exitEditor() {
  emit('go', isTemplate ? 'template' : mail.ID ? 'draft' : 'account')
}
async function addFiles(list) {
  if (isTemplate || busy.value || !list.length) return
  busy.value = true
  issue.value = ''
  try {
    files.value = await readAttachments(files.value, [...list])
    touched()
  } catch (e) {
    issue.value = e.message
  } finally {
    busy.value = false
    if (pick.value) pick.value.value = ''
  }
}
function drop(e) {
  drag.value = false
  if (e.dataTransfer?.files?.length) addFiles(e.dataTransfer.files)
}
function insertTemplate(i) {
  if (i.Format === 'EmailHTML' || mail.Format === 'EmailHTML') {
    if (mail.Body.trim()) {
      templateReplacement.value = i
      modal.value = 'replace-template'
      return
    }
    return replaceWithTemplate(i)
  }
  if (!mail.Subject.trim()) mail.Subject = i.Subject
  editor.value.addEnd(mail.Format === 'HTML' ? i : { Body: textOf(i) })
  modal.value = ''
  touched()
}
function replaceWithTemplate(item = templateReplacement.value) {
  if (!item) return
  if (!mail.Subject.trim()) mail.Subject = item.Subject
  mail.Body = item.Body || ''
  mail.Format = item.Format || 'Text'
  mail.ProductStyle = item.ProductStyle ? { ...item.ProductStyle } : null
  recipientParametersFor.value = ''
  templateValues.value = applyDefaultTemplateLink(mail, {}, desk.prefs.DefaultLink)
  templateCopyPools.value = item.CopyPools ? { ...item.CopyPools } : {}
  templateReplacement.value = null
  modal.value = ''
  count.value = textOf(mail).length
  bodyKey.value++
  touched()
}
function cancelReplacement() {
  modal.value = ''
  templateReplacement.value = null
}
function applyParameters() {
  if (!emailState.value?.rendered) return
  try {
    const automatic = emailState.value.automaticFields.length > 0
    if (!isTemplate && automatic && !mail.Recipient.trim())
      throw Error('请先填写当前收件人邮箱，再应用自动参数')
    const pickedCopies = {}
    for (const field of emailState.value.automaticFields) {
      if (isCopyLibraryField(field.name)) pickedCopies[field.name] = pickRandomCopyForField(field.name)
    }
    const rendered = isTemplate
      ? emailState.value.staticRendered
      : renderEmailRecipientTemplate(
          mail,
          templateValues.value,
          mail.Recipient.trim(),
          emailState.value.automaticFields.some((field) => field.name === '6位验证码')
            ? generateEmailCode()
            : '',
          templateCopyPools.value,
          pickedCopies,
        )
    mail.Subject = rendered.Subject
    mail.Body = rendered.Body
    mail.ProductStyle = null
    templateValues.value = {}
    templateCopyPools.value = {}
    count.value = textOf(mail).length
    if (!isTemplate && automatic) recipientParametersFor.value = mail.Recipient.trim()
    touched()
    if (isTemplate)
      notify(
        automatic
          ? '静态参数已应用，用户名和验证码仍保留自动占位符；请手动保存模板'
          : '静态参数已应用为固定内容，尚未保存；请点击保存模板',
      )
    else if (automatic) notify('已为当前收件人生成并固定本封参数，保存或重开不会重新生成')
  } catch (error) {
    issue.value = error.message
  }
}
function changeEmailSource() {
  templateValues.value = retainEmailTemplateValues(mail, templateValues.value)
  templateCopyPools.value = retainEmailCopyPools(mail, templateCopyPools.value)
  count.value = textOf(mail).length
  touched()
}
// A reopened draft has no in-memory insertion history. Look up only its original
// sender, once, on a sender change, and only trust an exact saved footer.
function checkOriginalSignature() {
  const original = source.Sender
  if (
    originalSignatureCheck ||
    !source.ID ||
    isTemplate ||
    !source.Body ||
    !original ||
    !mail.Sender ||
    same(original, mail.Sender) ||
    inserted.value.some((s) => same(s.sender, original))
  )
    return
  originalSignatureCheck = api('signature', { Item: { Sender: original } })
    .then((raw) => {
      if (destroyed || !raw) return
      const text = normalizedLines(raw)
      if (
        signatureAtEnd(normalizedLines(textOf(source)), text) &&
        !inserted.value.some((s) => s.text === text)
      )
        rememberSignature(original, text)
    })
    .catch(() => {
      // Old drafts remain editable even after their original mailbox was removed.
    })
}
function insertSignature(address, raw, saved = false) {
  if (!same(address, mail.Sender)) {
    issue.value = '发件邮箱已变更，请重新插入签名'
    return
  }
  const text = normalizedLines(raw)
  const body = normalizedLines(textOf(mail))
  const known = inserted.value.some((s) => s.text === text && same(s.sender, address))
  if (signatureAtEnd(body, text) || (known && signatureBlock(body, text))) {
    rememberSignature(address, text)
    notify(saved ? '签名已保存，正文已有此签名' : '此签名已在正文中')
    return
  }
  editor.value.addEnd({ Body: text })
  rememberSignature(address, text)
  if (saved) notify('签名已保存并插入正文')
}
function closeSignature() {
  signatureAccount.value = null
  modal.value = ''
}
async function signatureSaved(text) {
  const address = signatureAccount.value.Sender
  closeSignature()
  await nextTick()
  if (!destroyed) insertSignature(address, text, true)
}
async function sign() {
  if (busy.value || modal.value || !ready.value) return
  issue.value = ''
  if (!mail.Sender) {
    issue.value = '请先选择发件邮箱'
    sender.value?.focus()
    return
  }
  busy.value = true
  try {
    const capturedSender = mail.Sender
    const request = { Item: { Sender: capturedSender } }
    const raw = await api('signature', request)
    if (raw) return insertSignature(capturedSender, raw)
    // Only the first-time setup needs an account revision for a guarded write.
    const { item, text } = await api('signatureInfo', request)
    if (!same(item.Sender, capturedSender) || !same(capturedSender, mail.Sender))
      throw Error('发件邮箱已变更，请重新插入签名')
    if (text) return insertSignature(capturedSender, text)
    signatureAccount.value = item
    modal.value = 'sign'
  } catch (e) {
    issue.value = e.message
  } finally {
    busy.value = false
  }
}
function selectFormat() {
  if (['HTML', 'EmailHTML'].includes(mail.Format) && mail.Body) {
    modal.value = 'plain'
    return
  }
  convert()
}
function convert() {
  if (['HTML', 'EmailHTML'].includes(mail.Format)) {
    mail.Body = textOf(mail)
    mail.Format = 'Text'
  } else {
    mail.Body = htmlOf(mail)
    mail.Format = 'HTML'
  }
  count.value = textOf(mail).length
  modal.value = ''
  bodyKey.value++
  touched()
}
async function preview() {
  if (busy.value || delivery.value || !ready.value) return
  issue.value = ''
  if (recipientParametersFor.value && mail.Recipient.trim() !== recipientParametersFor.value) {
    issue.value = '正文自动参数已绑定原收件人，请重新插入参数模板并为新收件人应用参数。'
    return
  }
  if (!mail.Sender) {
    issue.value = '请选择发件邮箱'
    sender.value?.focus()
    return
  }
  if (!mail.Recipient) {
    issue.value = '请填写一个收件邮箱'
    to.value?.focus()
    return
  }
  if (!mail.Subject.trim()) {
    issue.value = '请填写主题'
    subject.value?.focus()
    return
  }
  if (!count.value || !textOf(mail).trim()) {
    issue.value = '请填写正文'
    editor.value?.focus()
    return
  }
  busy.value = true
  try {
    // Auto-apply filled EmailHTML parameters when sending so users don't have
    // to click "应用参数到正文" separately before previewing/sending.
    if (mail.Format === 'EmailHTML' && !isTemplate && emailState.value?.fields.length) {
      if (!emailState.value.rendered) {
        throw Error(emailState.value.issue || '请先填写完整 HTML 邮件模板参数')
      }
      applyParameters()
    }
    checkSize()
    if (!mail.ID) dirty.value = true
    await flush()
    const seq = revisionNumber
    const snapshot = freeze()
    const { Review, Login, ...prepared } = await api('preview', snapshot)
    snapshot.Item = prepared
    if (Review) snapshot.Review = Review
    if (Login) snapshot.Login = Login
    if (originalSignatureCheck) await originalSignatureCheck
    if (signatureWarning.value) snapshot.SignatureWarning = signatureWarning.value
    if (seq !== revisionNumber) {
      issue.value = '内容已更新，请检查后重新预览'
      return
    }
    delivery.value = snapshot
  } catch (e) {
    issue.value = e.message
  } finally {
    busy.value = false
  }
}
function sent(message) {
  clearTimeout(timer)
  delivery.value = null
  dirty.value = false
  notify(message)
  emit('go', 'log')
}
function addAddress(v) {
  if (v) editAddress('Sender', v)
  emit('sync')
  modal.value = ''
}
function onKey(e) {
  if (e.isComposing || !(e.ctrlKey || e.metaKey) || document.querySelector('dialog[open]')) return
  if (e.key.toLowerCase() === 's') {
    e.preventDefault()
    e.stopPropagation()
    if (!e.repeat) save()
  }
  if (e.key === 'Enter' && !isTemplate) {
    e.preventDefault()
    e.stopPropagation()
    if (!e.repeat) preview()
  }
}
function unload(e) {
  if (dirty.value || delivery.value || saving.value) {
    e.preventDefault()
    e.returnValue = ''
  }
}
function onVisibility() {
  if (document.hidden && auto.value && dirty.value && !saving.value && !saveIssue.value)
    flush().catch(() => {})
}
onMounted(() => {
  loadFiles()
  loadCopyLibrary()
  document.addEventListener('keydown', onKey, true)
  window.addEventListener('beforeunload', unload)
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  destroyed = true
  clearTimeout(timer)
  document.removeEventListener('keydown', onKey, true)
  window.removeEventListener('beforeunload', unload)
  document.removeEventListener('visibilitychange', onVisibility)
})
defineExpose({ canLeave })
function removeFile(index) {
  files.value.splice(index, 1)
  touched()
}
function showHistory() {
  delivery.value = null
  emit('go', 'log')
}
</script>
<template>
  <div class="between compose-caption">
    <button class="link subdued" @click="exitEditor">
      <ArrowLeft />
      返回
    </button>
    <small v-if="ready" class="save-state" :class="{ bad: saveIssue }" role="status">
      <LoaderCircle v-if="saving" class="spin" />
      <Check v-else-if="label && !saveIssue && !dirty" />
      {{ label }}
    </small>
  </div>
  <p class="error" role="alert" v-if="problem">
    {{ problem }}
    <button class="link" @click="loadFiles">重试</button>
  </p>
  <div
    v-if="ready"
    class="panel composer"
    :inert="busy"
    @dragover.prevent="!isTemplate && (drag = true)"
    @dragleave="
      (e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) drag = false
      }
    "
    @drop.prevent="drop"
  >
    <div v-if="drag && !isTemplate" class="drop-area">
      <Upload />
      松开以添加附件
    </div>
    <div v-if="!isTemplate">
      <AddressBox
        ref="sender"
        sender
        :model-value="mail.Sender"
        @update:model-value="(v) => editAddress('Sender', v)"
        @add="modal = 'add'"
        @problem="(v) => (issue = v)"
      />
      <AddressBox
        ref="to"
        :model-value="mail.Recipient"
        @update:model-value="(v) => editAddress('Recipient', v)"
        @problem="(v) => (issue = v)"
      />
    </div>
    <div class="editor-line" v-else>
      <label for="label">模板名</label>
      <input
        id="label"
        placeholder="便于查找的名称"
        maxlength="24"
        autocomplete="off"
        v-model="mail.Label"
        @input="touched"
      />
    </div>
    <p v-if="isTemplate" class="template-editor-note">
      {{
        mail.Format === 'EmailHTML'
          ? '填写参数后直接保存，重新打开仍可修改参数；发件邮箱和客户在发送任务中选择。'
          : '配置主题与正文，发件邮箱和客户名单在发送任务中选择。名称用于模板库检索，保存模板不会发送邮件。'
      }}
    </p>
    <p v-if="configRecovered" class="notice template-config-recovered">
      已恢复此模板的可编辑参数，保存后会保留配置；原客户、任务和邮件内容不受影响。
    </p>
    <div class="editor-line">
      <label for="subject">主题</label>
      <input
        id="subject"
        ref="subject"
        autocomplete="off"
        v-model="mail.Subject"
        maxlength="512"
        placeholder="请输入邮件主题"
        @input="touched"
      />
    </div>
    <div class="editor-main" :key="bodyKey">
      <div v-if="mail.Format === 'EmailHTML'" class="email-source-editor">
        <p class="notice email-editor-banner">完整 HTML 邮件 · 保留原布局 · 隔离预览，不加载外部资源</p>
        <div
          class="email-editor-workbench"
          :class="{ split: emailState?.fields.length || mail.ProductStyle }"
        >
          <div
            v-if="emailState?.fields.length || mail.ProductStyle"
            class="email-editor-pane"
          >
            <div class="email-pane-head">
              <strong>文案与参数</strong>
              <small>输入即时同步到右侧</small>
            </div>
            <EmailTemplateFields
              v-if="emailState?.fields.length || mail.ProductStyle"
              ref="parameterEditor"
              :item="mail"
              :model-value="templateValues"
              @update:model-value="changeTemplateValues"
              :copy-pools="templateCopyPools"
              @update:copy-pools="changeCopyPools"
              :copy-library="copyLibrary"
              :copy-samples="copySamples"
              @shuffle-copy="copyPreviewTick++"
              @copies-updated="loadCopyLibrary"
              :product-style="mail.ProductStyle"
              @update:product-style="changeProductStyle"
              :preview="false"
              :context="isTemplate ? 'template' : 'message'"
            />
            <button
              v-if="!isTemplate && emailState?.fields.length"
              class="btn primary"
              :disabled="!emailState?.rendered"
              @click="applyParameters"
            >
              应用参数到正文
            </button>
            <p v-if="isTemplate && emailState?.fields.length" class="notice email-pane-note">
              参数与原模板一起保存；全部留空可保留原始占位符。保存不会发送邮件。
            </p>
            <p v-if="emailState?.automaticFields.length" class="notice email-example-note email-pane-note">
              右侧预览仅为示例：reader@example.org / 123456，不是真实收件人与验证码，不会发送。{{
                isTemplate
                  ? '任务创建时每位收件人独立生成并固定。'
                  : '请先填写本封收件邮箱，再点击应用参数生成本封内容。'
              }}
            </p>
          </div>
          <div class="email-preview-pane">
            <div class="email-pane-head">
              <strong>实时效果展示</strong>
              <div class="email-preview-tools">
                <div class="email-zoom-group" role="group" aria-label="预览缩放">
                  <button
                    v-for="z in [0.75, 0.85, 1]"
                    :key="z"
                    type="button"
                    :aria-pressed="previewScale === z"
                    @click="previewScale = z"
                  >
                    {{ Math.round(z * 100) }}%
                  </button>
                </div>
                <span
                  class="email-preview-badge"
                  :class="{ stale: emailState?.issue && !liveEmailPreview }"
                >
                  {{
                    !emailState?.issue
                      ? '实时同步'
                      : liveEmailPreview
                        ? '实时预览'
                        : '待修正'
                  }}
                </span>
              </div>
            </div>
            <p v-if="emailState?.issue && !emailState?.fields.length" class="error" role="alert">
              {{ emailState.issue }}
            </p>
            <p v-if="emailState?.fields.length" class="email-subject-preview" aria-label="发送主题预览">
              <span>发送主题</span>
              {{ previewSubject || '（未设置）' }}
              <small>正文换行会保留；主题自动合为一行，最多 512 字节。</small>
            </p>
            <p
              v-if="emailState?.issue && !liveEmailPreview && lastValidEmailPreview"
              class="email-preview-stale"
              role="status"
            >
              预览尚未更新：请先修正左侧参数；当前保留最近一次有效预览。
            </p>
            <EmailHTMLPreview :body="previewBody" :scale="previewScale" />
          </div>
        </div>
        <details class="email-source-details">
          <summary>编辑HTML源码</summary>
          <label for="email-html-source">HTML源码（完整文档）</label>
          <textarea
            id="email-html-source"
            aria-label="HTML源码（完整文档）"
            v-model="mail.Body"
            spellcheck="false"
            @input="changeEmailSource"
          ></textarea>
        </details>
      </div>
      <RichEditor
        v-else
        ref="editor"
        :format="mail.Format"
        :initial="mail.Body"
        @change="changeBody"
        @drop-files="addFiles"
        @problem="(v) => (issue = v)"
      />
    </div>
    <div class="file-tray" v-if="files.length">
      <span class="chip" v-for="(f, k) in files" :key="f.Name">
        <Paperclip />
        <span :title="f.Name">{{ f.Name }}</span>
        <small>{{ shortSize(sizeOf(f)) }}</small>
        <button class="ico" :aria-label="'移除附件 ' + f.Name" :disabled="busy" @click="removeFile(k)">
          <X />
        </button>
      </span>
      <small>共 {{ shortSize(actualSize) }} / 2 MiB</small>
    </div>
    <div class="editor-tools">
      <input
        hidden
        aria-label="选择文件"
        ref="pick"
        type="file"
        :accept="allowedFiles"
        multiple
        @change="addFiles($event.target.files)"
      />
      <template v-if="!isTemplate">
        <button
          class="link"
          title="最多 5 个，合计 2 MiB：PDF、Office 文档、TXT、CSV、JPG 和 PNG"
          :disabled="busy"
          @click="pick.click()"
        >
          <Paperclip />
          附件
        </button>
        <button class="link" @click="modal = 'insert'" :disabled="busy">
          <LayoutTemplate />
          模板
        </button>
        <button
          class="link"
          @click="sign"
          :disabled="busy || mail.Format === 'EmailHTML'"
          :title="mail.Format === 'EmailHTML' ? '完整HTML邮件请在源码中编辑署名，避免破坏布局' : ''"
        >
          <PenLine />
          签名
        </button>
      </template>
      <button
        class="link format"
        @click="selectFormat"
        :disabled="busy"
        :title="['HTML', 'EmailHTML'].includes(mail.Format) ? '切换到纯文本' : '切换到富文本'"
      >
        {{ mail.Format === 'EmailHTML' ? '完整HTML' : mail.Format === 'HTML' ? '富文本' : '纯文本' }}
        <RefreshCw />
      </button>
      <small>{{ count.toLocaleString('zh-CN') }} 字</small>
    </div>
    <div ref="saveError" tabindex="-1" class="error" role="alert" v-if="issue || saveIssue">
      {{ saveIssue || issue }}
      <button v-if="saveIssue && needsCopy" class="link" @click="save(true)">
        另存为新{{ isTemplate ? '模板' : '草稿' }}
      </button>
    </div>
    <p v-if="signatureWarning" class="signature-warning warning" role="status">{{ signatureWarning }}</p>
    <div class="editor-footer" :class="{ 'template-save-bar': isTemplate }">
      <small v-if="isTemplate" class="template-save-hint push" :class="{ bad: saveIssue }" role="status">
        {{ saveIssue ? '保存未完成，输入已保留' : dirty ? '有未保存修改 · Ctrl + S 保存' : '模板保存在本机' }}
      </small>
      <small class="push" v-if="!isTemplate">
        <ShieldCheck />
        {{ auto ? '登录后还需确认，不会自动发送' : '预览前会保存草稿和附件，不会自动发送' }}
      </small>
      <button
        class="btn"
        :class="{ primary: isTemplate }"
        :disabled="busy || saving"
        title="Ctrl + S"
        @click="save()"
      >
        <Save />
        {{ isTemplate ? '保存模板' : '保存草稿' }}
      </button>
      <button
        v-if="!isTemplate"
        class="btn primary"
        :disabled="busy || needsCopy"
        @click="preview"
        title="Ctrl + Enter"
      >
        <Send />
        {{ auto ? '预览发送' : '保存并预览' }}
      </button>
    </div>
  </div>
  <p v-if="!isTemplate" class="privacy">
    <Paperclip />
    支持 PDF、Office 文档、TXT、CSV、JPG 和 PNG，最多 5 个，合计 2 MiB。
  </p>
  <MailboxDialog v-if="modal === 'add'" kind="one" @changed="addAddress" @close="modal = ''" />
  <MailboxDialog
    v-if="modal === 'sign'"
    kind="sign"
    :rows="[signatureAccount]"
    @insert-signature="signatureSaved"
    @close="closeSignature"
  />
  <TemplatePicker v-if="modal === 'insert'" @use="insertTemplate" @close="modal = ''" />
  <Modal v-if="modal === 'replace-template'" title="替换现有正文？" @close="modal = ''">
    <p>完整HTML模板不能直接追加。此操作会替换当前正文，保留已有主题、收件人与附件；请确认后再继续。</p>
    <template #foot>
      <button class="btn" @click="cancelReplacement">取消</button>
      <button class="btn primary" @click="replaceWithTemplate()">确认替换正文</button>
    </template>
  </Modal>
  <Modal v-if="modal === 'plain'" title="切换到纯文本？" @close="modal = ''">
    <p>格式、列表样式和链接目标将被移除，保留可见文字。</p>
    <template #foot>
      <button class="btn" @click="modal = ''">取消</button>
      <button class="btn primary" @click="convert">切换到纯文本</button>
    </template>
  </Modal>
  <Delivery
    v-if="delivery"
    :payload="delivery"
    @close="delivery = null"
    @sent="sent"
    @history="showHistory"
  />
</template>

<style scoped>
.email-subject-preview {
  display: grid;
  gap: 2px;
  padding: 7px 10px;
  background: var(--soft);
  border: 1px solid var(--line);
  border-radius: 8px;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 1.5;
}
.email-subject-preview > span {
  color: var(--muted);
  font-size: 11px;
}
.email-subject-preview small,
.email-preview-stale {
  color: var(--muted);
  font-size: 11px;
  line-height: 1.45;
}
.template-save-bar {
  position: sticky;
  bottom: 0;
  z-index: 3;
  background: var(--paper);
  padding-bottom: max(14px, env(safe-area-inset-bottom));
  box-shadow: 0 -5px 16px #10252608;
}
.template-save-bar .template-save-hint {
  display: block;
  min-width: 0;
  overflow-wrap: anywhere;
}
.email-source-editor {
  padding: 12px 16px;
  display: grid;
  gap: 10px;
  min-width: 0;
}
.email-editor-banner {
  padding: 6px 11px;
  font-size: 12px;
  line-height: 1.45;
}
.email-pane-note {
  padding: 7px 10px;
  font-size: 11.5px;
  line-height: 1.5;
}
.email-editor-workbench {
  display: grid;
  gap: 12px;
  min-width: 0;
  align-items: start;
}
.email-editor-workbench.split {
  grid-template-columns: minmax(250px, 0.82fr) minmax(300px, 1.18fr);
}
.email-editor-pane,
.email-preview-pane {
  display: grid;
  gap: 8px;
  min-width: 0;
  padding: 11px 12px;
  border: 1px solid var(--line);
  border-radius: 11px;
  background: var(--paper);
}
.email-preview-pane {
  position: sticky;
  top: 10px;
  align-self: start;
}
.email-pane-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding-bottom: 7px;
  border-bottom: 1px solid var(--line);
}
.email-pane-head strong {
  font-size: 13px;
}
.email-pane-head small {
  font-size: 11.5px;
  color: var(--muted);
}
.email-preview-tools {
  display: flex;
  align-items: center;
  gap: 6px;
}
.email-zoom-group {
  display: inline-flex;
  padding: 2px;
  border-radius: 7px;
  background: var(--soft);
  border: 1px solid var(--line);
  gap: 2px;
}
.email-zoom-group button {
  min-height: 22px;
  padding: 0 6px;
  border-radius: 5px;
  font-size: 11px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
}
.email-zoom-group button[aria-pressed='true'] {
  background: var(--paper);
  color: var(--accent);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.08);
}
.email-preview-badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 560;
  color: var(--accent);
  background: var(--active);
  white-space: nowrap;
}
.email-preview-badge.stale {
  color: var(--warning);
  background: var(--warm);
}
.email-editor-pane :deep(.email-parameter-intro) {
  font-size: 11.5px;
  line-height: 1.45;
}
.email-editor-pane :deep(.email-parameter-grid) {
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  margin: 4px 0 2px;
}
.email-editor-pane :deep(.email-parameter-field textarea) {
  min-height: 46px;
  max-height: 160px;
}
.email-editor-pane :deep(.email-automatic-grid) {
  grid-template-columns: repeat(auto-fit, minmax(135px, 1fr));
  gap: 6px;
}
.email-editor-pane :deep(.product-text-style) {
  padding: 10px;
  margin: 8px 0 4px;
}
.email-editor-pane :deep(.product-style-presets) {
  margin-top: 8px;
  gap: 5px;
}
.email-editor-pane :deep(.product-style-preset) {
  min-height: 28px;
  padding: 4px 8px;
  font-size: 11.5px;
}
.email-editor-pane :deep(.product-style-grid) {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
.email-preview-pane :deep(.email-html-preview) {
  min-height: 420px;
  height: clamp(440px, 66vh, 760px);
  max-height: calc(100vh - 175px);
}
.email-source-details summary {
  color: var(--accent);
  cursor: pointer;
  padding-block: 6px;
  font-size: 12.5px;
}
.email-source-details label {
  display: block;
  font-size: 12px;
  margin: 6px 0;
}
.email-source-details textarea {
  width: 100%;
  min-height: 260px;
  font:
    13px/1.6 Consolas,
    monospace;
  resize: vertical;
}
@media (max-width: 720px) {
  .email-editor-workbench.split {
    grid-template-columns: minmax(0, 1fr);
  }
  .email-preview-pane {
    position: static;
  }
  .email-preview-pane :deep(.email-html-preview) {
    min-height: 420px;
    height: 480px;
    max-height: 68vh;
  }
}
@media (max-width: 600px) {
  .email-source-editor {
    padding: 10px;
  }
  .email-editor-pane,
  .email-preview-pane {
    padding: 10px;
  }
}
</style>
