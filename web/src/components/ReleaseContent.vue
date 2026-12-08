<script setup lang="ts">
import CodeBlock, { type CodeLanguage } from './CodeBlock.vue';

export interface ReleaseBlock {
  tipo: 'paragrafo' | 'lista' | 'codigo';
  texto?: string;
  linguagem?: string;
  itens?: string[];
}

interface InlinePart {
  type: 'text' | 'code' | 'link' | 'strong';
  text: string;
  href?: string;
}

defineProps<{ blocks: ReleaseBlock[] }>();

function codeLanguage(language = ''): CodeLanguage | null {
  const supported: CodeLanguage[] = ['bash', 'javascript', 'json', 'markdown', 'php', 'yaml'];
  return supported.find((value) => value === language.toLowerCase()) ?? null;
}

// Only explicit HTTP(S) links are clickable; **bold** becomes <strong>; everything else stays text.
function inlineParts(item: string): InlinePart[] {
  const parts: InlinePart[] = [];
  const pattern = /`([^`\n]+)`|\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>]+)|\*\*([^*\n]+)\*\*/g;
  let end = 0;
  for (const match of item.matchAll(pattern)) {
    const start = match.index;
    if (start > end) parts.push({ type: 'text', text: item.slice(end, start) });
    if (match[1]) parts.push({ type: 'code', text: match[1] });
    else if (match[2] && match[3]) parts.push({ type: 'link', text: match[2], href: match[3] });
    else if (match[5]) parts.push({ type: 'strong', text: match[5] });
    else if (match[4]) {
      const url = match[4].replace(/[.,;:!?]+$/, '');
      parts.push({ type: 'link', text: url, href: url });
      if (url.length < match[4].length) parts.push({ type: 'text', text: match[4].slice(url.length) });
    }
    end = start + match[0].length;
  }
  if (end < item.length) parts.push({ type: 'text', text: item.slice(end) });
  return parts;
}
</script>

<template>
  <div class="release-content">
    <template v-for="(block, index) in blocks" :key="index">
      <ul v-if="block.tipo === 'lista'">
        <li v-for="(item, itemIndex) in block.itens" :key="itemIndex"><template v-for="(part, partIndex) in inlineParts(item)" :key="partIndex"><code v-if="part.type === 'code'">{{ part.text }}</code><a v-else-if="part.type === 'link'" :href="part.href" target="_blank" rel="noopener noreferrer">{{ part.text }}</a><strong v-else-if="part.type === 'strong'">{{ part.text }}</strong><template v-else>{{ part.text }}</template></template></li>
      </ul>
      <p v-else-if="block.tipo === 'paragrafo'"><template v-for="(part, partIndex) in inlineParts(block.texto ?? '')" :key="partIndex"><code v-if="part.type === 'code'">{{ part.text }}</code><a v-else-if="part.type === 'link'" :href="part.href" target="_blank" rel="noopener noreferrer">{{ part.text }}</a><strong v-else-if="part.type === 'strong'">{{ part.text }}</strong><template v-else>{{ part.text }}</template></template></p>
      <template v-else-if="block.tipo === 'codigo'">
        <CodeBlock v-if="codeLanguage(block.linguagem)" :language="codeLanguage(block.linguagem)!" :code="block.texto ?? ''" />
        <pre v-else><code>{{ block.texto }}</code></pre>
      </template>
    </template>
  </div>
</template>

<style scoped>
.release-content { display: grid; gap: 12px; color: var(--text); line-height: 1.6; overflow-wrap: anywhere; }
.release-content p { margin: 0; }
.release-content ul { display: grid; gap: 10px; margin: 0; padding-left: 20px; }
.release-content li { padding-left: 3px; }
.release-content li::marker { color: var(--accent); }
.release-content :not(pre) > code { padding: 1px 4px; border-radius: 4px; background: var(--neutral); color: var(--accent-dark); font-size: .9em; }
.release-content a { color: var(--accent-dark); text-decoration: underline; text-underline-offset: 2px; }
.release-content a:focus-visible { outline: 2px solid var(--accent-focus); outline-offset: 3px; }
.release-content pre { margin: 0; padding: 14px; overflow-x: auto; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--bg); }
.release-content :deep(.code-block) { margin: 0; }
</style>
