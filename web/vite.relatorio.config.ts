import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  define: { 'process.env.NODE_ENV': JSON.stringify('production') },
  build: {
    outDir: 'dist/relatorio',
    emptyOutDir: true,
    lib: {
      entry: 'src/standalone-report.ts',
      formats: ['iife'],
      name: 'relatorioLabCarga',
      fileName: () => 'relatorio.js',
      cssFileName: 'relatorio',
    },
  },
});
