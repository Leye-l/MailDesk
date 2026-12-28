<script setup>
import { ref, watch } from 'vue'
import { Monitor, Sun, Moon, HardDrive, ArrowDownToLine, Power, RotateCcw, Copy, Mail, Link2 } from '@lucide/vue'
import ConfigID from './ConfigID.vue'
import Modal from './Modal.vue'
import { api, desk, notify } from './api'
import { validEmailURL } from './emailTemplate'
const emit = defineEmits(['prefs', 'exit'])
defineProps({ reduced: Boolean })
const path = ref(''),
  busy = ref(false),
  problem = ref(''),
  leaving = ref(false),
  defaultLink = ref(desk.prefs.DefaultLink || ''),
  linkSaving = ref(false),
  linkIssue = ref('')
watch(
  () => desk.prefs.DefaultLink,
  (next) => {
    defaultLink.value = next || ''
  },
)
async function saveDefaultLink(clear = false) {
  const value = clear ? '' : defaultLink.value.trim()
  linkIssue.value = ''
  if (value && !validEmailURL(value)) {
    linkIssue.value = '默认访问链接必须为完整 HTTPS 网址，且不含账号、空白或控制字符'
    return
  }
  linkSaving.value = true
  try {
    const saved = await api('prefs', { Prefs: { ...desk.prefs, DefaultLink: value } })
    desk.prefs = { ...desk.prefs, ...saved, DefaultLink: saved?.DefaultLink || '' }
    defaultLink.value = desk.prefs.DefaultLink
    notify(value ? '默认访问链接已保存，新开模板将自动填入' : '已清空默认访问链接')
  } catch (e) {
    linkIssue.value = e.message
  } finally {
    linkSaving.value = false
  }
}
async function backup() {
  busy.value = true
  problem.value = ''
  try {
    path.value = await api('backup')
    notify('本机快照已创建并校验')
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
function set(value) {
  emit('prefs', value)
}
async function copy() {
  try {
    await navigator.clipboard.writeText(path.value)
    notify('已复制备份路径')
  } catch {
    notify('请选择路径后手动复制', 'error')
  }
}
function exit() {
  leaving.value = false
  emit('exit')
}
</script>
<template>
  <div class="settings">
    <div class="panel settings-card">
      <h2>
        <Mail />
        微软登录
      </h2>
      <p>发信和核对邮箱时，通过微软官方页面登录。每次发送前再确认。</p>
      <ConfigID />
    </div>
    <div class="panel settings-card">
      <h2>
        <Sun />
        外观与操作
      </h2>
      <div class="setting-row">
        <span>主题</span>
        <div class="choices">
          <button
            v-for="[key, name, icon] in [
              ['system', '跟随系统', Monitor],
              ['light', '浅色', Sun],
              ['dark', '深色', Moon],
            ]"
            :aria-pressed="desk.prefs.Theme === key"
            :key="key"
            @click="set({ Theme: key })"
          >
            <component :is="icon" />
            {{ name }}
          </button>
        </div>
      </div>
      <div class="setting-row">
        <label for="strength">动效强度</label>
        <div class="slider">
          <input
            id="strength"
            type="range"
            min="0"
            max="100"
            step="5"
            aria-label="动效强度"
            :value="desk.prefs.Motion"
            @input="set({ Motion: +$event.target.value })"
          />
          <output>{{ desk.prefs.Motion }}%</output>
          <button class="ico" aria-label="恢复默认动效" title="恢复默认动效 75%" @click="set({ Motion: 75 })">
            <RotateCcw />
          </button>
        </div>
      </div>
      <p class="notice" v-if="reduced">系统已启用「减少动态效果」，当前页面停用动效。</p>
      <div class="setting-row">
        <span>
          自动保存草稿
          <small>停止输入片刻后，连同附件一起保存。</small>
        </span>
        <button
          class="toggle"
          role="switch"
          aria-label="自动保存草稿"
          :aria-checked="desk.prefs.Autosave"
          @click="set({ Autosave: !desk.prefs.Autosave })"
        >
          <span />
        </button>
      </div>
    </div>
    <div class="panel settings-card">
      <h2>
        <Link2 />
        模板默认参数
      </h2>
      <p>设置默认访问链接后，打开任意含链接参数的 HTML 模板且该项为空时会自动填入，不再逐个重复输入。</p>
      <form class="default-link-form" @submit.prevent="saveDefaultLink(false)">
        <label class="default-link-field">
          <span>默认访问链接</span>
          <input
            v-model="defaultLink"
            type="url"
            inputmode="url"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            placeholder="https://example.org/"
            :disabled="linkSaving"
          />
        </label>
        <div class="row">
          <button class="btn primary" type="submit" :disabled="linkSaving">
            {{ linkSaving ? '保存中…' : '保存默认链接' }}
          </button>
          <button
            v-if="desk.prefs.DefaultLink || defaultLink"
            class="btn"
            type="button"
            :disabled="linkSaving"
            @click="saveDefaultLink(true)"
          >
            清空
          </button>
        </div>
      </form>
      <p v-if="linkIssue" class="error" role="alert">{{ linkIssue }}</p>
    </div>
    <div class="panel settings-card">
      <h2>
        <HardDrive />
        本机数据
      </h2>
      <p>
        草稿及模板正文、附件和邮箱签名受当前 Windows 用户保护。已选择记住的登录及 SMTP
        授权码也在本机加密保存；清除登录可删除它们。邮箱地址、主题、分组和提交记录以明文保存在本机。
      </p>
      <div class="between">
        <button class="btn" @click="backup" :disabled="busy">
          <ArrowDownToLine />
          {{ busy ? '备份中…' : '创建本地备份' }}
        </button>
        <span class="muted">MailDesk 3.34 · Windows</span>
      </div>
      <p v-if="path" class="notice wrap">
        {{ path }}
        <button class="ico" @click="copy" aria-label="复制路径"><Copy /></button>
      </p>
      <p class="error" role="alert" v-if="problem">{{ problem }}</p>
      <details>
        <summary>如何还原备份？</summary>
        <p>
          先退出 MailDesk，保留原始数据文件。用当前 Windows 用户将已校验的备份复制到数据目录，命名为
          desk-v3.sqlite，再启动程序。默认数据目录为
          <code>%APPDATA%&#92;MailDesk</code>
          。
        </p>
      </details>
    </div>
    <button class="link subdued" @click="leaving = true">
      <Power />
      退出 MailDesk
    </button>
  </div>
  <Modal v-if="leaving" title="退出本地程序？" @close="leaving = false">
    <p>这将关闭所有 MailDesk 窗口使用的本机服务。请先保存其他窗口里的内容。</p>
    <template #foot>
      <button class="btn" @click="leaving = false">取消</button>
      <button class="btn danger" @click="exit">确认退出</button>
    </template>
  </Modal>
</template>
<style scoped>
.default-link-form {
  display: grid;
  gap: 12px;
  margin-top: 12px;
}
.default-link-field {
  display: grid;
  gap: 6px;
}
.default-link-field span {
  font-size: 13px;
  color: var(--muted);
}
.default-link-field input {
  width: 100%;
  min-width: 0;
  margin: 0;
}
</style>
