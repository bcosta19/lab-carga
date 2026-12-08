import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';
import tailwindcss from '@tailwindcss/vite';

const backendUrl = `http://127.0.0.1:${process.env.LAB_PORTA_API || '8090'}`;

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  build: { outDir: 'dist/painel', emptyOutDir: true },
  server: {
    // The report diagnostic imports runtime/k6/LabCargaServiceProvider.php (?raw) from the repository root.
    fs: { allow: ['..'] },
    proxy: {
      '/api': backendUrl,
      '/modelo.zip': backendUrl,
      '^/execucoes/[^/]+/(log|arquivos/|relatorio\\.html)': backendUrl,
    },
  },
});
