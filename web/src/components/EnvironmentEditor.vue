<script setup lang="ts">
import { computed } from 'vue';
import { formatList } from '../format';
import FieldError from './FieldError.vue';
import FieldHelp from './FieldHelp.vue';
import { isCandidateService, usableEnvironment, type EnvironmentParts } from '../environment';
import type { RunFieldErrors } from '../runErrors';
import type { ComposeService, ConfigOptions, Detection } from '../types';

// Full editor of the environment parts ("Personalizar"): every field says what it is,
// how it changes the result and where to read more.
const props = defineProps<{ form: EnvironmentParts; options: ConfigOptions; detection: Detection; errors?: RunFieldErrors }>();

const DOCKER_LIMITS_DOCS = 'https://docs.docker.com/engine/containers/resource_constraints/';

const activeEnv = computed(() => usableEnvironment(props.form.environment, props.detection) || 'padrao');
const candidateServices = computed(() =>
  formatList(props.detection.compose?.servicos).filter(isCandidateService),
);
const dbEngines = computed(() => Object.entries(props.options.motores));
const detectedWorkerCount = computed(() => formatList(props.detection.workers).length);
const composeDescription = computed(() => {
  const composeErr = props.detection.compose?.erro;
  if (composeErr) return `Não foi possível ler: ${composeErr}`;
  return (
    'Os serviços do projeto, como o dev roda. O banco e o Redis do compose são trocados pelas peças abaixo; ' +
    'cada serviço recebe limites e os núcleos do ambiente.'
  );
});

// Reference documentation, by engine.
const dbImageDocs = computed(() => {
  if (props.form.database === 'pgsql') return 'https://hub.docker.com/_/postgres';
  if (props.form.database === 'mariadb') return 'https://hub.docker.com/_/mariadb';
  return 'https://hub.docker.com/_/mysql';
});
const dbMemoryDocs = computed(() =>
  props.form.database === 'pgsql'
    ? 'https://www.postgresql.org/docs/current/runtime-config-resource.html'
    : 'https://dev.mysql.com/doc/refman/8.4/en/innodb-buffer-pool.html',
);
const dbSettingsDocs = computed(() =>
  props.form.database === 'pgsql'
    ? 'https://www.postgresql.org/docs/current/runtime-config.html'
    : 'https://dev.mysql.com/doc/refman/8.4/en/server-system-variables.html',
);

const phpVersionLabel = (x: string) =>
  `PHP ${x}${x === props.detection.php_sugerido ? ' (sugerida)' : ''}`;
const serviceLabel = (s: ComposeService) =>
  s.portas?.length ? `${s.nome} (portas ${s.portas.join(', ')})` : s.nome;
</script>

<template>
  <p class="help">Troque uma peça por vez para comparar. Para resultados próximos do real, use os limites do
    servidor de produção.</p>

  <fieldset>
    <legend>Como a aplicação sobe</legend>
    <FieldError :message="errors?.environment" />
    <div class="options field">
      <label class="option">
        <input v-model="form.environment" type="radio" name="ambiente" value="padrao">
        <div>
          <b>Ambiente padrão do laboratório</b>
          <span>nginx com HTTPS + PHP-FPM de produção. Funciona com qualquer projeto Laravel.</span>
        </div>
      </label>
      <label v-if="detection.dockerfile" class="option">
        <input v-model="form.environment" type="radio" name="ambiente" value="dockerfile">
        <div>
          <b>Dockerfile do projeto</b>
          <span>A imagem do projeto, servindo na porta abaixo.
            Seeder com factories exige as dependências de dev na imagem.</span>
        </div>
      </label>
      <label v-if="detection.compose" class="option">
        <input
          v-model="form.environment"
          type="radio"
          name="ambiente"
          value="compose"
          :disabled="!!detection.compose.erro"
        >
        <div>
          <b>Compose do projeto ({{ detection.compose.arquivo }})</b>
          <span>{{ composeDescription }}</span>
        </div>
      </label>
      <FieldHelp
        impact="o padrão é comparável entre projetos; Dockerfile e compose reproduzem o projeto."
        href="https://docs.docker.com/compose/"
      />
    </div>
    <div v-if="detection.compose && !detection.compose.erro" v-show="activeEnv === 'compose'" id="pecas-compose">
      <div class="detected small mb-2.5">
        <span v-for="s in formatList(detection.compose.servicos)" :key="s.nome">
          {{ s.nome }}<template v-if="s.papel">
            {{ ' ' }}<span class="muted">({{ s.papel }})</span>
          </template>
          <template v-if="s.imagem">
            {{ ' ' }}<span class="muted">· {{ s.imagem }}</span>
          </template>
          <template v-else-if="s.build">
            {{ ' ' }}<span class="muted">· build</span>
          </template>
        </span>
      </div>
      <p
        v-for="(a, i) in formatList(detection.compose.avisos)"
        :key="i"
        class="small text-warn-text"
      >⚠ {{ a }}</p>
      <FieldError :message="errors?.compose" />
      <div class="field-row">
        <div class="field">
          <label class="title" for="compose_entrada">Serviço que recebe as requisições</label>
          <select id="compose_entrada" v-model="form.composeEntry" name="compose_entrada">
            <option v-for="s in candidateServices" :key="s.nome" :value="s.nome">{{ serviceLabel(s) }}</option>
          </select>
          <FieldHelp
            what="O nginx/Caddy, ou a aplicação se ela serve HTTP (Octane, FrankenPHP)."
            href="https://docs.docker.com/compose/how-tos/networking/"
          />
        </div>
        <div class="field">
          <label class="title" for="compose_artisan">Serviço onde roda o artisan</label>
          <select id="compose_artisan" v-model="form.composeArtisan" name="compose_artisan">
            <option v-for="s in candidateServices" :key="s.nome" :value="s.nome">{{ s.nome }}</option>
          </select>
          <FieldHelp
            what="Migrations, seeder e optimize rodam aqui."
            impact="recebe a CPU e a memória do PHP."
            href="https://laravel.com/docs/artisan"
          />
        </div>
      </div>
    </div>
    <div v-show="activeEnv !== 'padrao'" id="porta-proprio" class="field-row">
      <div class="field">
        <label class="title" for="porta_app">Porta da aplicação no container</label>
        <input id="porta_app" v-model="form.port" type="number" name="porta_app">
        <FieldError :message="errors?.port" />
        <FieldHelp
          impact="com a porta errada o teste não começa."
          href="https://docs.docker.com/reference/dockerfile/#expose"
        />
      </div>
      <div class="field">
        <label class="title">&nbsp;</label>
        <label class="option">
          <input v-model="form.https" type="checkbox" name="https" value="1">
          <div>
            <b>A porta usa HTTPS</b>
          </div>
        </label>
        <FieldHelp
          what="Marque se a porta só responde com TLS."
          impact="sem TLS sai um pouco mais otimista."
          href="https://nginx.org/en/docs/http/configuring_https_servers.html"
        />
      </div>
    </div>
  </fieldset>

  <fieldset>
    <legend>Banco de dados</legend>
    <div class="field-row">
      <div class="field">
        <label class="title" for="banco">Motor</label>
        <select id="banco" v-model="form.database" name="banco">
          <option v-for="[k, v] in dbEngines" :key="k" :value="k">{{ v }}</option>
        </select>
        <FieldError :message="errors?.database" />
        <FieldHelp
          impact="a mesma consulta muda de tempo entre motores; use o de produção."
          href="https://laravel.com/docs/database"
        />
      </div>
      <div class="field">
        <label class="title" for="banco_imagem">Versão</label>
        <select id="banco_imagem" v-model="form.dbImage" name="banco_imagem">
          <option
            v-for="o in options.imagens_banco"
            :key="o.imagem"
            :value="o.imagem"
            :hidden="o.motor !== form.database"
          >{{ o.nome }}</option>
          <option value="outra">Outra imagem…</option>
        </select>
        <input
          v-show="form.dbImage === 'outra'"
          id="banco_imagem_outra"
          v-model="form.dbImageCustom"
          type="text"
          name="banco_imagem_outra"
          placeholder="ex.: postgis/postgis:17-3.5"
          class="mt-1.5"
        >
        <FieldError :message="errors?.dbImage" />
        <FieldHelp
          what="Outra imagem: precisa ser compatível com a oficial do motor (ex.: PostGIS, pgvector). Use a versão de produção."
          :href="dbImageDocs"
        />
      </div>
      <div class="field">
        <label class="title" for="cpu_banco">CPUs</label>
        <select id="cpu_banco" v-model="form.cpuDb" name="cpu_banco">
          <option v-for="x in options.cpus" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="pouca CPU enfileira consultas e eleva o p95."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
      <div class="field">
        <label class="title" for="mem_banco">Memória</label>
        <select id="mem_banco" v-model="form.memDb" name="mem_banco">
          <option v-for="x in options.memorias" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          what="O buffer pool (MySQL) ou o shared_buffers (PostgreSQL) é dimensionado por ela."
          impact="pouca memória obriga a ler do disco."
          :href="dbMemoryDocs"
        />
      </div>
    </div>
    <div class="field">
      <label class="title" for="banco_ajustes">Configuração do servidor
        <span class="help font-normal">— uma por linha, <code>chave=valor</code></span></label>
      <textarea
        id="banco_ajustes"
        v-model="form.dbTuning"
        name="banco_ajustes"
        rows="3"
        placeholder="work_mem=8MB&#10;random_page_cost=1.1"
      ></textarea>
      <FieldError :message="errors?.dbTuning" />
      <FieldHelp
        what="Aplicados depois dos padrões do laboratório (buffer pela memória, max_connections=500, pg_stat_statements). Copie os de produção (SHOW ALL / SHOW VARIABLES)."
        :href="dbSettingsDocs"
      />
    </div>
    <div v-show="form.database === 'pgsql'" id="so-pgsql" class="options field">
      <label class="option">
        <input v-model="form.disableJit" type="checkbox" name="sem_jit" value="1">
        <div>
          <b>Desligar o JIT do PostgreSQL</b>
          <span><code>jit = off</code>. Marque só se a produção também estiver assim
            (<code>SHOW jit;</code>).</span>
        </div>
      </label>
      <FieldHelp
        what="O JIT compila consultas caras a cada execução."
        impact="muda o p95 de relatórios e buscas."
        href="https://www.postgresql.org/docs/current/jit.html"
      />
    </div>
  </fieldset>

  <fieldset>
    <legend>PHP</legend>
    <div class="field-row">
      <div v-show="activeEnv === 'padrao'" id="campo-php" class="field">
        <label class="title" for="php">Versão do PHP</label>
        <select id="php" v-model="form.php" name="php">
          <option v-for="x in options.versoes_php" :key="x" :value="x">{{ phpVersionLabel(x) }}</option>
        </select>
        <FieldError :message="errors?.php" />
        <FieldHelp
          impact="versões novas costumam ser mais rápidas; confira a compatibilidade no composer.json."
          href="https://www.php.net/supported-versions.php"
        />
        <select v-model="form.base" name="base" aria-label="Base da imagem PHP" class="mt-1.5">
          <option value="debian">Debian (glibc), recomendado</option>
          <option value="alpine">Alpine (musl), imagem menor</option>
        </select>
        <FieldHelp
          impact="Alpine é menor, mas costuma ser mais lento com muitos processos (musl)."
          href="https://wiki.musl-libc.org/functional-differences-from-glibc.html"
        />
      </div>
      <div class="field">
        <label class="title" for="cpu_app">CPUs</label>
        <select id="cpu_app" v-model="form.cpuApp" name="cpu_app">
          <option v-for="x in options.cpus" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="costuma ser o gargalo principal."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
      <div class="field">
        <label class="title" for="mem_app">Memória</label>
        <select id="mem_app" v-model="form.memApp" name="mem_app">
          <option v-for="x in options.memorias" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="define quantos processos cabem; passar do limite mata o container (OOM)."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
      <div class="field">
        <label class="title" for="fpm">Processos PHP</label>
        <input id="fpm" v-model="form.fpm" type="number" name="fpm" min="0" max="256">
        <FieldError :message="errors?.fpm" />
        <FieldHelp
          what="Requisições PHP atendidas ao mesmo tempo. No ambiente padrão, pm.max_children (0 = memória ÷ 64 MB)."
          impact="poucos geram fila; muitos disputam CPU e memória."
          href="https://www.php.net/manual/en/install.fpm.configuration.php"
        ><template v-if="detection.apache"> Imagem Apache do projeto: <code>MaxRequestWorkers</code>
          (0 = o da imagem, até 150).</template></FieldHelp>
      </div>
    </div>
    <div v-if="detection.apache" v-show="activeEnv !== 'padrao'" id="so-apache" class="options field">
      <label class="option">
        <input v-model="form.disableKeepalive" type="checkbox" name="sem_keepalive" value="1">
        <div>
          <b>Apache sem KeepAlive</b>
          <span>Uma requisição por conexão, como atrás de um proxy reverso (nginx-proxy).</span>
        </div>
      </label>
      <FieldHelp
        impact="com poucos processos, cada conexão ociosa prende um e os demais esperam."
        href="https://httpd.apache.org/docs/2.4/mod/core.html#keepalive"
      />
    </div>
    <div class="field">
      <label class="title" for="php_ini">Ajustes do php.ini
        <span class="help font-normal">— um por linha, <code>chave=valor</code></span></label>
      <textarea
        id="php_ini"
        v-model="form.phpIni"
        name="php_ini"
        rows="2"
        placeholder="memory_limit=512M&#10;opcache.jit=tracing"
      ></textarea>
      <FieldError :message="errors?.phpIni" />
      <FieldHelp
        what="Valem em imagens baseadas na oficial do PHP."
        impact="OPcache e JIT mudam bastante o uso de CPU; use os valores de produção."
        href="https://www.php.net/manual/en/opcache.configuration.php"
      />
    </div>
  </fieldset>

  <fieldset>
    <legend>Servidor web e Redis</legend>
    <div class="field-row">
      <div class="field">
        <label class="title" for="cpu_web">CPUs do servidor web</label>
        <select id="cpu_web" v-model="form.cpuWeb" name="cpu_web">
          <option v-for="x in options.cpus" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          what="nginx do ambiente padrão ou o serviço de entrada do compose."
          impact="raramente é o gargalo."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
      <div class="field">
        <label class="title" for="mem_web">Memória do servidor web</label>
        <select id="mem_web" v-model="form.memWeb" name="mem_web">
          <option v-for="x in options.memorias_pequenas" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="256 MB costumam sobrar para o nginx."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
    </div>
    <div class="options field">
      <label class="option">
        <input v-model="form.redis" type="checkbox" name="redis" value="1">
        <div>
          <b>Subir Redis</b>
          <span>Para cache, sessão ou fila em Redis.</span>
        </div>
      </label>
      <FieldHelp
        impact="desligado, o que usaria Redis passa a usar o banco."
        href="https://redis.io/docs/latest/"
      />
    </div>
    <div class="field-row">
      <div class="field">
        <label class="title" for="redis_imagem">Versão do Redis</label>
        <select id="redis_imagem" v-model="form.redisImage" name="redis_imagem">
          <option v-for="o in options.imagens_redis" :key="o.imagem" :value="o.imagem">{{ o.nome }}</option>
          <option value="outra">Outra imagem…</option>
        </select>
        <input
          v-show="form.redisImage === 'outra'"
          v-model="form.redisImageCustom"
          type="text"
          name="redis_imagem_outra"
          placeholder="ex.: redis:7.2-alpine"
          class="mt-1.5"
        >
        <FieldError :message="errors?.redisImage" />
        <FieldHelp
          what="Redis ou Valkey; use a versão de produção."
          href="https://hub.docker.com/_/redis"
        />
      </div>
      <div class="field">
        <label class="title" for="cpu_redis">CPUs do Redis</label>
        <select id="cpu_redis" v-model="form.cpuRedis" name="cpu_redis">
          <option v-for="x in options.cpus" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="o Redis executa comandos em uma thread: mais de 1 CPU ajuda pouco."
          :href="DOCKER_LIMITS_DOCS"
        />
      </div>
      <div class="field">
        <label class="title" for="mem_redis">Memória do Redis</label>
        <select id="mem_redis" v-model="form.memRedis" name="mem_redis">
          <option v-for="x in options.memorias_pequenas" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldHelp
          impact="memória curta faz o Redis descartar chaves ou recusar escritas."
          href="https://redis.io/docs/latest/develop/reference/eviction/"
        />
      </div>
    </div>
  </fieldset>

  <fieldset>
    <legend>Filas e agendador</legend>
    <div class="options field">
      <label class="option">
        <input v-model="form.worker" type="checkbox" name="worker" value="1">
        <div>
          <b>Rodar os workers da fila</b>
          <span><code>php artisan queue:work</code>, para processar os jobs disparados no teste.
            <template v-if="detectedWorkerCount">Os workers abaixo vieram do <code>compose.yaml</code>
              do projeto.</template> No compose do projeto, valem os workers dele.</span>
        </div>
      </label>
      <FieldHelp
        impact="disputam CPU e banco com as requisições; sem eles a fila só cresce."
        href="https://laravel.com/docs/queues"
      />
      <div class="field m-0 mb-1">
        <label class="title" for="workers">Workers da fila
          <span class="help font-normal">— um por linha:
            <code>filas CPU memória</code></span></label>
        <textarea
          id="workers"
          v-model="form.workers"
          name="workers"
          rows="3"
          placeholder="default 0.5 512m"
        ></textarea>
        <FieldError :message="errors?.workers" />
        <FieldHelp
          what="Ex.: pdfs 0.5 512m ou emails-acesso,emails-notificacoes 0.25 256m."
          impact="mais workers esvaziam a fila, mas tiram CPU e conexões da aplicação."
          href="https://laravel.com/docs/queues#running-the-queue-worker"
        />
      </div>
      <label class="option">
        <input v-model="form.scheduler" type="checkbox" name="agendador" value="1">
        <div>
          <b>Rodar o agendador</b>
          <span><code>php artisan schedule:work</code>, como o cron de produção.</span>
        </div>
      </label>
      <FieldHelp
        impact="tarefas pesadas no meio da rodada aumentam o tempo de resposta."
        href="https://laravel.com/docs/scheduling"
      />
    </div>
  </fieldset></template>
