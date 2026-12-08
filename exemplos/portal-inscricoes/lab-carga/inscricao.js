// Cenário de exemplo: participante envia inscrição com anexo PDF e conclui o fluxo.
import { check, sleep } from 'k6';
import exec from 'k6/execution';
import http from 'k6/http';
import { Rate } from 'k6/metrics';
import { buildOptions, csrf, get, is200, location, login, logout, post, THINK } from './lib.js';

const ENDPOINTS = [
    'GET /login', 'POST /login', 'GET /inscricoes', 'GET /inscricoes/nova',
    'POST /inscricoes', 'GET /inscricoes/sucesso', 'POST /logout',
];
const POOL_START = Math.floor(parseInt(__ENV.USERS || '30000', 10) / 2) + 1;
const CICLO = __ENV.CICLO_ID || '1';
const PDF = open('./fixtures/documento.pdf', 'b');

const fluxoOk = new Rate('fluxo_ok');
export const options = buildOptions('inscricao', ENDPOINTS);

function fluxo(i) {
    if (!login(i)) return false;
    if (!is200(get('/inscricoes', 'GET /inscricoes'), 'GET /inscricoes')) return false;

    const form = get(`/inscricoes/nova?ciclo_id=${CICLO}`, 'GET /inscricoes/nova');
    if (!is200(form, 'GET /inscricoes/nova')) return false;

    const token = csrf(form);
    const store = post('/inscricoes', {
        _token: token,
        ciclo_id: CICLO,
        aceite_termos: '1',
        'documentos[comprovante]': http.file(PDF, 'comprovante.pdf', 'application/pdf'),
    }, 'POST /inscricoes');

    if (!check(store, { 'POST /inscricoes -> sucesso': (r) => r.status === 302 && location(r).includes('/inscricoes/sucesso') })) {
        return false;
    }

    const sucesso = get(location(store), 'GET /inscricoes/sucesso');
    if (!is200(sucesso, 'GET /inscricoes/sucesso')) return false;

    return logout(csrf(sucesso) || token);
}

export default function () {
    const i = POOL_START + exec.scenario.iterationInTest;
    fluxoOk.add(fluxo(i));
    sleep(THINK);
}
