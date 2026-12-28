<script setup>
import { computed, ref, onBeforeUnmount, useId, nextTick } from 'vue'
import { ChevronDown, Plus, Clock3, Mail, Star } from '@lucide/vue'
import { api, byteLength, same, desk } from './api'
const props = defineProps({ sender: Boolean, modelValue: String })
const emit = defineEmits(['update:modelValue', 'add', 'problem'])
const title = computed(() => (props.sender ? '发件人' : '收件人'))
const items = ref([]),
  expanded = ref(false),
  active = ref(-1),
  input = ref(),
  uid = useId()
let timer, controller
function hide() {
  expanded.value = false
  active.value = -1
  clearTimeout(timer)
  controller?.abort()
}
onBeforeUnmount(hide)
async function list(q = '') {
  controller?.abort()
  const current = (controller = new AbortController())
  try {
    const result = await api(props.sender ? 'suggest' : 'recent', { Query: q }, current.signal)
    if (current !== controller || current.signal.aborted || document.activeElement !== input.value) return
    items.value = result
    expanded.value = props.sender || items.value.length > 0
    active.value = -1
  } catch (e) {
    if (current === controller && !current.signal.aborted && e.name !== 'AbortError')
      emit('problem', e.message)
  }
}
function onType(e) {
  hide()
  const q = e.target.value.trim()
  if (q.includes('----')) {
    input.value.value = props.modelValue
    emit('problem', '只需填写邮箱地址，请勿输入密码或令牌')
    return
  }
  emit('update:modelValue', q)
  timer = setTimeout(() => list(q), 180)
}
function pick(v) {
  emit('update:modelValue', v)
  hide()
  input.value.focus()
}
function move(by) {
  if (!expanded.value) {
    list()
    return
  }
  if (!items.value.length) return
  active.value =
    active.value < 0
      ? by > 0
        ? 0
        : items.value.length - 1
      : (active.value + by + items.value.length) % items.value.length
  nextTick(() => document.getElementById(uid + '-' + active.value)?.scrollIntoView({ block: 'nearest' }))
}
function toggle() {
  if (expanded.value) hide()
  else if (document.activeElement === input.value) list()
  else input.value.focus()
}
// Match the entire clipboard entry; never extract the first address from a list.
function clipboardAddress(raw) {
  if (raw.length > 1024 || /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(raw)) return ''
  let address = raw.trim()
  const outlook = /^([^<>]+)<([^<>]+)>$/.exec(address)
  if (outlook) {
    let name = outlook[1].trim()
    // A comma is part of a name only inside quotes, e.g. "Smith, Alex".
    if (/^(?:"[^"]+"|“[^“”]+”|'[^']+')$/.test(name)) name = name.slice(1, -1).trim().replace(/[,，]/g, ' ')
    if (!/^[\p{L}\p{N}][\p{L}\p{M}\p{N}\p{Zs}.'’·-]*$/u.test(name)) return ''
    address = outlook[2].trim()
  }
  const parts = address.split('@')
  if (parts.length !== 2 || byteLength(address) > 254) return ''
  if (!parts[0].split('.').every((s) => /^[\p{L}\p{M}\p{N}!#$%&'*+/=?^_`{}~-]+$/u.test(s))) return ''
  const labels = parts[1].split('.')
  const domainLabel = /^[\p{L}\p{N}](?:[\p{L}\p{M}\p{N}-]{0,61}[\p{L}\p{N}])?$/u
  return labels.length >= 2 && labels.every((s) => domainLabel.test(s)) ? address : ''
}
function paste(e) {
  const raw = e.clipboardData?.getData('text/plain') || ''
  const field = e.currentTarget
  const whole = field.selectionStart === 0 && field.selectionEnd === field.value.length
  const credentials = raw.includes('----')
  const address = credentials ? '' : clipboardAddress(raw)
  // Keep the browser's normal insertion and undo for already-clean addresses.
  if (whole && address && address === raw) return
  e.preventDefault()
  hide()
  if (credentials) emit('problem', '这里只接收单个邮箱地址，请勿粘贴密码或令牌')
  else if (!address) emit('problem', '请只粘贴一个完整的邮箱地址，如 姓名 <name@example.org>')
  else if (!whole) emit('problem', '请先全选或清空原地址，再粘贴新地址')
  else emit('update:modelValue', address)
}
defineExpose({ focus: () => input.value?.focus() })
function openAdd() {
  hide()
  emit('add')
}
</script>
<template>
  <div
    class="editor-line address"
    @focusout="
      (e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) hide()
      }
    "
  >
    <label :for="uid">{{ title }}</label>
    <input
      :id="uid"
      ref="input"
      type="text"
      inputmode="email"
      autocomplete="off"
      spellcheck="false"
      :value="modelValue"
      :placeholder="sender ? '选择或输入发件邮箱' : '输入一个收件邮箱'"
      role="combobox"
      aria-autocomplete="list"
      :aria-expanded="expanded"
      :aria-controls="expanded ? uid + '-list' : undefined"
      :aria-activedescendant="active >= 0 ? uid + '-' + active : undefined"
      maxlength="254"
      @input="onType"
      @focus="list()"
      @paste="paste"
      @keydown.down.prevent="move(1)"
      @keydown.up.prevent="move(-1)"
      @keydown.enter.prevent="active >= 0 ? pick(items[active]) : hide()"
      @keydown.esc.stop="hide()"
      @keydown.tab="hide"
    />
    <button
      class="ico"
      v-if="sender"
      aria-label="展开邮箱"
      title="选择发件邮箱"
      @mousedown.prevent
      @click="toggle"
    >
      <ChevronDown />
    </button>
    <button class="ico" v-if="sender" aria-label="添加邮箱" title="添加邮箱" @click="openAdd">
      <Plus />
    </button>
    <div
      class="suggestions"
      :id="uid + '-list'"
      role="listbox"
      v-if="expanded"
      :aria-label="sender ? '已添加的邮箱' : '最近提交的收件地址'"
    >
      <small>
        {{ sender ? (items.length ? '已添加的邮箱' : '没有匹配地址，点击右侧加号添加') : '最近收件人' }}
      </small>
      <div
        v-for="(v, k) in items"
        :key="v"
        :id="uid + '-' + k"
        role="option"
        :aria-selected="k === active"
        :class="{ point: k === active }"
        @mousedown.prevent
        @click="pick(v)"
      >
        <Mail v-if="sender" />
        <Clock3 v-else />
        <span>{{ v }}</span>
        <Star v-if="sender && same(v, desk.defaultSender)" fill="currentColor" />
      </div>
    </div>
  </div>
</template>
