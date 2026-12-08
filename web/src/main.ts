import { createApp } from 'vue';
import { createRouter, createWebHistory } from 'vue-router';
import App from './App.vue';
import { setPageTitle } from './title';
import { fetchSession, currentUser } from './auth';
import '@fontsource-variable/geist/wght.css';
import '@fontsource-variable/geist-mono/wght.css';
import './styles/report.css';
import './styles/panel.css';

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/entrar', component: () => import('./pages/Login.vue'), meta: { title: 'Entrar', isPublic: true } },
    {
      path: '/configurar',
      component: () => import('./pages/Login.vue'),
      meta: { title: 'Primeiro acesso', isPublic: true },
    },
    { path: '/conta', component: () => import('./pages/Account.vue'), meta: { title: 'Minha conta' } },
    { path: '/relatos', component: () => import('./pages/Reports.vue'), meta: { title: 'Relatos' } },
    { path: '/servidor', component: () => import('./pages/Server.vue'), meta: { title: 'Servidor', isOperator: true } },
    { path: '/usuarios', component: () => import('./pages/Users.vue'), meta: { title: 'Usuários', isAdmin: true } },
    { path: '/', component: () => import('./pages/Home.vue'), meta: { title: 'Testes' } },
    { path: '/monitor', component: () => import('./pages/Monitor.vue'), meta: { title: 'Monitor ao vivo' } },
    { path: '/novo', component: () => import('./pages/NewRun.vue'), meta: { title: 'Novo teste' } },
    {
      path: '/envios/:id/configurar',
      component: () => import('./pages/Configure.vue'),
      props: true,
      meta: { title: 'Configurar' },
    },
    {
      path: '/execucoes/:id',
      component: () => import('./pages/RunDetail.vue'),
      props: true,
      meta: { title: 'Teste' },
    },
    { path: '/comparar', component: () => import('./pages/Compare.vue'), meta: { title: 'Comparação' } },
    { path: '/ajuda', component: () => import('./pages/Help.vue'), meta: { title: 'Como testar um projeto' } },
    { path: '/metricas', component: () => import('./pages/Metrics.vue'), meta: { title: 'Entenda as métricas' } },
    { path: '/novidades', component: () => import('./pages/Changelog.vue'), meta: { title: 'Novidades' } },
    { path: '/projetos', component: () => import('./pages/Projects.vue'), meta: { title: 'Projetos' } },
    {
      path: '/projetos/:id',
      component: () => import('./pages/ProjectDetail.vue'),
      props: true,
      meta: { title: 'Projeto' },
    },
    {
      path: '/:pathMatch(.*)*',
      component: () => import('./pages/NotFound.vue'),
      meta: { title: 'Página não encontrada' },
    },
  ],
  scrollBehavior: (to, _from, savedPosition) =>
    savedPosition ?? (to.hash ? { el: to.hash, top: 72 } : { top: 0 }),
});

router.beforeEach(async (to) => {
  if (to.meta.isPublic) return true;
  try {
    await fetchSession();
  } catch {
    return true;
  }
  if (!currentUser.value) return { path: '/entrar', query: { volta: to.fullPath } };
  if (to.meta.isAdmin && currentUser.value.papel !== 'admin') return '/';
  if (to.meta.isOperator && currentUser.value.papel !== 'admin' && !currentUser.value.mantenedor) return '/';
  return true;
});

window.addEventListener('lab-session-expired', () => {
  currentUser.value = null;
  const current = router.currentRoute.value;
  if (!current.meta.isPublic) void router.replace({ path: '/entrar', query: { volta: current.fullPath } });
});

router.afterEach((to) => setPageTitle(String(to.meta.title ?? '')));

createApp(App).use(router).mount('#app');
