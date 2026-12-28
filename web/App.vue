<script setup>
import { ref, computed, watch, nextTick, onMounted, onUnmounted, defineAsyncComponent } from 'vue'
import {
  Mail,
  Inbox as InboxIcon,
  KeyRound,
  SquarePen,
  FilePenLine,
  LayoutTemplate,
  Users,
  ListTodo,
  History,
  Settings2,
  Menu,
  Check,
  AlertCircle,
  Search,
  Sun,
  Moon,
  ChevronRight,
  HardDrive,
  Plus,
  Upload,
  X,
  UsersRound,
  BookOpen,
} from '@lucide/vue'
import { api, desk, notify, toast, syncSummary, currentRegistration } from './api'
import Accounts from './Accounts.vue'
import Library from './Library.vue'
const CopyLibrary = defineAsyncComponent(() => import('./CopyLibrary.vue'))
const Customers = defineAsyncComponent(() => import('./Customers.vue'))
const InboxView = defineAsyncComponent(() => import('./Inbox.vue'))
const ExternalAPI = defineAsyncComponent(() => import('./ExternalAPI.vue'))
const QQGroups = defineAsyncComponent(() => import('./QQGroups.vue'))
const Tasks = defineAsyncComponent(() => import('./Tasks.vue'))
const Write = defineAsyncComponent(() => import('./Write.vue'))
import Settings from './Settings.vue'
import Modal from './Modal.vue'

const navGroups = [
  {
    caption: '收发核心',
    items: [
      ['account', '邮箱管理', Mail],
      ['inbox', '收信箱', InboxIcon],
      ['task', '发送任务', ListTodo],
      ['log', '发送记录', History],
    ],
  },
  {
    caption: '客户与内容',
    items: [
      ['customer', '客户管理', Users],
      ['qqgroups', 'QQ群成员', UsersRound],
      ['template', '邮件模板', LayoutTemplate],
      ['copies', '内容库', BookOpen],
      ['draft', '草稿箱', FilePenLine],
    ],
  },
  {
    caption: '外部接入',
    items: [['extapi', '外部 API', KeyRound]],
  },
]
const tabs = navGroups.flatMap((g) => g.items)
const view = ref('account'),
  params = ref({}),
  ready = ref(false),
  dead = ref(false),
  fatal = ref(''),
  editor = ref(),
  mobile = ref(false),
  finder = ref(false),
  nextNav = ref(null),
  q = ref(''),
  quickResults = ref([]),
  navId = ref(0)
const theme = matchMedia('(prefers-color-scheme: dark)'),
  reduce = matchMedia('(prefers-reduced-motion: reduce)')
const darkSystem = ref(theme.matches),
  reduced = ref(reduce.matches)
const dark = computed(
  () => desk.prefs.Theme === 'dark' || (desk.prefs.Theme === 'system' && darkSystem.value),
)
function onPreference() {
  darkSystem.value = theme.matches
  reduced.value = reduce.matches
}
const title = computed(
  () =>
    tabs.find((t) => t[0] === view.value)?.[1] ||
    (view.value === 'config' ? '应用设置' : params.value?.Kind === 'template' ? '编辑模板' : '写邮件'),
)
const pageDescription = computed(
  () =>
    ({
      account: '管理发件邮箱、连接授权与分组。',
      inbox: '登录全部已连接账号实时收信，高并发批量同步并自动识别验证码。',
      customer: '持久保存客户资料，查看QQ来源、等级与每位客户的发送记录。',
      qqgroups: '连接本机 LLBot，提取与过滤完成后直接保存到客户管理。',
      task: '从待启动到已完成，按状态跟进每一项发送任务。',
      draft: '继续未完成的邮件，内容保留在本机。',
      template: '把常用内容整理成模板，写信时随时复用。',
      copies: '管理营销文案库，发送任务时每封邮件自动随机抽取一条文案。',
      log: '核对每次提交结果；已接受不等于最终送达。',
      extapi: '管理本机外部 REST API 密钥、连通性测试与第三方接入代码。',
      write:
        params.value?.Kind === 'template'
          ? '配置主题与正文，发件邮箱和客户名单在发送任务中选择。'
          : '专注内容，预览核对后再确认发送。',
      config: '管理工作区偏好、备份与应用设置。',
    })[view.value] || '本地邮件工作台',
)
const actions = [
  ['write', '写邮件', SquarePen],
  ['account', '添加邮箱', Plus, { modal: 'one' }],
  ['account', '导入地址', Upload, { modal: 'many' }],
  ...tabs,
  ['config', '应用设置', Settings2],
]
const matching = computed(() => actions.filter((a) => a[1].includes(q.value.trim())))
const headline = ref(),
  navClass = computed(() => (view.value === 'write' ? 'writing' : ''))
const motion = computed(() => (reduced.value ? 0 : desk.prefs.Motion))
watch(
  [dark, motion],
  () => {
    const el = document.documentElement
    el.dataset.theme = dark.value ? 'dark' : 'light'
    document.querySelectorAll('meta[name="theme-color"]').forEach((tag) => {
      tag.content = dark.value ? '#111e1d' : '#f4f7f8'
    })
    const m = motion.value
    el.dataset.motion = m
    for (const [name, value] of Object.entries({
      fast: m ? Math.round(75 + m * 0.8) + 'ms' : '0ms',
      enter: m ? Math.round(110 + m * 1.65) + 'ms' : '0ms',
      inset: m * 0.11 + 'px',
      lift: m * 0.023 + 'px',
      pop: 1 - m * 0.0003,
      move: m ? Math.round(180 + m * 3.4) + 'ms' : '0ms',
    }))
      el.style.setProperty('--' + name, value)
  },
  { immediate: true },
)
watch(title, (v) => (document.title = v + ' · MailDesk'), { immediate: true })
let refreshId = 0
async function refresh(quiet = false) {
  const current = ++refreshId
  const prefsVersion = version
  const registration = currentRegistration()
  const currentView = navId.value
  try {
    const data = await api('home')
    if (current !== refreshId || currentView !== navId.value) return
    if (quiet === true || version !== prefsVersion) delete data.prefs
    syncSummary(data, registration)
    ready.value = true
    fatal.value = ''
  } catch (e) {
    if (!ready.value) fatal.value = e.message
    else notify(e.message, 'error')
  }
}
async function go(v, p = {}) {
  mobile.value = false
  finder.value = false
  if (view.value === 'write' && editor.value) {
    const action = await editor.value.canLeave()
    if (action === 'blocked') return
    if (action === 'ask') {
      nextNav.value = [v, p]
      return
    }
  }
  navigate(v, p)
}
function navigate(v, p) {
  nextNav.value = null
  view.value = v
  params.value = p
  navId.value++
  window.scrollTo({ top: 0, behavior: 'instant' })
  nextTick(() => headline.value?.focus({ preventScroll: true }))
}
let timer, controller
watch(q, (s) => {
  clearTimeout(timer)
  controller?.abort()
  quickResults.value = []
  if (!s.trim()) return
  timer = setTimeout(async () => {
    const request = (controller = new AbortController())
    try {
      const r = await api('list', { Item: { Kind: 'account' }, Query: s.trim() }, request.signal)
      if (request === controller && !request.signal.aborted && finder.value && q.value === s)
        quickResults.value = r.items.slice(0, 5)
    } catch (e) {
      if (!request.signal.aborted && e.name !== 'AbortError') notify(e.message, 'error')
    }
  }, 150)
})
watch(finder, (open) => {
  if (!open) {
    clearTimeout(timer)
    controller?.abort()
  }
})
function openFinder() {
  q.value = ''
  quickResults.value = []
  finder.value = true
}
function keyboard(e) {
  document.documentElement.dataset.input = 'keyboard'
  if (!ready.value || dead.value || document.querySelector('dialog[open]')) return
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    openFinder()
    return
  }
  if (!e.altKey || e.metaKey || e.ctrlKey) return
  if (e.key.toLowerCase() === 'n') {
    e.preventDefault()
    go('write')
  }
}
function pointerInput() {
  document.documentElement.dataset.input = 'pointer'
}
let prefWriter = Promise.resolve(),
  version = 0
function prefs(p) {
  const next = { ...desk.prefs, ...p },
    now = ++version
  desk.prefs = next
  prefWriter = prefWriter.then(async () => {
    if (now !== version) return
    try {
      await api('prefs', { Prefs: next })
    } catch (e) {
      if (now === version) {
        notify(e.message, 'error')
        await refresh()
      }
    }
  })
}
async function exit() {
  try {
    await prefWriter
    await api('quit')
    dead.value = true
  } catch (e) {
    notify(e.message, 'error')
  }
}
onMounted(() => {
  refresh()
  document.addEventListener('keydown', keyboard)
  document.addEventListener('pointerdown', pointerInput, { passive: true })
  theme.addEventListener('change', onPreference)
  reduce.addEventListener('change', onPreference)
})
onUnmounted(() => {
  theme.removeEventListener('change', onPreference)
  reduce.removeEventListener('change', onPreference)
  document.removeEventListener('keydown', keyboard)
  document.removeEventListener('pointerdown', pointerInput)
})
</script>
<template>
  <div class="standby" v-if="!ready || dead">
    <img src="/mark.svg" alt="" width="52" height="52" />
    <h1>{{ dead ? 'MailDesk 已退出' : fatal ? '本机服务未连接' : 'MailDesk' }}</h1>
    <p v-if="dead">可以关闭当前页面。下次双击 MailDesk 即可打开。</p>
    <p v-if="fatal" role="alert">{{ fatal }}</p>
    <button class="btn" v-if="fatal" @click="refresh">重新连接</button>
  </div>
  <template v-else>
    <a class="skip-link" href="#workspace-content">跳到主要内容</a>
    <aside class="sidebar">
      <div class="brand">
        <img src="/mark.svg" alt="" width="40" height="40" />
        <div class="brand-wordmark">
          MailDesk
          <small>本地邮件工作台</small>
        </div>
      </div>
      <button class="compose-btn btn primary" @click="go('write')" title="写邮件 · Alt N">
        <SquarePen />
        写邮件
      </button>
      <nav aria-label="工作区">
        <template v-for="group in navGroups" :key="group.caption">
          <span class="nav-caption">{{ group.caption }}</span>
          <div v-for="[k, name, icon] in group.items" :key="k" class="side-tab">
            <button @click="go(k)" :aria-current="k === view ? 'page' : undefined">
              <component :is="icon" />
              {{ name }}
            </button>
            <small v-if="desk.counts[k] && ['account', 'draft'].includes(k)">
              {{ desk.counts[k].toLocaleString('zh-CN') }}
            </small>
          </div>
        </template>
      </nav>
      <div class="side-foot">
        <button @click="go('config')" :aria-current="view === 'config' ? 'page' : undefined">
          <Settings2 />
          应用设置
        </button>
        <div class="local-state">
          <span class="device"><HardDrive /></span>
          <div>
            本机工作区
            <small>
              <i></i>
              本地运行中
            </small>
          </div>
        </div>
      </div>
    </aside>
    <main id="workspace-content" tabindex="-1">
      <div class="frame" :class="navClass">
        <header class="topbar">
          <button class="ico hamburger" aria-label="打开导航" @click="mobile = true"><Menu /></button>
          <div class="page-heading">
            <h1 tabindex="-1" ref="headline">{{ title }}</h1>
            <p>{{ pageDescription }}</p>
          </div>
          <div class="top-tools">
            <button
              class="quick"
              aria-label="快速查找 Ctrl K"
              aria-keyshortcuts="Control+k"
              @click="openFinder"
            >
              <Search />
              <span>快速查找</span>
              <kbd aria-hidden="true">Ctrl K</kbd>
            </button>
            <button
              class="ico theme-button"
              :title="dark ? '切换浅色' : '切换深色'"
              :aria-label="dark ? '切换浅色' : '切换深色'"
              @click="prefs({ Theme: dark ? 'light' : 'dark' })"
            >
              <Sun v-if="dark" />
              <Moon v-else />
            </button>
            <button class="ico mobile-pen" v-if="view !== 'write'" aria-label="写邮件" @click="go('write')">
              <SquarePen />
            </button>
          </div>
        </header>
        <section :key="navId" class="stage">
          <Accounts v-if="view === 'account'" :params="params" @go="go" />
          <InboxView v-else-if="view === 'inbox'" :params="params" @go="go" />
          <Customers v-else-if="view === 'customer'" :params="params" @go="go" />
          <QQGroups v-else-if="view === 'qqgroups'" @go="go" />
          <Tasks v-else-if="view === 'task'" :params="params" @go="go" />
          <Write v-else-if="view === 'write'" ref="editor" :params="params" @go="go" @sync="refresh(true)" />
          <CopyLibrary v-else-if="view === 'copies'" />
          <ExternalAPI v-else-if="view === 'extapi'" />
          <Settings v-else-if="view === 'config'" :reduced="reduced" @prefs="prefs" @exit="exit" />
          <Library v-else :kind="view" :params="params" @go="go" />
        </section>
      </div>
    </main>
    <Modal drawer title="MailDesk" v-if="mobile" @close="mobile = false">
      <nav aria-label="移动导航">
        <button class="btn primary" @click="go('write')">
          <SquarePen />
          写邮件
        </button>
        <button
          v-for="[k, name, icon] in [...tabs, ['config', '应用设置', Settings2]]"
          :key="k"
          @click="go(k)"
          :aria-current="k === view ? 'page' : undefined"
        >
          <component :is="icon" />
          {{ name }}
        </button>
      </nav>
    </Modal>
    <Modal v-if="finder" title="快速查找" instant @close="finder = false">
      <div class="find">
        <Search />
        <input
          placeholder="搜索邮箱地址、分组或操作"
          aria-label="查找"
          v-model="q"
          autofocus
          maxlength="128"
          @keydown.enter="
            quickResults.length
              ? go('write', { Sender: quickResults[0].Sender })
              : matching[0] && go(matching[0][0], matching[0][3])
          "
        />
      </div>
      <div class="menu-list">
        <button v-for="i in quickResults" :key="i.ID" @click="go('write', { Sender: i.Sender })">
          <Mail />
          <span>{{ i.Sender }}</span>
          <small>写信</small>
          <ChevronRight />
        </button>
        <button v-for="[v, s, icon, p] in matching" :key="s" @click="go(v, p)">
          <component :is="icon" />
          {{ s }}
          <ChevronRight />
        </button>
      </div>
      <p v-if="!matching.length && !quickResults.length">没有匹配项</p>
    </Modal>
    <Modal title="还有未保存的编辑" v-if="nextNav" @close="nextNav = null">
      <p>离开后本次未保存的改动会丢失。已保存的内容仍在本机。</p>
      <template #foot>
        <button class="btn" @click="nextNav = null">继续编辑</button>
        <button class="btn danger" @click="navigate(...nextNav)">放弃改动</button>
      </template>
    </Modal>
  </template>
  <div class="toast-layer" aria-live="polite">
    <Transition name="toast">
      <div role="status" v-if="toast" :key="toast.id" class="toast" :class="toast.kind">
        <Check v-if="toast.kind === 'ok'" />
        <AlertCircle v-else />
        <span>{{ toast.message }}</span>
        <button aria-label="关闭提示" class="ico" @click="toast = null"><X /></button>
      </div>
    </Transition>
  </div>
</template>
