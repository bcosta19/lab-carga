import { onUnmounted, ref } from 'vue';

export const now = ref(Date.now());
setInterval(() => (now.value = Date.now()), 1000);

export function useInterval(intervalMs: () => number, fn: () => Promise<unknown> | void) {
  let timer: number | undefined;
  let active = true;
  const tick = async () => {
    if (document.visibilityState === 'visible') {
      try {
        await fn();
      } catch {
        // Retry on next tick
      }
    }
    if (active) timer = window.setTimeout(tick, intervalMs());
  };
  timer = window.setTimeout(tick, intervalMs());
  onUnmounted(() => {
    active = false;
    clearTimeout(timer);
  });
}
