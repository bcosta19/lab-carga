<script setup lang="ts">
import NotificationBell from './components/NotificationBell.vue';
import DemoBar from './components/DemoBar.vue';
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRoute, useRouter, type RouteLocationNormalizedLoaded } from 'vue-router';
import { activeShortcuts, shortcutsOpen, handleShortcutKeydown, useShortcuts } from './shortcuts';
import { sendJson, errorMessage, fetchJson } from './api';
import { currentUser } from './auth';
import Brand from './components/Brand.vue';
import { useResizeObserver } from '@vueuse/core';

const route = useRoute();
const router = useRouter();
const isPublic = computed(() => !!route.meta.isPublic);
const sessionError = ref('');
const demoSwitching = ref(false);

async function logout() {
  try {
    await sendJson('POST', '/api/auth/sair');
    currentUser.value = null;
    await router.push('/entrar');
  } catch (err) {
    sessionError.value = errorMessage(err);
  }
}

const activeSection = computed(() => {
  const path = route.path;
  if (
    path === '/' ||
    path.startsWith('/execucoes') ||
    path.startsWith('/comparar') ||
    path.startsWith('/envios')
  ) {
    return 'runs';
  }
  if (path.startsWith('/projetos')) return 'projects';
  return '';
});

const themes = [
  { id: 'default', label: 'Escuro', light: false },
  { id: 'nord', label: 'Nord', light: false },
  { id: 'dracula', label: 'Dracula', light: false },
  { id: 'gruvbox', label: 'Gruvbox', light: false },
  { id: 'tokyo-night', label: 'Tokyo Night', light: false },
  { id: 'catppuccin-mocha', label: 'Catppuccin Mocha', light: false },
  { id: 'solarized-dark', label: 'Solarized Dark', light: false },
  { id: 'one-dark', label: 'One Dark', light: false },
  { id: 'github-dark', label: 'GitHub Dark', light: false },
  { id: 'rose-pine', label: 'Rosé Pine', light: false },
  { id: 'kanagawa', label: 'Kanagawa', light: false },
  { id: 'monokai-pro', label: 'Monokai Pro', light: false },
  { id: 'synthwave-84', label: "Synthwave '84", light: false },
  { id: 'claro', label: 'Claro', light: true },
  { id: 'solarized-light', label: 'Solarized Light', light: true },
  { id: 'gruvbox-light', label: 'Gruvbox Light', light: true },
  { id: 'catppuccin-latte', label: 'Catppuccin Latte', light: true },
  { id: 'github-light', label: 'GitHub Light', light: true },
  { id: 'rose-pine-dawn', label: 'Rosé Pine Dawn', light: true },
  { id: 'one-light', label: 'One Light', light: true },
];

const themeGroups = [
  { label: 'Escuros', items: themes.filter((t) => !t.light) },
  { label: 'Claros', items: themes.filter((t) => t.light) },
];

const savedTheme = localStorage.getItem('lab-tema');
const initialTheme = matchMedia('(prefers-color-scheme: light)').matches ? 'claro' : 'default';
const theme = ref(themes.some((t) => t.id === savedTheme) ? savedTheme! : initialTheme);

watch(
  theme,
  (val) => {
    document.documentElement.dataset.tema = val;
    localStorage.setItem('lab-tema', val);
  },
  { immediate: true },
);

function nextTheme() {
  const index = themes.findIndex((t) => t.id === theme.value);
  theme.value = themes[(index + 1) % themes.length]!.id;
}

function routeKey(r: RouteLocationNormalizedLoaded) {
  if (r.path === '/' || r.path === '/metricas') return r.path;
  const queryStr = Object.keys(r.query).length
    ? '?' + new URLSearchParams(r.query as Record<string, string>).toString()
    : '';
  return r.path + queryStr;
}

function closeMenu(event: MouseEvent) {
  (event.currentTarget as HTMLElement).parentElement?.removeAttribute('open');
}

const clock = ref(new Date());
let clockInterval: ReturnType<typeof setInterval>;
let healthInterval: ReturnType<typeof setInterval>;
let bannerTimeout: ReturnType<typeof setTimeout> | undefined;

const loadedVersion = ref('');
const seenVersion = ref(localStorage.getItem('lab-versao-vista') ?? '');
const isDraining = ref(false);
const updatedVersion = ref(sessionStorage.getItem('lab-versao-atualizada') ?? '');
sessionStorage.removeItem('lab-versao-atualizada');

const hasNewVersion = computed(() => !!loadedVersion.value && loadedVersion.value !== seenVersion.value);

watch(
  [() => route.path, loadedVersion],
  ([path, version]) => {
    if (path === '/novidades' && version) {
      localStorage.setItem('lab-versao-vista', version);
      seenVersion.value = version;
    }
  },
  { immediate: true },
);

async function checkHealth() {
  try {
    const health = await fetchJson<{ versao: string; drenando: boolean }>('/api/saude');
    if (loadedVersion.value && health.versao !== loadedVersion.value) {
      sessionStorage.setItem('lab-versao-atualizada', health.versao);
      window.location.reload();
      return;
    }
    loadedVersion.value = health.versao;
    isDraining.value = health.drenando;
  } catch {
    // Next poll will retry during server restart.
  }
}

onMounted(() => {
  clockInterval = setInterval(() => {
    clock.value = new Date();
  }, 1000);
  void checkHealth();
  healthInterval = setInterval(checkHealth, 10000);
  if (updatedVersion.value) {
    bannerTimeout = setTimeout(() => {
      updatedVersion.value = '';
    }, 5000);
  }
  window.addEventListener('keydown', handleShortcutKeydown);
});

onUnmounted(() => {
  clearInterval(clockInterval);
  clearInterval(healthInterval);
  if (bannerTimeout) clearTimeout(bannerTimeout);
  window.removeEventListener('keydown', handleShortcutKeydown);
});

useShortcuts([
  { key: '1', description: 'Testes', action: () => router.push('/') },
  { key: '2', description: 'Projetos', action: () => router.push('/projetos') },
  { key: '3', description: 'Entenda as métricas', action: () => router.push('/metricas') },
  { key: '4', description: 'Como testar um projeto', action: () => router.push('/ajuda') },
  { key: '5', description: 'Novidades', action: () => router.push('/novidades') },
  { key: 'm', description: 'Monitor ao vivo', action: () => router.push('/monitor') },
  { key: 't', description: 'Trocar tema', action: nextTheme },
]);

// Sticky elements below the header (demo bar + topbar) offset themselves by its real height.
const headerEl = ref<HTMLElement | null>(null);
useResizeObserver(headerEl, ([entry]) => {
  if (entry) document.documentElement.style.setProperty('--header-h', `${entry.target.getBoundingClientRect().height}px`);
});
</script>

<template>
  <div ref="headerEl" class="app-header">
  <DemoBar @switching="demoSwitching = $event" />
  <header v-if="!isPublic" class="topbar" :inert="demoSwitching">
    <div class="topbar-inner">
      <RouterLink class="brand" to="/"><Brand />lab-carga</RouterLink>
      <nav aria-label="Navegação principal">
        <RouterLink
          to="/"
          :class="{ 'active-section': activeSection === 'runs' }"
        ><span class="key-hint">1</span>Testes</RouterLink>
        <RouterLink to="/monitor"><span class="key-hint">m</span>Monitor</RouterLink>
        <RouterLink
          to="/projetos"
          :class="{ 'active-section': activeSection === 'projects' }"
        ><span class="key-hint">2</span>Projetos</RouterLink>
        <RouterLink to="/metricas"><span class="key-hint">3</span>Métricas</RouterLink>
        <RouterLink to="/ajuda"><span class="key-hint">4</span>Ajuda</RouterLink>
      </nav>
      <details class="dropdown-menu mobile-menu">
        <summary>Menu</summary>
        <div class="dropdown-list" @click="closeMenu">
          <RouterLink to="/"><span class="key-hint">1</span>Testes</RouterLink>
          <RouterLink to="/monitor"><span class="key-hint">m</span>Monitor</RouterLink>
          <RouterLink to="/projetos"><span class="key-hint">2</span>Projetos</RouterLink>
          <RouterLink to="/metricas"><span class="key-hint">3</span>Métricas</RouterLink>
          <RouterLink to="/ajuda"><span class="key-hint">4</span>Ajuda</RouterLink>
        </div>
      </details>
      <div class="topbar-controls">
        <label class="theme-picker">
          <span>tema</span>
          <select v-model="theme" aria-label="Tema">
            <optgroup v-for="group in themeGroups" :key="group.label" :label="group.label">
              <option v-for="item in group.items" :key="item.id" :value="item.id">{{ item.label }}</option>
            </optgroup>
          </select>
        </label>
        <time>{{ clock.toLocaleTimeString('pt-BR') }}</time>
        <button
          type="button"
          class="shortcuts-btn"
          aria-label="Ajuda de atalhos"
          @click="shortcutsOpen = true"
        >?</button>
        <NotificationBell v-if="currentUser" />
        <details v-if="currentUser" class="dropdown-menu user-menu">
          <summary :title="currentUser.nome"><span class="user-name">{{ currentUser.nome }}</span> <span v-if="hasNewVersion" class="news-badge">novo</span></summary>
          <div class="dropdown-list" @click="closeMenu">
            <RouterLink to="/novidades"><span class="key-hint">5</span>Novidades
              <span v-if="hasNewVersion" class="news-badge">novo</span></RouterLink>
            <RouterLink to="/conta">Minha conta</RouterLink>
            <RouterLink to="/relatos">Relatos e sugestões</RouterLink>
            <RouterLink v-if="currentUser.papel === 'admin'" to="/usuarios">Usuários</RouterLink>
            <RouterLink v-if="currentUser.papel === 'admin' || currentUser.mantenedor" to="/servidor">Servidor</RouterLink>
            <button type="button" @click="logout">Sair</button>
          </div>
        </details>
      </div>
      <RouterLink class="btn primary action" to="/novo">Novo teste</RouterLink>
    </div>
  </header>
  </div>
  <div
    v-if="!isPublic && isDraining"
    class="system-banner system-banner--draining"
    role="status"
  >Atualização aguardando o teste atual terminar.</div>
  <div
    v-if="!isPublic && updatedVersion"
    class="system-banner system-banner--updated"
    role="status"
  >Atualizado para {{ updatedVersion }}.</div>
  <div v-if="sessionError" class="error" role="alert">{{ sessionError }}</div>
  <main>
    <p v-if="demoSwitching" class="loading" role="status">Trocando de perfil da demonstração…</p>
    <RouterView v-else v-slot="{ Component, route: currentRoute }">
      <Transition name="route" mode="out-in">
        <component :is="Component" :key="routeKey(currentRoute)" />
      </Transition>
    </RouterView>
  </main>
  <div v-if="shortcutsOpen && !isPublic" class="shortcuts-backdrop" @click.self="shortcutsOpen = false">
    <section class="shortcuts-dialog" role="dialog" aria-modal="true" aria-labelledby="shortcuts-title">
      <header>
        <h2 id="shortcuts-title">Atalhos de teclado</h2>
        <button type="button" @click="shortcutsOpen = false">×</button>
      </header>
      <dl>
        <template v-for="(shortcut, index) in activeShortcuts" :key="index">
          <dt><kbd>{{ shortcut.key }}</kbd></dt>
          <dd>{{ shortcut.description }}</dd>
        </template>
        <dt><kbd>?</kbd></dt>
        <dd>Mostrar atalhos</dd>
        <dt><kbd>esc</kbd></dt>
        <dd>Fechar ajuda</dd>
      </dl>
    </section>
  </div>
</template>

<style scoped>
.app-header { position: sticky; top: 0; z-index: 20; }
</style>
