<script setup>
import { computed, ref, useId } from 'vue'
import { defaultProductStyle, productStylePresets, productStyleIssue } from './productTextStyle'

const props = defineProps({ modelValue: { type: Object, default: null } })
const emit = defineEmits(['update:modelValue'])
const id = useId(),
  section = ref()
const mode = computed(() => props.modelValue?.Mode || 'original')
const issue = computed(() => productStyleIssue(props.modelValue))
function change(key, value) {
  emit('update:modelValue', { ...defaultProductStyle, ...(props.modelValue || {}), [key]: value })
}
function changeMode(value) {
  emit(
    'update:modelValue',
    value === 'original' ? null : { ...defaultProductStyle, ...(props.modelValue || {}), Mode: value },
  )
}
function preset(row) {
  emit('update:modelValue', {
    ...defaultProductStyle,
    ...(props.modelValue || {}),
    Mode: 'gradient',
    StartColor: row.start,
    EndColor: row.end,
  })
}
function pickerColor(value) {
  return /^#[0-9a-f]{6}$/i.test(value || '') ? value : '#4f46e5'
}
function focusFirstIssue() {
  if (!issue.value) return false
  let label = !/^#[0-9a-f]{6}$/i.test(props.modelValue?.StartColor || '')
    ? '起始颜色值'
    : !/^#[0-9a-f]{6}$/i.test(props.modelValue?.EndColor || '')
      ? '结束颜色值'
      : '标题字号'
  const input = section.value?.querySelector(`[aria-label="${label}"]`)
  input?.focus({ preventScroll: true })
  input?.scrollIntoView({ block: 'center', behavior: 'instant' })
  return !!input
}
defineExpose({ focusFirstIssue })
</script>
<template>
  <section ref="section" class="product-text-style" aria-label="产品名称文字样式">
    <div class="product-style-head">
      <div>
        <strong>产品名称文字样式</strong>
        <p>只调整正文中首次出现的产品名称，不改变邮件主题或页脚。</p>
      </div>
      <label class="product-style-mode" :for="`${id}-mode`">
        文字样式
        <select
          :id="`${id}-mode`"
          aria-label="产品名称样式"
          :value="mode"
          @change="changeMode($event.target.value)"
        >
          <option value="original">保持原样</option>
          <option value="solid">纯色文字</option>
          <option value="gradient">渐变文字</option>
        </select>
      </label>
    </div>
    <div class="product-style-presets" aria-label="渐变预设">
      <button
        v-for="row in productStylePresets"
        :key="row.name"
        type="button"
        class="product-style-preset"
        @click="preset(row)"
      >
        <span
          aria-hidden="true"
          :style="{ background: `linear-gradient(90deg, ${row.start}, ${row.end})` }"
        ></span>
        {{ row.name }}
      </button>
    </div>
    <template v-if="mode !== 'original'">
      <div class="product-style-grid">
        <div class="product-style-color">
          <label :for="`${id}-start`">{{ mode === 'solid' ? '文字颜色' : '起始颜色' }}</label>
          <div class="product-color-pair">
            <input
              type="color"
              aria-label="起始颜色"
              :value="pickerColor(modelValue.StartColor)"
              @input="change('StartColor', $event.target.value)"
            />
            <input
              :id="`${id}-start`"
              aria-label="起始颜色值"
              :value="modelValue.StartColor"
              :aria-invalid="!/^#[0-9a-f]{6}$/i.test(modelValue.StartColor || '')"
              placeholder="#4f46e5"
              spellcheck="false"
              autocomplete="off"
              @input="change('StartColor', $event.target.value)"
            />
          </div>
        </div>
        <div v-if="mode === 'gradient'" class="product-style-color">
          <label :for="`${id}-end`">结束颜色</label>
          <div class="product-color-pair">
            <input
              type="color"
              aria-label="结束颜色"
              :value="pickerColor(modelValue.EndColor)"
              @input="change('EndColor', $event.target.value)"
            />
            <input
              :id="`${id}-end`"
              aria-label="结束颜色值"
              :value="modelValue.EndColor"
              :aria-invalid="!/^#[0-9a-f]{6}$/i.test(modelValue.EndColor || '')"
              placeholder="#a855f7"
              spellcheck="false"
              autocomplete="off"
              @input="change('EndColor', $event.target.value)"
            />
          </div>
        </div>
        <label v-if="mode === 'gradient'" :for="`${id}-direction`">
          渐变方向
          <select
            :id="`${id}-direction`"
            aria-label="渐变方向"
            :value="modelValue.Direction"
            @change="change('Direction', $event.target.value)"
          >
            <option value="horizontal">左右渐变 · 逐字</option>
            <option value="vertical">上下渐变 · 逐行</option>
            <option value="diagonal">左上到右下</option>
          </select>
        </label>
        <label :for="`${id}-size`">
          字号（12–48 px）
          <input
            :id="`${id}-size`"
            type="number"
            aria-label="标题字号"
            inputmode="numeric"
            min="12"
            max="48"
            step="1"
            :value="modelValue.FontSize"
            :aria-invalid="
              !Number.isInteger(modelValue.FontSize) || modelValue.FontSize < 12 || modelValue.FontSize > 48
            "
            @input="change('FontSize', $event.target.value === '' ? '' : Number($event.target.value))"
          />
        </label>
        <label :for="`${id}-align`">
          对齐方式
          <select
            :id="`${id}-align`"
            aria-label="标题对齐"
            :value="modelValue.Align"
            @change="change('Align', $event.target.value)"
          >
            <option value="left">左对齐</option>
            <option value="center">居中</option>
            <option value="right">右对齐</option>
          </select>
        </label>
        <label class="product-style-bold">
          <input
            type="checkbox"
            aria-label="标题加粗"
            :checked="modelValue.Bold"
            @change="change('Bold', $event.target.checked)"
          />
          标题加粗
        </label>
      </div>
      <p v-if="issue" class="error product-style-error" role="alert">{{ issue }}</p>
      <p v-if="modelValue.Direction === 'vertical' && mode === 'gradient'" class="product-style-note">
        上下渐变按换行逐行变化，单行建议左右渐变。
      </p>
      <p class="product-style-note">
        使用逐字着色，不依赖透明文字或外部图片；不同邮箱的字体显示可能略有差别。
      </p>
    </template>
  </section>
</template>
<style scoped>
.product-text-style {
  min-width: 0;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--soft);
  padding: 14px;
  margin: 14px 0 18px;
}
.product-style-head {
  display: flex;
  align-items: start;
  justify-content: space-between;
  gap: 18px;
  min-width: 0;
}
.product-style-head strong {
  font-size: 13px;
  color: var(--ink);
}
.product-style-head p,
.product-style-note {
  font-size: 12px;
  line-height: 1.65;
  color: var(--muted);
  margin-top: 5px;
  overflow-wrap: anywhere;
}
.product-style-mode {
  min-width: 150px;
}
.product-text-style label,
.product-style-color {
  display: grid;
  gap: 6px;
  min-width: 0;
  font-size: 12px;
}
.product-text-style input,
.product-text-style select {
  width: 100%;
  min-width: 0;
  margin: 0;
}
.product-style-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  margin-top: 12px;
  align-items: start;
}
.product-style-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 13px;
}
.product-style-preset {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  min-height: 36px;
  border: 1px solid var(--border);
  background: var(--paper);
  padding: 6px 9px;
  border-radius: 7px;
  color: var(--text);
}
.product-style-preset span {
  width: 28px;
  height: 10px;
  border-radius: 6px;
  flex: none;
}
.product-color-pair {
  display: grid;
  grid-template-columns: 42px minmax(0, 1fr);
  gap: 7px;
  align-items: center;
}
.product-color-pair input[type='color'] {
  padding: 4px;
  height: 42px;
  cursor: pointer;
}
.product-style-grid .product-style-bold {
  display: flex;
  align-items: center;
  gap: 8px;
  align-self: end;
  min-height: 42px;
}
.product-style-bold input {
  width: 16px;
  height: 16px;
  flex: none;
}
.product-style-error {
  font-size: 12px;
  margin-top: 10px;
  overflow-wrap: anywhere;
}
.product-text-style [aria-invalid='true'] {
  border-color: var(--coral);
}
@media (max-width: 700px) {
  .product-style-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .product-style-head {
    flex-wrap: wrap;
  }
  .product-style-mode {
    width: 100%;
  }
}
@media (max-width: 400px) {
  .product-style-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
