<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import Brand from '../components/Brand.vue';
import LoadCurve from '../components/LoadCurve.vue';
import { sendJson, errorMessage } from '../api';
import { currentUser, type User } from '../auth';

const route = useRoute();
const router = useRouter();
const isSetup = computed(() => route.path === '/configurar');
// Requesting access creates an account that only signs in after an admin approves it.
const isRequest = ref(false);
const login = ref('');
const name = ref('');
const password = ref('');
const error = ref('');
const notice = ref('');
const isSubmitting = ref(false);

const submitLabel = computed(() => {
  if (isSubmitting.value) return 'Aguarde…';
  if (isSetup.value) return 'Criar administrador';
  return isRequest.value ? 'Solicitar acesso' : 'Entrar';
});

function toggleRequest() {
  isRequest.value = !isRequest.value;
  error.value = '';
  notice.value = '';
}

async function submit() {
  error.value = '';
  notice.value = '';
  isSubmitting.value = true;
  try {
    if (isRequest.value) {
      await sendJson('POST', '/api/auth/solicitar', { login: login.value, nome: name.value, senha: password.value });
      isRequest.value = false;
      password.value = '';
      notice.value = 'Solicitação enviada. Você poderá entrar assim que um administrador liberar o acesso.';
      return;
    }
    const token = typeof route.query.token === 'string' ? route.query.token : '';
    const body = isSetup.value
      ? { token, login: login.value, nome: name.value, senha: password.value }
      : { login: login.value, senha: password.value };
    const endpoint = isSetup.value ? '/api/auth/configurar' : '/api/auth/entrar';
    currentUser.value = await sendJson<User>('POST', endpoint, body);
    const redirectPath = typeof route.query.volta === 'string' ? route.query.volta : '/';
    await router.replace(
      redirectPath.startsWith('/') && !redirectPath.startsWith('//') ? redirectPath : '/',
    );
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    isSubmitting.value = false;
  }
}
</script>

<template>
  <div class="min-h-[calc(100vh-108px)] grid items-center justify-items-center md:justify-items-start md:pl-[clamp(0px,9vw,150px)]">
    <div class="fixed inset-0 -z-10">
      <LoadCurve />
    </div>
    <section
      class="w-[min(100%,400px)] px-7 pt-7 pb-[22px] border border-border-strong rounded-2xl shadow-[var(--shadow-high)] bg-[color-mix(in_oklab,var(--card)_86%,transparent)] backdrop-blur-[22px] backdrop-saturate-[170%]"
    >
      <p class="flex items-center gap-2.5 m-0 mb-7 text-base font-semibold tracking-[-0.025em]">
        <Brand />lab-carga
      </p>
      <p class="label-mono flex items-center gap-2 m-0 mb-2.5 text-faint">
        <span
          class="w-1.5 h-1.5 rounded-full bg-accent shadow-[0_0_0_3px_var(--accent-light)]"
          aria-hidden="true"
        ></span>{{ isSetup ? 'Primeiro acesso' : isRequest ? 'Cadastro' : 'Acesso restrito' }}
      </p>
      <h1 class="text-[27px] mb-2">
        {{ isSetup ? 'Crie a conta de ' : isRequest ? 'Solicite acesso ao ' : 'Entre no ' }}<em class="not-italic text-accent">{{
          isSetup ? 'administrador.' : 'laboratório.'
        }}</em>
      </h1>
      <p class="m-0 mb-[22px] text-muted">{{
        isSetup
          ? 'Ela gerencia os usuários e as permissões do laboratório.'
          : isRequest
            ? 'Um administrador revisa o pedido e libera sua conta.'
            : 'Use sua conta local para continuar.'
      }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="notice" class="info-box" role="status">{{ notice }}</p>
      <form class="fields" @submit.prevent="submit">
        <div class="field">
          <label class="title" for="login">Login</label>
          <input id="login" v-model="login" autocomplete="username" required autofocus>
        </div>
        <div v-if="isSetup || isRequest" class="field">
          <label class="title" for="name">Nome</label>
          <input id="name" v-model="name" autocomplete="name" required>
        </div>
        <div class="field">
          <label class="title" for="password">Senha</label>
          <input
            id="password"
            v-model="password"
            type="password"
            :autocomplete="isSetup || isRequest ? 'new-password' : 'current-password'"
            :minlength="isSetup || isRequest ? 8 : undefined"
            required
          >
        </div>
        <button class="btn large w-full mt-1" :disabled="isSubmitting">{{ submitLabel }}</button>
      </form>
      <button
        v-if="!isSetup"
        class="btn secondary w-full mt-2.5"
        type="button"
        @click="toggleRequest"
      >{{ isRequest ? 'Já tenho conta' : 'Solicitar acesso' }}</button>
      <p
        v-if="!isSetup"
        class="mt-[18px] mb-0 pt-3.5 border-t border-border text-faint text-[12.5px]"
      >Primeiro acesso? Use o endereço de configuração exibido no log do servidor.</p>
    </section>
  </div>
</template>
