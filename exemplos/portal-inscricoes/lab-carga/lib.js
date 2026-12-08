import http from 'k6/http';
import { check } from 'k6';

export const BASE = __ENV.BASE_URL || 'https://app:8443';
export const SENHA = __ENV.SENHA || 'Carga@12345';
export const THINK = parseFloat(__ENV.THINK || '1');

export function cpf(i) {
    const b = String(100000000 + i);
    return `${b.slice(0, 3)}.${b.slice(3, 6)}.${b.slice(6, 9)}-00`;
}

export function csrf(res) {
    const body = (res && res.body) || '';
    const m = /name="_token" value="([^"]+)"/.exec(body) || /<meta name="csrf-token" content="([^"]+)"/.exec(body);
    return m ? m[1] : '';
}

export function location(res) {
    return (res && res.headers && (res.headers.Location || res.headers.location)) || '';
}

export function get(path, name) {
    return http.get(`${BASE}${path}`, { tags: { name }, redirects: 0 });
}

export function post(path, body, name) {
    return http.post(`${BASE}${path}`, body, { tags: { name }, redirects: 0 });
}

export function is200(res, label) {
    return check(res, { [`${label} 200`]: (r) => r.status === 200 });
}

export function login(i) {
    const page = get('/login', 'GET /login');
    if (!is200(page, 'GET /login')) return false;
    const res = post('/login', { _token: csrf(page), cpf: cpf(i), password: SENHA }, 'POST /login');
    return check(res, { 'POST /login -> 302': (r) => r.status === 302 });
}

export function logout(token) {
    const res = post('/logout', { _token: token }, 'POST /logout');
    return check(res, { 'POST /logout -> 302': (r) => r.status === 302 });
}

export function buildOptions(scenario, endpoints) {
    const thresholds = { http_req_failed: ['rate<0.01'] };
    for (const ep of endpoints) {
        thresholds[`http_req_duration{name:${ep}}`] = ['p(95)<2000'];
    }
    return {
        insecureSkipTLSVerify: true,
        scenarios: {
            [scenario]: {
                executor: 'constant-vus',
                vus: parseInt(__ENV.VUS || '10', 10),
                duration: __ENV.DURATION || '1m',
            },
        },
        thresholds,
    };
}
