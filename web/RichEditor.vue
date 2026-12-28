<script setup>
import { onMounted, ref, onBeforeUnmount, shallowRef, nextTick } from 'vue'
import { Editor, EditorContent } from '@tiptap/vue-3'
import { Fragment, Slice } from '@tiptap/pm/model'
import StarterKit from '@tiptap/starter-kit'
import {
  Bold,
  Italic,
  Underline,
  Strikethrough,
  Heading2,
  Quote,
  List,
  ListOrdered,
  Link2,
  Undo2,
  Redo2,
  RemoveFormatting,
  Pilcrow,
} from '@lucide/vue'
import Modal from './Modal.vue'
import { clean, clipboardHTML, isWebLink, htmlOf } from './mailFormat'
const props = defineProps({ initial: String, format: String })
const emit = defineEmits(['change', 'dropFiles', 'problem'])
const editor = shallowRef(null),
  active = ref({}),
  link = ref(false),
  url = ref(''),
  label = ref(''),
  linkError = ref(''),
  plain = ref(),
  text = ref(props.initial)
const parseOptions = { preserveWhitespace: 'full' }
const multiline = ref(false)
let originalLabel = ''
const tools = [
  ['bold', '粗体 · Ctrl B', Bold, 'toggleBold'],
  ['italic', '斜体 · Ctrl I', Italic, 'toggleItalic'],
  ['underline', '下划线 · Ctrl U', Underline, 'toggleUnderline'],
  ['strike', '删除线', Strikethrough, 'toggleStrike'],
  ['heading', '小标题', Heading2, 'toggleHeading'],
  ['bulletList', '无序列表', List, 'toggleBulletList'],
  ['orderedList', '有序列表', ListOrdered, 'toggleOrderedList'],
  ['blockquote', '引用', Quote, 'toggleBlockquote'],
  ['link', '超链接 · Ctrl K', Link2, 'link'],
  ['clear', '清除格式', RemoveFormatting, 'clear'],
  ['undo', '撤销', Undo2, 'undo'],
  ['redo', '重做', Redo2, 'redo'],
]
function sync(e) {
  const state = {}
  for (const [name] of tools) {
    state[name] = e.isActive(name)
  }
  state.undo = e.can().undo()
  state.redo = e.can().redo()
  active.value = state
}
function update(e) {
  emit('change', e.isEmpty ? '' : e.getHTML(), e.getText().length)
}
// ProseMirror's default clipboard text parser coalesces consecutive newlines.
function pasteText(input, context, plainText, view) {
  const { schema } = view.state,
    marks = context.marks()
  const lines = input
    .split(/\r\n?|\n/)
    .map((line) => schema.nodes.paragraph.create(null, line ? schema.text(line, marks) : null))
  return Slice.maxOpen(Fragment.fromArray(lines))
}
onMounted(() => {
  if (props.format !== 'HTML') return
  editor.value = new Editor({
    injectCSS: false,
    parseOptions,
    content: clean(props.initial),
    extensions: [
      StarterKit.configure({
        codeBlock: false,
        heading: { levels: [2, 3] },
        trailingNode: false,
        link: {
          openOnClick: false,
          autolink: false,
          linkOnPaste: false,
          HTMLAttributes: { target: null, rel: 'noopener noreferrer' },
          isAllowedUri: isWebLink,
        },
      }),
    ],
    editorProps: {
      attributes: {
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': '正文',
        spellcheck: 'false',
        class: 'prose',
      },
      transformPastedHTML: clipboardHTML,
      clipboardTextParser: pasteText,
      handleDrop(view, event) {
        if (!event.dataTransfer?.files?.length) return false
        event.preventDefault()
        emit('dropFiles', event.dataTransfer.files)
        return true
      },
      handlePaste(view, event) {
        if (event.clipboardData?.files?.length) {
          event.preventDefault()
          emit('dropFiles', event.clipboardData.files)
          return true
        }
        return false
      },
      handleKeyDown(view, e) {
        if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
          e.preventDefault()
          e.stopPropagation()
          toggleLink()
          return true
        }
        return false
      },
    },
    onUpdate: ({ editor: e }) => update(e),
    onTransaction: ({ editor: e }) => sync(e),
    onCreate: ({ editor: e }) => sync(e),
  })
})
onBeforeUnmount(() => editor.value?.destroy())
function toggleLink() {
  const e = editor.value
  if (e.isActive('link')) e.commands.extendMarkRange('link')
  const { from, to } = e.state.selection
  originalLabel = e.state.doc.textBetween(from, to, '\n', '\n')
  multiline.value = originalLabel.includes('\n')
  label.value = originalLabel
  url.value = e.getAttributes('link').href || ''
  linkError.value = ''
  link.value = true
}
function closeLink() {
  link.value = false
  // The dialog already returned DOM focus, but the native range may still
  // point outside the final paragraph after Ctrl+A. Sync the editor's range.
  nextTick(() => {
    if (!editor.value?.isDestroyed) editor.value?.view.focus()
  })
}
function setLink(unset = false) {
  const e = editor.value
  const { empty, to, $from, $to } = e.state.selection
  if (unset) {
    e.chain().unsetLink().setTextSelection(to).run()
    closeLink()
    return
  }
  const input = url.value.trim()
  if (!isWebLink(input)) {
    linkError.value = '请填写完整的 https:// 网址'
    return
  }
  const href = new URL(input).href
  const chain = e.chain()
  if (!empty && label.value === originalLabel) {
    // Mark the original range instead of flattening paragraphs, lists and styles.
    chain.setLink({ href }).setTextSelection(to)
  } else {
    const previous = empty ? e.state.storedMarks || $from.marks() : $from.marksAcross($to) || []
    const marks = previous.filter((m) => !m.type.excludes(e.schema.marks.link)).map((m) => m.toJSON())
    marks.push({ type: 'link', attrs: { href } })
    chain.insertContent({ type: 'text', text: label.value.trim() || href, marks })
  }
  chain
    .command(({ tr, state }) => {
      // Only reset the typing mark; unsetLink expands to the entire inserted range.
      tr.removeStoredMark(state.schema.marks.link)
      return true
    })
    .run()
  closeLink()
}
function run(cmd) {
  if (!editor.value) return
  const c = editor.value.chain().focus()
  if (cmd === 'link') toggleLink()
  else if (cmd === 'clear') c.unsetAllMarks().clearNodes().run()
  else if (cmd === 'toggleHeading') c.toggleHeading({ level: 2 }).run()
  else c[cmd]().run()
}
function addEnd(i) {
  if (props.format !== 'HTML') {
    text.value += (text.value ? '\n\n' : '') + i.Body
    emit('change', text.value, text.value.length)
    plain.value?.focus()
  } else {
    const e = editor.value
    if (e.isEmpty) e.commands.setContent(htmlOf(i), { parseOptions })
    else e.chain().focus('end').insertContentAt(e.state.doc.content.size, htmlOf(i)).run()
  }
}
defineExpose({ addEnd, focus: () => editor.value?.commands.focus() || plain.value?.focus() })
</script>
<template>
  <div class="toolbar" v-if="format === 'HTML'" role="group" aria-label="正文格式">
    <template v-for="([key, title, icon, cmd], idx) in tools" :key="key">
      <span v-if="[4, 8, 10].includes(idx)" class="divider"></span>
      <button
        class="ico"
        :disabled="['undo', 'redo'].includes(key) && !active[key]"
        :aria-label="title.split(' ·')[0]"
        :title="title"
        :aria-pressed="!['clear', 'undo', 'redo'].includes(key) ? !!active[key] : undefined"
        @mousedown.prevent
        @click="run(cmd)"
      >
        <component :is="icon" />
      </button>
    </template>
  </div>
  <EditorContent v-if="format === 'HTML'" class="editor-area" :editor="editor" />
  <textarea
    v-else
    class="editor-area plain-body"
    v-model="text"
    aria-label="正文"
    placeholder="写点什么…"
    @input="(e) => emit('change', e.target.value, e.target.value.length)"
  ></textarea>
  <Modal v-if="link" title="插入超链接" @close="closeLink">
    <p v-if="multiline">将保留选中文字的格式和分段。</p>
    <label v-else>
      显示文字
      <input v-model="label" placeholder="默认使用网址" maxlength="240" />
    </label>
    <label>
      链接地址
      <input
        autofocus
        v-model="url"
        @keyup.enter="setLink()"
        placeholder="https://example.com"
        maxlength="2048"
      />
    </label>
    <p v-if="linkError" role="alert" class="error">{{ linkError }}</p>
    <template #foot>
      <button v-if="active.link" class="link bad push" @click="setLink(true)">移除链接</button>
      <button class="btn" @click="closeLink">取消</button>
      <button class="btn primary" @click="setLink()">插入链接</button>
    </template>
  </Modal>
</template>
