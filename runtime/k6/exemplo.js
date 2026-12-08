// Cenário de exemplo do lab-carga. Coloque os cenários (.js) na pasta lab-carga/
// do projeto, junto com o lab.js. Cada arquivo vira um cenário no painel.
//
// O cenário descreve o que UM usuário faz. Quantos usuários simultâneos e por
// quanto tempo é escolhido no painel. Para testar na sua máquina:
//   k6 run -e BASE_URL=http://localhost:8000 --vus 2 --duration 30s lab-carga/exemplo.js

import { entrar, abrir, enviar, sair, pausa, execucao } from './lab.js';

// Usuários criados pelo seeder escolhido no painel (ex.: LabCargaSeeder).
// Cada usuário virtual entra com uma conta diferente: usuario1@..., usuario2@...
const SENHA = __ENV.SENHA || 'password';

export default function () {
    const n = execucao.vu.idInTest;
    if (!entrar(`usuario${n}@carga.local`, SENHA)) {
        pausa(5, 5);
        return;
    }
    pausa();

    abrir('/dashboard');
    pausa();

    // Uma etiqueta (2º argumento) junta URLs diferentes da mesma tela no relatório.
    abrir(`/processos?page=${1 + Math.floor(Math.random() * 5)}`, 'GET /processos');
    pausa();

    enviar('/processos', { titulo: `Processo de carga ${Date.now()}`, descricao: 'Criado pelo teste de carga' });
    pausa();

    sair();
    pausa(2, 5);
}
