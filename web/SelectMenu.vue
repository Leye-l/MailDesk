<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useAttrs, useId, watch } from 'vue'
import { Check, ChevronDown, Search, X } from '@lucide/vue'
import {
  selectOptions,
  filterSelectOptions,
  initialSelectIndex,
  moveSelectIndex,
  selectMenuPlacement,
} from './selectMenu'
import './select-menu.css'

defineOptions({ inheritAttrs: false })
const props = defineProps({
  modelValue: { type: [String, Number], default: '' },
  options: { type: Array, default: () => [] },
  label: { type: String, default: '' },
  placeholder: { type: String, default: '请选择' },
  searchable: Boolean,
  searchPlaceholder: { type: String, default: '搜索选项' },
  wide: Boolean,
  disabled: Boolean,
  required: Boolean,
})
const emit = defineEmits(['update:modelValue', 'change'])
const attrs = useAttrs(),
  id = useId()
const root = ref(),
  trigger = ref(),
  panel = ref(),
  search = ref(),
  optionList = ref()
const opened = ref(false),
  positioned = ref(false),
  query = ref(''),
  active = ref(-1),
  placement = ref({})
const options = computed(() => selectOptions(props.options))
const filtered = computed(() => filterSelectOptions(options.value, query.value))
const selected = computed(() => options.value.find((option) => Object.is(option.value, props.modelValue)))
const accessibleLabel = computed(() => props.label || attrs['aria-label'] || '选择选项')
const selectedText = computed(
  () =>
    selected.value?.label ||
    (props.modelValue !== '' && props.modelValue !== 0 ? '当前选择已不可用' : props.placeholder),
)
const triggerAttrs = computed(() =>
  Object.fromEntries(
    Object.entries(attrs).filter(([key]) => !['class', 'style', 'aria-label'].includes(key)),
  ),
)
const listID = id + '-list'
const activeID = computed(() =>
  opened.value && active.value >= 0 ? id + '-option-' + active.value : undefined,
)
const panelStyle = computed(() => ({
  left: placement.value.left + 'px',
  top: placement.value.top + 'px',
  width: placement.value.width + 'px',
  maxHeight: placement.value.maxHeight + 'px',
  visibility: positioned.value ? 'visible' : 'hidden',
}))
let frame = 0,
  observer,
  typingTimer = 0,
  typeahead = '',
  disposed = false

function viewport() {
  const visual = window.visualViewport
  return {
    left: visual?.offsetLeft || 0,
    top: visual?.offsetTop || 0,
    width: visual?.width || innerWidth,
    height: visual?.height || innerHeight,
  }
}
function contains(node) {
  return !!node && (root.value?.contains(node) || panel.value?.contains(node))
}
function close(restoreFocus = false) {
  if (!opened.value) return
  opened.value = false
  positioned.value = false
  cancelAnimationFrame(frame)
  if (panel.value?.matches(':popover-open')) panel.value.hidePopover()
  if (restoreFocus && trigger.value?.isConnected && !props.disabled)
    trigger.value.focus({ preventScroll: true })
}
function measure() {
  if (!opened.value || !trigger.value || !panel.value) return
  const bounds = viewport(),
    rect = trigger.value.getBoundingClientRect()
  if (
    rect.bottom < bounds.top ||
    rect.top > bounds.top + bounds.height ||
    rect.right < bounds.left ||
    rect.left > bounds.left + bounds.width
  )
    return close(false)
  const shellHeight = panel.value.getBoundingClientRect().height - (optionList.value?.clientHeight || 0)
  const naturalHeight = Math.min(360, shellHeight + (optionList.value?.scrollHeight || 0) || 360)
  placement.value = selectMenuPlacement(rect, bounds, props.wide, naturalHeight)
  positioned.value = true
}
function scheduleMeasure() {
  if (!opened.value) return
  cancelAnimationFrame(frame)
  frame = requestAnimationFrame(measure)
}
async function scrollActive() {
  await nextTick()
  if (!opened.value || active.value < 0) return
  const option = document.getElementById(id + '-option-' + active.value)
  if (!option || !optionList.value) return
  const listRect = optionList.value.getBoundingClientRect(),
    rect = option.getBoundingClientRect()
  if (rect.top < listRect.top) optionList.value.scrollTop -= listRect.top - rect.top
  else if (rect.bottom > listRect.bottom) optionList.value.scrollTop += rect.bottom - listRect.bottom
}
async function open(action = 'selected', initialQuery = '') {
  if (props.disabled || opened.value || disposed) return
  window.dispatchEvent(new CustomEvent('maildesk-select-open', { detail: id }))
  query.value = initialQuery
  opened.value = true
  positioned.value = false
  active.value = ['last', 'first'].includes(action)
    ? moveSelectIndex(filtered.value, -1, action)
    : initialSelectIndex(filtered.value, props.modelValue)
  placement.value = selectMenuPlacement(trigger.value.getBoundingClientRect(), viewport(), props.wide)
  await nextTick()
  if (!opened.value || disposed || !panel.value) return
  panel.value.showPopover()
  measure()
  await nextTick()
  measure()
  if (props.searchable) search.value?.focus({ preventScroll: true })
  await scrollActive()
}
function choose(index) {
  const option = filtered.value[index]
  if (!opened.value || props.disabled || !option || option.disabled) return
  close(true)
  if (!Object.is(option.value, props.modelValue)) {
    emit('update:modelValue', option.value)
    emit('change', option.value)
  }
}
function clearSearch() {
  query.value = ''
  search.value?.focus({ preventScroll: true })
}
function move(action) {
  active.value = moveSelectIndex(filtered.value, active.value, action)
  scrollActive()
}
function navigate(event, searching = false) {
  if (event.isComposing) return
  const action = { ArrowDown: 'next', ArrowUp: 'previous', Home: 'first', End: 'last' }[event.key]
  if (action) {
    event.preventDefault()
    move(action)
  } else if (event.key === 'Enter' || (!searching && event.key === ' ')) {
    event.preventDefault()
    choose(active.value)
  } else if (!searching && event.key.length === 1 && !event.ctrlKey && !event.altKey && !event.metaKey) {
    event.preventDefault()
    clearTimeout(typingTimer)
    typeahead += event.key.toLowerCase()
    typingTimer = setTimeout(() => {
      typeahead = ''
    }, 600)
    const index = filtered.value.findIndex(
      (option) => !option.disabled && option.label.toLowerCase().startsWith(typeahead),
    )
    if (index >= 0) {
      active.value = index
      scrollActive()
    }
  }
}
function triggerKey(event) {
  if (event.isComposing || props.disabled) return
  if (opened.value) return navigate(event)
  if (['ArrowDown', 'ArrowUp', 'Enter', ' ', 'Home', 'End'].includes(event.key)) {
    event.preventDefault()
    open(
      event.key === 'ArrowUp' || event.key === 'End' ? 'last' : event.key === 'Home' ? 'first' : 'selected',
    )
  } else if (
    props.searchable &&
    event.key.length === 1 &&
    !event.ctrlKey &&
    !event.altKey &&
    !event.metaKey
  ) {
    event.preventDefault()
    open('selected', event.key)
  }
}
function outside(event) {
  if (opened.value && !contains(event.target)) close(false)
}
function otherOpened(event) {
  if (event.detail !== id) close(false)
}
function globalKey(event) {
  if (!opened.value) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    close(true)
  } else if (event.key === 'Tab') close(false)
}
function toggled(event) {
  if (event.newState === 'closed') {
    opened.value = false
    positioned.value = false
  }
}
watch(filtered, () => {
  active.value = initialSelectIndex(filtered.value, props.modelValue)
  scrollActive()
  scheduleMeasure()
})
watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) close(false)
  },
)
watch(
  () => props.modelValue,
  () => {
    if (opened.value) {
      active.value = initialSelectIndex(filtered.value, props.modelValue)
      scrollActive()
    }
  },
)
onMounted(() => {
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside, true)
  window.addEventListener('keydown', globalKey, true)
  window.addEventListener('maildesk-select-open', otherOpened)
  window.addEventListener('resize', scheduleMeasure)
  document.addEventListener('scroll', scheduleMeasure, true)
  window.visualViewport?.addEventListener('resize', scheduleMeasure)
  window.visualViewport?.addEventListener('scroll', scheduleMeasure)
  observer = new ResizeObserver(scheduleMeasure)
  observer.observe(trigger.value)
  observer.observe(panel.value)
})
onBeforeUnmount(() => {
  close(false)
  disposed = true
  cancelAnimationFrame(frame)
  clearTimeout(typingTimer)
  observer?.disconnect()
  document.removeEventListener('pointerdown', outside, true)
  document.removeEventListener('focusin', outside, true)
  window.removeEventListener('keydown', globalKey, true)
  window.removeEventListener('maildesk-select-open', otherOpened)
  window.removeEventListener('resize', scheduleMeasure)
  document.removeEventListener('scroll', scheduleMeasure, true)
  window.visualViewport?.removeEventListener('resize', scheduleMeasure)
  window.visualViewport?.removeEventListener('scroll', scheduleMeasure)
})
</script>

<template>
  <div ref="root" class="select-menu" :class="attrs.class" :style="attrs.style">
    <button
      ref="trigger"
      v-bind="triggerAttrs"
      type="button"
      class="select-menu-trigger"
      data-select-menu
      :data-value="String(modelValue)"
      role="combobox"
      :aria-label="accessibleLabel"
      aria-haspopup="listbox"
      :aria-expanded="opened"
      :aria-controls="listID"
      :aria-activedescendant="!searchable ? activeID : undefined"
      :aria-required="required || undefined"
      :disabled="disabled"
      :class="{ 'is-open': opened, 'is-placeholder': !selected }"
      :title="
        selected
          ? [selected.label, selected.description, selected.meta].filter(Boolean).join(' · ')
          : selectedText
      "
      @click="opened ? close(true) : open()"
      @keydown="triggerKey"
    >
      <span class="select-menu-value">{{ selectedText }}</span>
      <ChevronDown class="select-menu-chevron" aria-hidden="true" />
    </button>
    <div
      ref="panel"
      popover="manual"
      class="select-menu-panel"
      :class="{ 'is-wide': wide }"
      :style="panelStyle"
      :data-side="placement.side"
      @toggle="toggled"
    >
      <div v-if="searchable" class="select-menu-search">
        <Search aria-hidden="true" />
        <input
          ref="search"
          v-model="query"
          type="text"
          autocomplete="off"
          spellcheck="false"
          :aria-label="accessibleLabel + '搜索'"
          :placeholder="searchPlaceholder"
          role="combobox"
          aria-autocomplete="list"
          aria-haspopup="listbox"
          :aria-controls="listID"
          :aria-expanded="opened"
          :aria-activedescendant="activeID"
          @keydown="navigate($event, true)"
        />
        <button
          v-if="query"
          type="button"
          class="select-menu-clear"
          :aria-label="'清空' + accessibleLabel + '搜索'"
          @click="clearSearch"
        >
          <X aria-hidden="true" />
        </button>
      </div>
      <div
        :id="listID"
        ref="optionList"
        class="select-menu-options"
        role="listbox"
        :aria-label="accessibleLabel + '选项'"
      >
        <div
          v-for="(option, index) in filtered"
          :id="id + '-option-' + index"
          :key="typeof option.value + ':' + option.value"
          role="option"
          class="select-menu-option"
          :class="{
            'is-active': index === active,
            'is-selected': Object.is(option.value, modelValue),
            'is-disabled': option.disabled,
          }"
          :data-value="String(option.value)"
          :aria-selected="Object.is(option.value, modelValue)"
          :aria-disabled="option.disabled || undefined"
          :title="[option.label, option.description, option.meta].filter(Boolean).join(' · ')"
          @pointerdown="$event.pointerType === 'mouse' && $event.preventDefault()"
          @pointermove="!option.disabled && (active = index)"
          @click="choose(index)"
        >
          <div class="select-menu-option-copy">
            <span class="select-menu-option-label">{{ option.label }}</span>
            <small v-if="option.description" class="select-menu-option-description">
              {{ option.description }}
            </small>
          </div>
          <span v-if="option.meta" class="select-menu-option-meta">{{ option.meta }}</span>
          <span class="select-menu-option-check">
            <Check v-if="Object.is(option.value, modelValue)" aria-hidden="true" />
          </span>
        </div>
        <div v-if="!filtered.length" class="select-menu-empty" role="status">
          <Search aria-hidden="true" />
          <strong>{{ query.trim() ? '没有匹配的选项' : '暂无可选项' }}</strong>
          <span>{{ query.trim() ? '换个关键词试试，或清空搜索。' : '请刷新列表后再试。' }}</span>
        </div>
      </div>
      <div class="select-menu-foot" aria-hidden="true">
        <span>{{ query.trim() ? '找到' : '共' }} {{ filtered.length }} 项</span>
        <span>↑↓ 切换 · Enter 选择</span>
      </div>
      <span class="select-menu-sr" role="status" aria-live="polite">
        {{ opened ? filtered.length + ' 个选项可选' : '' }}
      </span>
    </div>
  </div>
</template>
