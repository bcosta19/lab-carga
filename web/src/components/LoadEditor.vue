<script setup lang="ts">
import { computed } from 'vue';
import FieldError from './FieldError.vue';
import Tooltip from './Tooltip.vue';
import type { RunFieldErrors } from '../runErrors';
import {
  PROFILES,
  SITUATIONS,
  SOAK_DURATIONS,
  USER_PRESETS,
  ARRIVAL_PRESETS,
  estimate,
  formatMinutes,
  isArrivals,
  isCombined,
  isShortDiagnostic,
  isSingleLevel,
  levelPresets,
  levelUnit,
  parseLevels,
  shortDiagnosticParams,
  splitByWeight,
  type LoadForm,
  type LoadProfile,
} from '../load';

// "Quanta carga" section: profile, situation (pessoas por minuto), weights, levels,
// duration and ramp-up, with the time estimate.
const props = defineProps<{
  form: LoadForm;
  scenarios: string[]; // selected scenarios
  durations: string[];
  ramps: number[];
  errors?: RunFieldErrors;
}>();

const arrivals = computed(() => isArrivals(props.form.profile));
const levels = computed(() => parseLevels(props.form.levels));
const levelNumbers = computed(() => levels.value.map((x) => parseInt(x, 10)).filter(Number.isFinite));
const unit = computed(() => levelUnit(props.form.profile));
const presets = computed(() => levelPresets(props.form.profile, props.form.situation));
const roundEstimate = computed(() =>
  estimate(props.form.profile, props.scenarios.length, levels.value.length, props.form.duration, props.form.ramp),
);
const estimateText = computed(() => {
  const est = roundEstimate.value;
  if (!est) return 'Escolha ao menos um cenário e um nível de carga.';
  return (
    `${est.rounds} rodada(s). Tempo estimado: cerca de ${formatMinutes(est.minutes)} ` +
    '(o primeiro teste de um projeto demora mais por causa do build).'
  );
});

const profileLevelsError = computed(() => {
  const n = levels.value.length;
  if (isSingleLevel(props.form.profile, props.form.situation) && n > 1) {
    return arrivals.value
      ? 'Uma hora seguida usa um único nível de pessoas por minuto.'
      : 'A resistência usa um único nível de usuários.';
  }
  const lowest = Math.min(...levelNumbers.value);
  if (isCombined(props.form.profile) && n && lowest < props.scenarios.length) {
    return `Cada nível precisa de ao menos ${props.scenarios.length} ${unit.value} (um por cenário).`;
  }
  return '';
});

const splitPreview = computed(() => {
  const top = Math.max(...levelNumbers.value);
  if (!Number.isFinite(top) || top < props.scenarios.length) return '';
  const split = splitByWeight(top, props.scenarios.map((c) => props.form.weights[c] ?? 1));
  return `Com ${top} ${unit.value}: ` + props.scenarios.map((c, i) => `${c} ${split[i]}`).join(', ') + '.';
});

const rampLabel = (x: number) => (x === 0 ? 'Todos ao mesmo tempo' : `Em ${x} s`);

function keepOneLevel() {
  const l = levels.value;
  if (l.length > 1) props.form.levels = l[l.length - 1]!;
}

// Levels change unit between users and people per minute: start from a preset of the new unit.
function selectProfile(profile: LoadProfile) {
  const f = props.form;
  const previous = f.profile;
  f.profile = profile;
  if (isArrivals(f.profile) !== isArrivals(previous)) {
    f.levels = (isArrivals(f.profile) ? ARRIVAL_PRESETS[0]! : USER_PRESETS[0]!).levels;
  }
  if (f.profile === 'resistencia') {
    keepOneLevel();
    if (!SOAK_DURATIONS.includes(f.duration)) f.duration = '30m';
  }
  if (isArrivals(f.profile)) changeSituation();
}

function changeSituation() {
  const f = props.form;
  if (f.situation === 'hora') {
    keepOneLevel();
    f.duration = '60m';
  }
  if (f.situation === 'sobrecarga' && f.duration === '30s') f.duration = '1m';
}

const isShortActive = computed(() =>
  isShortDiagnostic(props.form, props.scenarios.length, props.durations, props.ramps),
);

function applyShortDiagnostic() {
  Object.assign(
    props.form,
    shortDiagnosticParams(props.scenarios.length, props.durations, props.ramps),
  );
}
</script>

<template>
  <fieldset>
    <legend>Quanta carga</legend>
    <div class="flex flex-wrap items-center justify-between gap-2.5 p-3 mb-3.5 rounded-[var(--radius-sm)] border border-border bg-bg/50">
      <div class="min-w-0 flex-1">
        <b class="text-[13.5px]">Bateria curta (diagnóstico rápido)</b>
        <p class="help m-0">1 rodada de 30 s com todos os cenários juntos, para achar queries lentas, N+1 e
          erros.</p>
      </div>
      <button
        type="button"
        class="btn small"
        :class="isShortActive ? '' : 'secondary'"
        :aria-pressed="isShortActive"
        @click="applyShortDiagnostic"
      >{{ isShortActive ? '✓ Bateria curta ativa' : 'Usar bateria curta' }}</button>
    </div>
    <div class="field">
      <label class="title">Perfil de carga <Tooltip metric="perfil" /></label>
      <FieldError :message="errors?.profile" />
      <div class="options sm:grid-cols-2" role="radiogroup" aria-label="Perfil de carga">
        <label v-for="x in PROFILES" :key="x.id" class="option">
          <input :checked="form.profile === x.id" type="radio" name="perfil" :value="x.id" @change="selectProfile(x.id)">
          <div>
            <b>{{ x.name }}</b>
            <span>{{ x.what }} {{ x.when }}</span>
          </div>
        </label>
      </div>
    </div>
    <div v-if="arrivals" id="situacao" class="field">
      <label class="title">Situação <Tooltip metric="situacao" /></label>
      <FieldError :message="errors?.situation" />
      <div class="options sm:grid-cols-2" role="radiogroup" aria-label="Situação">
        <label v-for="x in SITUATIONS" :key="x.id" class="option">
          <input v-model="form.situation" type="radio" name="situacao" :value="x.id" @change="changeSituation">
          <div>
            <b>{{ x.name }}</b>
            <span>{{ x.what }} {{ x.when }}</span>
          </div>
        </label>
      </div>
    </div>
    <div v-if="isCombined(form.profile) && scenarios.length > 1" id="pesos" class="field">
      <label class="title">Peso de cada cenário</label>
      <FieldError :message="errors?.weights" />
      <div class="flex flex-wrap gap-3">
        <label v-for="c in scenarios" :key="c" class="flex items-center gap-2 text-[13px]">
          <code>{{ c }}</code>
          <input
            v-model.number="form.weights[c]"
            type="number"
            min="1"
            max="100"
            placeholder="1"
            class="!w-20"
            :name="`peso_${c}`"
          >
        </label>
      </div>
      <div class="help">Proporção de {{ arrivals ? 'pessoas' : 'usuários' }} em cada fluxo (ex.: 8 para quem
        navega, 1 para quem compra). {{ splitPreview }}</div>
    </div>
    <div class="field-row">
      <div class="field">
        <label v-if="arrivals" class="title" for="niveis">Pessoas chegando por minuto <Tooltip metric="pessoas_min" /></label>
        <label v-else class="title" for="niveis">Usuários simultâneos <Tooltip metric="usuarios" /></label>
        <input id="niveis" v-model="form.levels" type="text" name="niveis" required>
        <FieldError :message="errors?.levels" />
        <p v-if="!errors?.levels && profileLevelsError" class="text-warn-text text-[13px] my-1">{{ profileLevelsError }}</p>
        <div class="chips">
          <button v-for="x in presets" :key="x.levels" type="button" @click="form.levels = x.levels">{{ x.label }}</button>
        </div>
        <div class="help">
          <template v-if="arrivals">Cada número é uma rodada. Para estimar: pessoas na pior hora ÷ 60.
            Vá do normal até acima do pior momento.</template>
          <template v-else-if="form.profile === 'resistencia'">Use a carga normal de produção, não o
            pico.</template>
          <template v-else-if="form.profile === 'misto'">Cada número é uma rodada, com as pessoas divididas
            entre os cenários.</template>
          <template v-else>Cada número é uma rodada com essas pessoas ao mesmo tempo. Comece leve.</template>
        </div>
      </div>
      <div class="field">
        <label class="title" for="duracao">Duração de cada rodada</label>
        <select id="duracao" v-model="form.duration" name="duracao" :disabled="arrivals && form.situation === 'hora'">
          <option v-for="x in durations" :key="x" :value="x">{{ x }}</option>
        </select>
        <FieldError :message="errors?.duration" />
        <div class="help">1 min basta para comparar versões; 5 min ou mais mostram vazamentos e filas;
          15 a 60 min são para resistência.
          <template v-if="arrivals && form.situation === 'sobrecarga'">Na sobrecarga, cada fase dura um
            terço.</template></div>
      </div>
      <div class="field">
        <label class="title" for="rampa">Entrada gradual <Tooltip metric="rampa" /></label>
        <select id="rampa" v-model="form.ramp" name="rampa">
          <option v-for="x in ramps" :key="x" :value="x">{{ rampLabel(x) }}</option>
        </select>
        <FieldError :message="errors?.ramp" />
        <div class="help">
          <template v-if="arrivals">O ritmo sobe de zero até o nível nesse intervalo.</template>
          <template v-else>Os usuários entram aos poucos nesse intervalo. Sem isso, todos fazem login no
            mesmo segundo e o pico distorce o resultado.</template>
          <template v-if="form.profile === 'pico' || (arrivals && form.situation === 'abertura')">
            A entrada leva até a base de 20%.</template></div>
      </div>
    </div>
    <p id="estimativa" class="small">{{ estimateText }}</p>
    <p v-if="roundEstimate && roundEstimate.minutes >= 60" class="small text-warn-text">
      ⚠ Teste longo: a fila do laboratório fica ocupada por {{ formatMinutes(roundEstimate.minutes) }}.
      Combine com a equipe antes de rodar.</p>
  </fieldset>
</template>
