<script setup lang="ts">
import { ref, computed } from 'vue'
import Prism from 'prismjs'
import 'prismjs/components/prism-python'
import 'prismjs/components/prism-go'
import 'prismjs/components/prism-bash'
import 'prismjs/components/prism-rust'
import 'prismjs/components/prism-sql'
import 'prismjs/components/prism-docker'
import 'prismjs/components/prism-json'
import 'prismjs/components/prism-javascript'
import 'prismjs/components/prism-typescript'
import 'prismjs/components/prism-markup-templating'
import 'prismjs/components/prism-php'
import 'prismjs/components/prism-csharp'
import 'prismjs/components/prism-powershell'
import 'prismjs/components/prism-c'
import 'prismjs/components/prism-cpp'
import 'prismjs/components/prism-nasm'

const props = defineProps<{
  code: string
  language?: string
  selectedBlankText?: string | null
  correctBlankText?: string | null
  blankState?: 'idle' | 'selected' | 'correct' | 'wrong'
}>()

const copied = ref(false)

const normalizedLang = computed(() => {
  const l = (props.language || '').toLowerCase().trim()
  switch (l) {
    case 'c#':
    case 'cs':
      return 'csharp'
    case 'c++':
      return 'cpp'
    case 'js':
      return 'javascript'
    case 'ts':
      return 'typescript'
    case 'py':
      return 'python'
    case 'golang':
      return 'go'
    case 'ps1':
    case 'ps':
      return 'powershell'
    case 'sh':
    case 'shell':
      return 'bash'
    case 'dockerfile':
      return 'docker'
    case 'asm':
    case 'assembly':
    case 'x86':
    case 'x86-64':
    case 'nasm':
      return 'nasm'
    default:
      return l || 'text'
  }
})

function escapeHtml(str: string): string {
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#039;')
}

// Strip leading ```lang and trailing ``` and normalize blank markers
const cleanCode = computed(() => {
  let c = (props.code || '').trim()
  if (c.startsWith('```')) {
    const firstNewline = c.indexOf('\n')
    if (firstNewline !== -1) {
      c = c.substring(firstNewline + 1)
    } else {
      c = ''
    }
  }
  if (c.endsWith('```')) {
    c = c.substring(0, c.length - 3)
  }
  c = c.trim()
  if (!c.includes('___BLANK___')) {
    c = c.replace(/(?:\{\{\s*BLANK\s*\}\}|\[\s*BLANK\s*\]|<\s*BLANK\s*>|\/\*\s*___+\s*\*\/|___+)/g, '___BLANK___')
  }
  return c
})

const hasBlank = computed(() => cleanCode.value.includes('___BLANK___'))

const highlightedHtml = computed(() => {
  const raw = cleanCode.value
  const lang = normalizedLang.value
  const grammar = Prism.languages[lang]

  let html = grammar ? Prism.highlight(raw, grammar, lang) : escapeHtml(raw)

  if (raw.includes('___BLANK___')) {
    const state = props.blankState || (props.selectedBlankText ? 'selected' : 'idle')
    let slotHtml = ''

    if (state === 'idle' || !props.selectedBlankText) {
      slotHtml = `<span class="inline-flex items-center gap-1 px-2.5 py-0.5 mx-0.5 rounded-md border border-dashed border-sky-400 bg-sky-500/20 text-sky-300 font-sans font-semibold text-xs tracking-wide shadow-sm animate-pulse select-none">[ ? вставьте блок ]</span>`
    } else if (state === 'selected') {
      slotHtml = `<span class="inline-flex items-center gap-1 px-2.5 py-0.5 mx-0.5 rounded-md border-2 border-sky-400 bg-sky-500/30 text-white font-mono font-bold shadow-md shadow-sky-500/20">${escapeHtml(props.selectedBlankText)}</span>`
    } else if (state === 'correct') {
      slotHtml = `<span class="inline-flex items-center gap-1 px-2.5 py-0.5 mx-0.5 rounded-md border-2 border-emerald-400 bg-emerald-500/30 text-emerald-100 font-mono font-bold shadow-md shadow-emerald-500/20">✓ ${escapeHtml(props.selectedBlankText)}</span>`
    } else if (state === 'wrong') {
      const wrongPart = `<span class="px-2 py-0.5 rounded-md border border-rose-500/70 bg-rose-950/80 text-rose-300 line-through font-mono text-xs">${escapeHtml(props.selectedBlankText)}</span>`
      const rightPart = props.correctBlankText
        ? `<span class="px-2.5 py-0.5 rounded-md border-2 border-emerald-400 bg-emerald-500/30 text-emerald-100 font-mono font-bold shadow-md">✓ ${escapeHtml(props.correctBlankText)}</span>`
        : ''
      slotHtml = `<span class="inline-flex flex-wrap items-center gap-1.5 mx-0.5 align-middle">${wrongPart}${rightPart}</span>`
    }

    html = html.replace(/___BLANK___/g, () => slotHtml)
  }

  return html
})

const copyCode = async () => {
  try {
    const textToCopy = props.selectedBlankText
      ? cleanCode.value.replace(/___BLANK___/g, props.selectedBlankText)
      : cleanCode.value
    await navigator.clipboard.writeText(textToCopy)
    copied.value = true
    setTimeout(() => { copied.value = false }, 2000)
  } catch (e) {
    console.error('Failed to copy', e)
  }
}
</script>

<template>
  <div class="relative group my-3 rounded-xl overflow-hidden border border-slate-700 bg-slate-900 shadow-inner">
    <div class="flex items-center justify-between px-3 py-1.5 bg-slate-800/80 border-b border-slate-700/60 text-xs text-slate-400">
      <div class="flex items-center gap-2">
        <span class="font-mono uppercase tracking-wider text-[11px] text-sky-400">{{ language || 'code' }}</span>
        <span v-if="hasBlank" class="px-1.5 py-0.2 rounded bg-sky-500/20 border border-sky-500/40 text-sky-300 text-[10px] font-medium">
          Интерактивный блок
        </span>
      </div>
      <button 
        @click="copyCode" 
        class="hover:text-slate-200 transition-colors flex items-center gap-1 text-[11px]"
      >
        <span v-if="copied" class="text-emerald-400">Copied!</span>
        <span v-else>Copy</span>
      </button>
    </div>
    <div class="p-3 sm:p-3.5">
      <pre class="overflow-x-auto !bg-slate-950/80 !m-0 !p-4 sm:!p-5 rounded-xl border border-slate-700/70 text-sm font-mono leading-relaxed"><code :class="`language-${normalizedLang}`" v-html="highlightedHtml"></code></pre>
    </div>
  </div>
</template>
