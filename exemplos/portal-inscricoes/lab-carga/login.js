// Cenário de exemplo: participante autentica, consulta o painel e encerra a sessão.
import { sleep } from 'k6';
import exec from 'k6/execution';
import { buildOptions, csrf, get, is200, login, logout, THINK } from './lib.js';

const USERS = parseInt(__ENV.USERS || '30000', 10);
const ENDPOINTS = ['GET /login', 'POST /login', 'GET /painel', 'POST /logout'];

export const options = buildOptions('login', ENDPOINTS);

export default function () {
    const i = (exec.scenario.iterationInTest % USERS) + 1;
    if (!login(i)) return;
    const painel = get('/painel', 'GET /painel');
    if (!is200(painel, 'GET /painel')) return;
    sleep(THINK);
    logout(csrf(painel));
}
