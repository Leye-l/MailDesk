<script setup>
import { computed, ref, watch, onBeforeUnmount, onMounted, nextTick } from 'vue'
import {
  Upload,
  ArrowUpRight,
  Trash2,
  FolderPen,
  PenLine,
  Star,
  ShieldCheck,
  Send,
  History,
  ChevronRight,
  MailCheck,
  LoaderCircle,
  FilePenLine,
  Copy,
  Check,
  KeyRound,
} from '@lucide/vue'
import { api, desk, notify, localDate, same } from './api'
import Modal from './Modal.vue'
import ConfigID from './ConfigID.vue'
import SMTPAccount from './SMTPAccount.vue'
import SMTPSetup from './SMTPSetup.vue'
import {
  inspectCredentialText,
  containsUnmaskedCredentials,
  credentialImportLimits,
  planCredentialImport,
  createCredentialImportProgress,
  processCredentialBatches,
} from './accountImport'
import './account-management.css'
const props = defineProps({
  kind: String,
  rows: { type: Array, default: () => [] },
  group: { type: String, default: '' },
  checked: String,
  signed: Boolean,
  session: Object,
})
const emit = defineEmits(['close', 'changed', 'go', 'insertSignature', 'credential'])
const insertOnSave = props.kind === 'sign'
const mode = ref(props.kind),
  current = props.rows[0] || {},
  group = ref(current.Label || props.group),
  mail = ref(current.Sender || ''),
  bulk = ref(''),
  loaded = ref(''),
  report = ref(null),
  credentialReport = ref(null),
  credentialPreview = ref(null),
  rememberCredentials = ref(true),
  updateExisting = ref(false),
  problem = ref(''),
  busy = ref(false),
  signature = ref(''),
  upload = ref()
const title = computed(
  () =>
    ({
      one: '添加邮箱',
      many: '导入邮箱地址',
      credentials: '多账号导入',
      inspect: '确认导入',
      detail: '管理邮箱',
      edit: '编辑邮箱',
      move: '调整分组',
      remove: '移除邮箱',
      sign: '邮件签名',
      verify: '核对微软登录',
      config: '配置微软登录',
      forget: '清除本机登录？',
    })[mode.value],
)
const all = props.rows.map(({ ID, Updated }) => ({ ID, Updated }))
let controller,
  inspected,
  originalSignature = ''
const discardTarget = ref('')
const copied = ref(false)
const setupOpen = ref(false)
const credentialProgress = ref(null),
  pauseCredentials = ref(false),
  discardCredentials = ref(false)
let credentialPlan = null,
  frozenCredentialOptions = null,
  credentialPreviewTimer = null,
  disposed = false
const credentialPending = computed(() =>
  credentialProgress.value
    ? Math.max(
        0,
        credentialProgress.value.valid -
          credentialProgress.value.confirmed -
          credentialProgress.value.unconfirmed.length -
          credentialProgress.value.activeRows,
      )
    : 0,
)
const credentialCanContinue = computed(
  () => !!credentialProgress.value && credentialPending.value > 0 && !busy.value,
)
function unsavedCredentials() {
  return (
    mode.value === 'credentials' &&
    (!!bulk.value.trim() ||
      (!!credentialProgress.value &&
        (busy.value || credentialPending.value > 0 || credentialProgress.value.unconfirmed.length > 0)))
  )
}
function clearCredentialData() {
  bulk.value = ''
  loaded.value = ''
  credentialPreview.value = null
  if (credentialPlan) for (const batch of credentialPlan.batches) batch.text = ''
  credentialPlan = null
  frozenCredentialOptions = null
}
function closeCredentials() {
  discardCredentials.value = false
  clearCredentialData()
  if (credentialProgress.value) emit('changed')
  emit('close')
}
function pauseCredentialImport() {
  pauseCredentials.value = true
}

async function copyAddress() {
  try {
    await navigator.clipboard.writeText(current.Sender)
    copied.value = true
    problem.value = ''
  } catch {
    problem.value = '可选中上方地址，手动复制到剪贴板。'
  }
}
function unsavedSignature() {
  return mode.value === 'sign' && signature.value !== originalSignature
}
function guardSignature(target) {
  if (!unsavedSignature()) return false
  discardTarget.value = target
  return true
}
function guardUnload(e) {
  if (!unsavedSignature() && !unsavedCredentials()) return
  e.preventDefault()
  e.returnValue = ''
}
function discard() {
  const target = discardTarget.value
  discardTarget.value = ''
  signature.value = originalSignature
  if (target === 'detail') switchTo('detail')
  else emit('close')
}
async function task(fn) {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    await fn()
  } catch (e) {
    if (e.name !== 'AbortError') problem.value = e.message
  } finally {
    busy.value = false
  }
}
function switchTo(next) {
  problem.value = ''
  mode.value = next
}
function back() {
  if (guardSignature('detail')) return
  if (mode.value === 'inspect') {
    inspected = null
    switchTo('many')
    return
  }
  if (props.kind === 'detail') {
    switchTo('detail')
    return
  }
  close()
}
function close() {
  if ((busy.value && mode.value !== 'verify') || guardSignature('close')) return
  if (unsavedCredentials()) {
    discardCredentials.value = true
    return
  }
  if (mode.value === 'credentials') {
    closeCredentials()
    return
  }
  controller?.abort()
  emit('close')
}
onMounted(() => window.addEventListener('beforeunload', guardUnload))
onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', guardUnload)
  disposed = true
  clearTimeout(credentialPreviewTimer)
  pauseCredentials.value = true
  controller?.abort()
  clearCredentialData()
})
function done(msg, newAddress) {
  notify(msg)
  emit('changed', newAddress)
}
function fileChange(e) {
  const file = e.target.files[0]
  e.target.value = ''
  if (!file) return
  task(async () => {
    const credential = mode.value === 'credentials'
    if (file.size > (credential ? 2 : 32) * 1024 * 1024)
      throw Error('文件超过 ' + (credential ? 2 : 32) + ' MiB')
    let text
    try {
      text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
    } catch {
      throw Error('请选择 UTF-8 编码的 TXT 文本文件')
    }
    if (!credential && containsUnmaskedCredentials(text))
      throw Error('只导入邮箱地址，请勿提供密码或授权令牌')
    if (!text.trim()) throw Error('所选文件为空，请检查后重试')
    loaded.value = file.name
    bulk.value = text
    if (credential) previewCredentialLines(true)
    else credentialPreview.value = null
  })
}
function previewCredentialLines(silent = false) {
  problem.value = ''
  if (!bulk.value.trim()) {
    credentialPreview.value = null
    if (!silent) problem.value = '请粘贴或选择包含凭据的文本'
    return
  }
  try {
    if (new TextEncoder().encode(bulk.value).length > 2 * 1024 * 1024) throw Error('凭据文本不能超过 2 MiB')
    const checked = inspectCredentialText(bulk.value)
    credentialPreview.value = checked
    if (!checked.valid && !silent) problem.value = '没有格式有效的账号，请根据行号修改后重新检查。'
  } catch (e) {
    credentialPreview.value = null
    problem.value = e.message
  }
}
watch(bulk, () => {
  if (mode.value !== 'credentials' || credentialReport.value) return
  clearTimeout(credentialPreviewTimer)
  credentialPreviewTimer = setTimeout(() => previewCredentialLines(true), 120)
})
async function importCredentialLines() {
  if (busy.value) return
  problem.value = ''
  try {
    if (!credentialPlan) {
      const groupName = group.value.trim()
      if (
        [...groupName].length > 24 ||
        new TextEncoder().encode(groupName).length > 80 ||
        /[\u0000-\u001f\u007f]/.test(groupName) ||
        groupName.includes('----')
      )
        throw Error('导入分组应为最多24字/80字节的单行名称')
      const plan = planCredentialImport(bulk.value)
      if (!plan.inspection.valid) throw Error('没有格式有效的账号，请根据行号修改后重新检查。')
      credentialPlan = plan
      frozenCredentialOptions = Object.freeze({
        Tenant: desk.tenant,
        Remember: rememberCredentials.value,
        Group: group.value.trim(),
        UpdateExisting: updateExisting.value,
        RunID: crypto.randomUUID(),
      })
      credentialProgress.value = createCredentialImportProgress(plan.inspection, plan.batches.length)
      credentialReport.value = credentialProgress.value.report
      // The unstarted payloads are now held only by the in-memory plan. Drop
      // the original password-bearing text instead of retaining a second copy.
      bulk.value = ''
      loaded.value = ''
    }
    busy.value = true
    pauseCredentials.value = false
    const options = frozenCredentialOptions
    await processCredentialBatches(
      credentialPlan,
      credentialProgress.value,
      (text) =>
        api('importCredentials', {
          Text: text,
          Credential: { Tenant: options.Tenant },
          ImportOptions: {
            Remember: options.Remember,
            Group: options.Group,
            UpdateExisting: options.UpdateExisting,
            RunID: options.RunID,
          },
        }),
      {
        shouldPause: () => pauseCredentials.value || disposed,
        onChange: () => {
          if (!disposed) credentialReport.value = credentialProgress.value.report
        },
        yieldControl: async () => {
          await nextTick()
          await new Promise((resolve) => setTimeout(resolve, 0))
        },
      },
    )
    if (disposed) return
    const state = credentialProgress.value
    if (state.status === 'completed') {
      clearCredentialData()
      notify('导入完成：新增 ' + state.report.imported + '，更新 ' + state.report.updated)
    }
  } catch (e) {
    if (!disposed && e.name !== 'AbortError') problem.value = e.message
  } finally {
    if (!disposed) busy.value = false
  }
}
function finishCredentials() {
  if (credentialPending.value || credentialProgress.value?.unconfirmed.length) {
    discardCredentials.value = true
    return
  }
  closeCredentials()
}

function add() {
  task(async () => {
    const single = mode.value === 'one'
    const text = single ? mail.value.trim() : bulk.value
    if (!text.trim()) throw Error('请输入邮箱地址')
    if (single && text.match(/[\r\n]/)) throw Error('请填写一个地址，或使用批量导入')
    if (containsUnmaskedCredentials(text))
      throw Error('仅接受邮箱地址或完全脱敏的四列，请勿填写密码或授权令牌')
    const payload = { Text: text, Item: { Label: group.value.trim() } }
    if (mode.value === 'many') {
      inspected = payload
      report.value = await api('inspect', { Text: text })
      switchTo('inspect')
      return
    }
    const result = await api('add', single ? payload : inspected)
    if (single && result.duplicates) throw Error('这个邮箱已在列表中，无需重复添加')
    done(single ? '已添加 ' + text : result.message, single ? text : null)
  })
}
function manage(op) {
  task(async () => {
    const r = await api(op, { Rows: all, Item: { Sender: mail.value.trim(), Label: group.value.trim() } })
    done(
      r?.message ||
        (op === 'regroup'
          ? '已更新 ' + all.length + ' 个邮箱的分组'
          : '已从本机移除 ' + all.length + ' 个邮箱'),
    )
  })
}
function setDefault() {
  task(async () => {
    const isDefault = same(current.Sender, desk.defaultSender)
    await api('default', { Rows: isDefault ? [] : all, Item: all[0] })
    done(isDefault ? '已取消默认邮箱' : '已设为默认发件邮箱')
  })
}
function testMessage() {
  emit('go', 'write', {
    Sender: current.Sender,
    Recipient: current.Sender,
    Subject: 'MailDesk · 发件测试',
    Body: '这是一封发送给自己的测试邮件。\n\n如果在收件箱中看到这封邮件，说明本次收发流程已完成。',
  })
}
function signatureEdit() {
  task(async () => {
    originalSignature = await api('signature', { Item: { Sender: current.Sender } })
    signature.value = originalSignature
    switchTo('sign')
  })
}
function saveSignature() {
  task(async () => {
    const text = signature.value.trim()
    if (insertOnSave && !text) throw Error('请填写签名内容')
    await api('setSignature', { Item: current, Text: text })
    if (insertOnSave) emit('insertSignature', text)
    else done(text ? '邮件签名已保存' : '已清除签名')
  })
}
function verify() {
  if (!desk.client && (!props.session || props.session.state === 'none')) {
    switchTo('config')
    return
  }
  switchTo('verify')
  task(async () => {
    controller = new AbortController()
    try {
      await api('verify', { Item: current }, controller.signal)
      done(
        props.session?.mode === 'smtp'
          ? 'SMTP 连接与认证通过，未发送邮件'
          : '登录名与所选邮箱一致，未发送邮件',
      )
    } catch (e) {
      // Imported refresh-token accounts keep their own client ID; only fall
      // back to the configuration dialog when no global registration exists.
      if (!desk.client && /客户端 ID/.test(e.message)) {
        switchTo('config')
        return
      }
      throw e
    }
  })
}
function paste(e) {
  if (containsUnmaskedCredentials(e.clipboardData?.getData('text/plain') || '')) {
    e.preventDefault()
    problem.value = '只填写邮箱地址，请勿粘贴密码或授权令牌。'
  }
}
function forget() {
  task(async () => {
    await api('forgetLogin', { Item: current })
    done('已清除本机登录，邮箱、草稿和发送记录均保留')
  })
}
function setBulk(text) {
  bulk.value = text
  loaded.value = ''
}
</script>
<template>
  <Modal
    v-if="mode !== 'smtp'"
    :title="title"
    @close="close"
    :locked="busy && mode !== 'verify'"
    :back="!busy && ((kind === 'detail' && mode !== 'detail') || mode === 'inspect')"
    @back="back"
  >
    <div
      class="mail-inputs"
      :inert="busy"
      v-if="mode === 'one' || mode === 'many' || mode === 'edit' || mode === 'move'"
    >
      <p v-if="mode === 'one'">添加微软邮箱的主登录地址。发送前再登录，无需填写密码。</p>
      <p v-else-if="mode === 'move'">已选 {{ rows.length }} 个邮箱。留空可取消分组。</p>
      <div v-if="mode === 'many'" class="stack">
        <input type="file" ref="upload" accept=".txt,text/plain" hidden @change="fileChange" />
        <button class="drop-field" @click="upload.click()" :disabled="busy">
          <Upload />
          {{ loaded || '选择 TXT 文件' }}
          <small>UTF-8 · 最多 32 MiB</small>
        </button>
        <label>
          或粘贴地址，每行一个
          <textarea
            aria-label="地址列表"
            :value="bulk.length > 120000 ? '已载入较长文本，请直接检查地址' : bulk"
            :readonly="bulk.length > 120000"
            @paste="paste"
            @input="setBulk($event.target.value)"
            placeholder="name@outlook.com&#10;name@hotmail.com"
            rows="4"
            spellcheck="false"
          ></textarea>
        </label>
        <button class="link" v-if="bulk.length > 120000" @click="setBulk('')">清空已载入内容</button>
      </div>
      <label v-else-if="mode !== 'move'">
        邮箱地址
        <input
          autofocus
          v-model.trim="mail"
          type="email"
          placeholder="name@outlook.com"
          maxlength="254"
          spellcheck="false"
          autocomplete="off"
          @paste="paste"
          @keyup.enter="mode === 'one' && add()"
        />
      </label>
      <label>
        分组（可选）
        <input v-model="group" list="knownGroups" maxlength="25" placeholder="选择已有分组或输入新名称" />
      </label>
      <datalist id="knownGroups"><option v-for="g in desk.groups" :key="g" :value="g" /></datalist>
      <p class="warning" v-if="mode === 'edit' && !same(current.Sender, mail)">
        修改邮箱地址会清除签名和登录核对时间。历史记录和草稿保留原地址。
      </p>
    </div>
    <template v-if="mode === 'inspect'">
      <div class="summary-numbers">
        <span>
          <strong>{{ report.new }}</strong>
          新增
        </span>
        <span>
          <strong>{{ report.duplicates }}</strong>
          重复
        </span>
        <span>
          <strong>{{ report.invalid }}</strong>
          无效
        </span>
      </div>
      <p>新地址将加入「{{ group.trim() || '未分组' }}」，已有邮箱的分组保持不变。</p>
      <p class="warning" v-if="report.invalid">
        将跳过格式无效的行：{{ report.lines.join('、')
        }}{{ report.invalid > report.lines.length ? ' 等' : '' }}。
      </p>
      <p v-if="!report.new" class="notice">没有可新增的地址，请返回检查。</p>
    </template>
    <template v-if="mode === 'credentials'">
      <p class="credential-import-help">
        支持混合批量导入：
        <br />
        1. 微软邮箱：<code>邮箱|密码|Refresh Token|客户端 ID</code>（支持 <code>|</code> 或 <code>----</code>，后两列可交换）
        <br />
        2. 163 / 126 / QQ / Gmail 授权码：<code>邮箱—密码—授权码</code>、<code>邮箱----密码----授权码</code>、<code>邮箱|密码|授权码</code> 或 <code>邮箱|授权码</code>（网页密码列仅占位，自动忽略不上传也不保存；导入后可直接发信与在「收信箱」协议取信）。
      </p>
      <div v-if="!credentialReport" class="stack">
        <input type="file" ref="upload" accept=".txt,text/plain" hidden @change="fileChange" />
        <button class="drop-field" @click="upload.click()" :disabled="busy">
          <Upload />
          {{ loaded || '选择 TXT 文件' }}
          <small>UTF-8 · 最多 2 MiB · 不限总条数，自动并发处理</small>
        </button>
        <label>
          或粘贴凭据，每行一条（粘贴后自动识别，无需手动点检查）
          <textarea
            aria-label="凭据列表"
            v-model="bulk"
            placeholder="name@163.com—网页密码—授权码&#10;name@hotmail.com|占位|刷新令牌|客户端 ID"
            rows="5"
            spellcheck="false"
            autocomplete="off"
            :readonly="busy"
          ></textarea>
        </label>
        <div class="credential-options">
          <label>
            导入分组（可选）
            <input
              v-model="group"
              aria-label="凭据导入分组"
              maxlength="24"
              placeholder="例如：工作邮箱"
              :disabled="busy"
            />
          </label>
          <label class="check credential-check">
            <input v-model="rememberCredentials" type="checkbox" :disabled="busy" />
            长期保存授权并自动续期（使用 Windows 用户加密，直到撤销或需重新验证）
          </label>
          <label class="check credential-check">
            <input v-model="updateExisting" type="checkbox" :disabled="busy" />
            更新已有账号的授权与分组；未勾选时跳过已有账号
          </label>
        </div>
        <div v-if="credentialPreview" class="credential-preview" role="status">
          <div class="summary-numbers">
            <span>
              <strong>{{ credentialPreview.valid }}</strong>
              格式有效
            </span>
            <span>
              <strong>{{ credentialPreview.duplicates }}</strong>
              文件内重复
            </span>
            <span>
              <strong>{{ credentialPreview.invalid.length }}</strong>
              格式无效
            </span>
          </div>
          <p class="notice">
            以下仅展示邮箱地址，不展示密码、令牌或授权码。点击确认后才会在线核对身份，不会发送邮件。
          </p>
          <ol class="credential-preview-list">
            <li
              v-for="row in credentialPreview.accounts.slice(0, credentialImportLimits.displayRows)"
              :key="row.line"
            >
              第 {{ row.line }} 行 · {{ row.sender }}{{ row.provider ? `（${row.provider} 授权码）` : '' }}
            </li>
          </ol>
          <p v-if="credentialPreview.accounts.length > credentialImportLimits.displayRows" class="notice">
            仅预览前 100 个邮箱，确认后会处理全部 {{ credentialPreview.valid }} 个有效账号。
          </p>
          <p class="warning" v-if="credentialPreview.invalid.length">
            <span
              v-for="f in credentialPreview.invalid.slice(0, credentialImportLimits.displayRows)"
              :key="f.line"
            >
              第 {{ f.line }} 行：{{ f.reason }}
              <br />
            </span>
          </p>
          <p v-if="credentialPreview.invalid.length > credentialImportLimits.displayRows" class="notice">
            仅展示前 100 条格式错误；统计包含全部行。
          </p>
        </div>
      </div>
      <template v-else>
        <section class="credential-import-progress" role="status" aria-label="凭据导入进度">
          <strong>
            {{
              busy
                ? pauseCredentials
                  ? '等待在途批次完成后暂停…'
                  : '正在并发验证导入…'
                : credentialPending
                  ? '导入已暂停'
                  : credentialProgress.unconfirmed.length
                    ? '处理结束，部分批次结果待核对'
                    : '导入已完成'
            }}
          </strong>
          <p>
            已确认 {{ credentialProgress.confirmed }} / {{ credentialProgress.valid }} 个有效账号 · 已完成
            {{ credentialProgress.completedBatches }} / {{ credentialProgress.batchCount }} 批
          </p>
          <progress
            :value="credentialProgress.confirmed"
            :max="credentialProgress.valid || 1"
            aria-label="已确认账号进度"
          ></progress>
          <p>
            并行中 {{ credentialProgress.inFlight }} / {{ credentialImportLimits.concurrentBatches }} 批 ·
            处理中 {{ credentialProgress.activeRows }} 个 · 未开始 {{ credentialPending }} 个 · 未确认
            {{ credentialProgress.unconfirmed.length }} 个。
          </p>
          <p>最多 4 批并发，每批 20 个账号，最多同时验证 16 个账号；不限制文件总条数。</p>
        </section>
        <div class="summary-numbers" aria-label="凭据导入结果">
          <span>
            <strong>{{ credentialReport.imported }}</strong>
            新增
          </span>
          <span>
            <strong>{{ credentialReport.updated || 0 }}</strong>
            更新
          </span>
          <span>
            <strong>{{ credentialReport.duplicates }}</strong>
            跳过重复
          </span>
          <span>
            <strong>{{ credentialReport.failed.length }}</strong>
            失败
          </span>
        </div>
        <p class="warning" v-if="credentialReport.failed.length">
          <span
            v-for="f in credentialReport.failed.slice(0, credentialImportLimits.displayRows)"
            :key="f.line"
          >
            第 {{ f.line }} 行：{{ f.reason }}
            <br />
          </span>
        </p>
        <p v-if="credentialReport.failed.length > credentialImportLimits.displayRows" class="notice">
          仅展示前 100 条失败，统计包含全部 {{ credentialReport.failed.length }} 条。
        </p>
        <div v-if="credentialProgress.unconfirmed.length" class="warning credential-unconfirmed" role="alert">
          <strong>有 {{ credentialProgress.unconfirmed.length }} 个账号的导入回执未确认。</strong>
          <p>请先到邮箱管理核对。它们不计入成功或确定失败，也不会自动重试；继续只处理从未开始的批次。</p>
          <p>
            原文件行号：{{
              credentialProgress.unconfirmed
                .slice(0, credentialImportLimits.displayRows)
                .map((row) => row.line)
                .join('、')
            }}{{ credentialProgress.unconfirmed.length > credentialImportLimits.displayRows ? ' 等' : '' }}
          </p>
        </div>
        <p v-if="credentialProgress.stopReason === 'rejected'" class="warning">
          本批请求未受理，已停止后续批次。已确认完成的账号保留；继续前请核对导入选项和服务状态。
        </p>
        <p class="notice">
          已成功的账号保留在邮箱管理，不会因暂停或结束撤销。未开始批次只留在本次页面内存，关闭或刷新不会自动恢复；发信仍需另行确认。
        </p>
      </template>
    </template>
    <template v-if="mode === 'detail'">
      <div class="address-heading">
        <h3 class="wrap">{{ current.Sender }}</h3>
        <button
          class="ico"
          @click="copyAddress"
          :aria-label="copied ? '已复制邮箱地址' : '复制邮箱地址'"
          :title="copied ? '已复制' : '复制邮箱地址'"
        >
          <Check v-if="copied" />
          <Copy v-else />
        </button>
      </div>
      <p class="wrap">
        {{ current.Label || '未分组' }} · {{ checked ? '上次核对登录 ' + localDate(checked) : '未核对登录'
        }}{{ signed ? ' · 已设签名' : '' }}
      </p>
      <div class="menu-list" :inert="busy">
        <button @click="emit('go', 'write', { Sender: current.Sender })">
          <Send />
          用此邮箱写信
          <ArrowUpRight />
        </button>
        <button @click="testMessage">
          <MailCheck />
          给自己写测试邮件
          <ArrowUpRight />
        </button>
        <button @click="setDefault" :disabled="busy">
          <Star />
          {{ same(current.Sender, desk.defaultSender) ? '取消默认邮箱' : '设为默认邮箱' }}
          <ChevronRight />
        </button>
        <button @click="switchTo('edit')" :disabled="busy">
          <FolderPen />
          修改地址与分组
          <ChevronRight />
        </button>
        <button @click="emit('credential')" :disabled="busy">
          <KeyRound />
          查看授权与刷新令牌
          <ChevronRight />
        </button>
        <button @click="signatureEdit" :disabled="busy">
          <PenLine />
          邮件签名
          <ChevronRight />
        </button>
        <button @click="verify" :disabled="busy">
          <ShieldCheck />
          {{ session?.mode === 'smtp' ? '核对 SMTP 连接' : '核对微软登录' }}
          <ChevronRight />
        </button>
        <button @click="switchTo('smtp')" :disabled="busy">
          <MailCheck />
          SMTP 设置
          <ChevronRight />
        </button>
        <button @click="setupOpen = true" :disabled="busy">
          <MailCheck />
          SMTP 自动配置与检测
          <ChevronRight />
        </button>
        <button v-if="session && session.state !== 'none'" @click="switchTo('forget')" :disabled="busy">
          <ShieldCheck />
          清除本机登录
          <ChevronRight />
        </button>
        <button @click="emit('go', 'draft', { sender: current.Sender })">
          <FilePenLine />
          查看此邮箱草稿
          <ChevronRight />
        </button>
        <button @click="emit('go', 'log', { sender: current.Sender })">
          <History />
          查看发送记录
          <ChevronRight />
        </button>
        <button class="bad" @click="switchTo('remove')">
          <Trash2 />
          移除邮箱
          <ChevronRight />
        </button>
      </div>
    </template>
    <template v-else-if="mode === 'sign'">
      <p v-if="insertOnSave" class="wrap">{{ current.Sender }} 尚未设置签名。保存后将插入本次邮件末尾。</p>
      <p v-else class="wrap">此签名仅用于 {{ current.Sender }}。写信时点击「签名」即可插入正文末尾。</p>
      <label>
        签名内容
        <textarea
          v-model="signature"
          autofocus
          :readonly="busy"
          placeholder="姓名、职位或联系方式"
          maxlength="1024"
          rows="5"
        ></textarea>
      </label>
    </template>
    <template v-else-if="mode === 'config'"><ConfigID @saved="switchTo('detail')" /></template>
    <template v-else-if="mode === 'verify'">
      <h3 class="wrap">{{ current.Sender }}</h3>
      <p v-if="busy">
        {{
          session?.mode === 'smtp'
            ? '正在核对 SMTP 加密连接和授权码，不发送邮件。'
            : '正在核对这个账户的微软登录。此操作仅核对登录名，不发送邮件。'
        }}
      </p>
      <p v-else>本次核对未完成。可以重新选择账号，或在设置中检查客户端 ID。</p>
    </template>
    <template v-else-if="mode === 'forget'">
      <h3 class="wrap">{{ current.Sender }}</h3>
      <p>
        删除此邮箱保存在本机的授权及 SMTP
        授权码；仅本次运行的登录也会清除。邮箱地址、签名、草稿和历史记录保留。
      </p>
      <p>这不会注销云端账户。再次发送前，需要重新连接 SMTP 或登录微软。</p>
    </template>
    <template v-else-if="mode === 'remove'">
      <p>
        将从本机移除以下 {{ rows.length }} 个发件邮箱及其签名，不会注销微软账户，也不会删除草稿和历史邮件。
      </p>
      <ul class="compact">
        <li v-for="i in rows" :key="i.ID">{{ i.Sender }}</li>
      </ul>
    </template>
    <p v-if="problem" role="alert" class="error">{{ problem }}</p>
    <template #foot v-if="!['detail', 'config'].includes(mode)">
      <button class="btn" :disabled="busy && mode !== 'verify'" @click="close">
        {{
          mode === 'verify' && busy
            ? '取消登录'
            : mode === 'credentials' && credentialProgress
              ? '结束导入'
              : '取消'
        }}
      </button>
      <button
        v-if="['one', 'many', 'inspect'].includes(mode)"
        class="btn primary"
        :disabled="busy || (mode === 'inspect' && !report.new)"
        @click="add"
      >
        <LoaderCircle v-if="busy" class="spin" />
        {{ mode === 'one' ? '确认添加' : mode === 'many' ? '检查地址' : '确认导入' }}
      </button>
      <button
        v-else-if="mode === 'edit' || mode === 'move'"
        class="btn primary"
        @click="manage(mode === 'edit' ? 'editAccount' : 'regroup')"
        :disabled="busy"
      >
        保存修改
      </button>
      <button
        v-else-if="mode === 'sign'"
        class="btn primary"
        @click="saveSignature"
        :disabled="busy || (insertOnSave && !signature.trim())"
      >
        {{ insertOnSave ? '保存并插入' : '保存签名' }}
      </button>
      <button
        v-else-if="mode === 'remove'"
        class="btn danger"
        @click="manage('removeAccounts')"
        :disabled="busy"
      >
        确认移除
      </button>
      <button v-else-if="mode === 'verify' && !busy" class="btn primary" @click="verify">重试</button>
      <button v-else-if="mode === 'forget'" class="btn danger" :disabled="busy" @click="forget">
        确认清除
      </button>
      <template v-else-if="mode === 'credentials'">
        <button
          v-if="busy && credentialProgress"
          class="btn"
          :disabled="pauseCredentials"
          @click="pauseCredentialImport"
        >
          {{ pauseCredentials ? '等待在途批次完成…' : '暂停后续批次' }}
        </button>
        <button v-else-if="credentialCanContinue" class="btn primary" @click="importCredentialLines">
          继续未开始批次
        </button>
        <button
          v-else
          class="btn primary"
          :disabled="busy || (!credentialReport && (!bulk.trim() || (credentialPreview && !credentialPreview.valid)))"
          @click="
            credentialReport
              ? finishCredentials()
              : credentialPreview?.valid
                ? importCredentialLines()
                : previewCredentialLines()
          "
        >
          <LoaderCircle v-if="busy" class="spin" />
          {{
            credentialReport
              ? '完成'
              : credentialPreview?.valid
                ? `立即导入（${credentialPreview.valid} 个）`
                : '确认导入'
          }}
        </button>
      </template>
    </template>
  </Modal>
  <SMTPAccount
    v-if="mode === 'smtp'"
    :account="current"
    @close="switchTo('detail')"
    @connected="done('SMTP 设置已更新')"
  />
  <SMTPSetup
    v-if="setupOpen"
    :account="current"
    @close="setupOpen = false"
    @changed="done('SMTP 设置已更新')"
  />
  <Modal v-if="discardCredentials" title="要结束本次导入吗？" @close="discardCredentials = false">
    <p>尚未处理的输入和批次将从页面清除。已经确认完成的账号会保留，不会撤销；未确认批次请到邮箱管理核对。</p>
    <template #foot>
      <button class="btn" autofocus @click="discardCredentials = false">继续查看</button>
      <button class="btn danger" @click="closeCredentials">结束并清除输入</button>
    </template>
  </Modal>
  <Modal v-if="discardTarget" title="要放弃签名修改吗？" @close="discardTarget = ''">
    <p>未保存的签名修改将丢失。已保存的签名不会改变。</p>
    <template #foot>
      <button class="btn" autofocus @click="discardTarget = ''">继续编辑</button>
      <button class="btn danger" @click="discard">放弃修改</button>
    </template>
  </Modal>
</template>
