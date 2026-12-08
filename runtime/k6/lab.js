// Biblioteca do lab-carga para cenários k6 de aplicações Laravel.
//
// Copie este arquivo para a pasta lab-carga/ do projeto e importe com:
//   import { entrar, abrir, enviar, pausa } from './lab.js';
//
// Usuários simultâneos e duração vêm do painel: o cenário só descreve o que UM
// usuário faz. As etiquetas (nome) agrupam as requisições no relatório.

import http from 'k6/http';
import { check, sleep } from 'k6';

// No laboratório aponta para a aplicação; localmente, use -e BASE_URL=http://localhost:8000.
export const BASE = (__ENV.BASE_URL || 'http://localhost:8000').replace(/\/$/, '');

// Última página aberta: de onde sai o token CSRF do próximo envio.
let ultima = null;

function url(caminho) {
    return caminho.startsWith('http') ? caminho : BASE + caminho;
}

// Sem nome, a etiqueta é o caminho sem a query; o painel ainda troca ids por {id}.
function nomeDe(metodo, caminho, nome) {
    return nome || `${metodo} ${caminho.split('?')[0]}`;
}

// Token CSRF de um formulário (_token) ou da meta tag csrf-token.
export function csrf(res) {
    const corpo = (res && res.body) || '';
    const m = /name="_token"[^>]*value="([^"]+)"/.exec(corpo) || /<meta name="csrf-token" content="([^"]+)"/.exec(corpo);
    return m ? m[1] : null;
}

// GET de uma página; confere se respondeu sem erro. Ex.: abrir('/processos?page=2', 'GET /processos')
export function abrir(caminho, nome) {
    const n = nomeDe('GET', caminho, nome);
    const res = http.get(url(caminho), { tags: { name: n } });
    check(res, { [`${n} sem erro`]: (r) => r.status >= 200 && r.status < 400 });
    if (res.status === 200) ultima = res;
    return res;
}

// POST de formulário com o _token da última página aberta (ou de "pagina").
// Ex.: enviar('/processos', { titulo: 'Teste' }, { nome: 'POST /processos' })
export function enviar(caminho, campos, { nome, pagina, metodo = 'POST' } = {}) {
    const n = nomeDe(metodo, caminho, nome);
    const corpo = Object.assign({ _token: csrf(pagina || ultima) }, campos);
    if (metodo !== 'POST') corpo._method = metodo;
    const res = http.post(url(caminho), corpo, { tags: { name: n } });
    check(res, { [`${n} sem erro`]: (r) => r.status >= 200 && r.status < 400 && r.status !== 419 });
    if (res.status === 200) ultima = res;
    return res;
}

// Requisição JSON (APIs e chamadas AJAX), com o X-CSRF-TOKEN da última página.
export function json(metodo, caminho, dados, nome) {
    const n = nomeDe(metodo, caminho, nome);
    const res = http.request(metodo, url(caminho), dados === undefined ? null : JSON.stringify(dados), {
        headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-CSRF-TOKEN': csrf(ultima) || '' },
        tags: { name: n },
    });
    check(res, { [`${n} sem erro`]: (r) => r.status >= 200 && r.status < 400 });
    return res;
}

// Login no formulário padrão do Laravel (Breeze, Jetstream, Fortify ou próprio).
// campo: nome do input de login ('email', 'cpf', 'matricula'...).
export function entrar(login, senha, { caminho = '/login', campo = 'email' } = {}) {
    http.cookieJar().clear(BASE);
    const pagina = http.get(url(caminho), { tags: { name: `GET ${caminho}` } });
    const res = http.post(url(caminho), { _token: csrf(pagina), [campo]: login, password: senha }, { tags: { name: `POST ${caminho}` } });
    // O k6 segue o redirect: se voltou para o login, a senha ou o campo estão errados.
    const ok = check(res, { 'login entrou': (r) => r.status === 200 && !r.url.split('?')[0].endsWith(caminho) });
    if (ok) ultima = res;
    return ok;
}

export function sair(caminho = '/logout') {
    return enviar(caminho, {}, { nome: `POST ${caminho}` });
}

// Pausa de leitura entre ações, como um usuário real (segundos).
export function pausa(min = 1, max = 3) {
    sleep(min + Math.random() * (max - min));
}

// Número do usuário virtual (1, 2, 3...): útil para cada VU usar um login diferente.
export { default as execucao } from 'k6/execution';
