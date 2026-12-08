import { createApp } from 'vue';
import StandaloneReport from './StandaloneReport.vue';
import './styles/report.css';
import type { Run, Report } from './types';

const data = JSON.parse(document.getElementById('dados-relatorio')!.textContent!) as {
  execucao: Run;
  relatorio: Report;
};
createApp(StandaloneReport, { run: data.execucao, report: data.relatorio }).mount('#relatorio');
