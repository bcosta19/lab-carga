import { onMounted, onUnmounted, readonly, ref } from 'vue';

export interface Shortcut {
  key: string;
  description: string;
  action: () => void;
}

const registered = ref<Shortcut[]>([]);
export const activeShortcuts = readonly(registered);
export const shortcutsOpen = ref(false);

export function useShortcuts(shortcuts: Shortcut[]) {
  onMounted(() => {
    registered.value = [...registered.value, ...shortcuts];
  });
  onUnmounted(() => {
    registered.value = registered.value.filter((item) => !shortcuts.includes(item));
  });
}

export function handleShortcutKeydown(event: KeyboardEvent) {
  const target = event.target;
  if (event.key === 'Escape' && shortcutsOpen.value) {
    shortcutsOpen.value = false;
    event.preventDefault();
    return;
  }
  const hasModifier = event.ctrlKey || event.metaKey || event.altKey || event.isComposing;
  const isTyping =
    target instanceof HTMLElement &&
    (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName));
  if (hasModifier || isTyping) return;
  const onInteractive =
    target instanceof HTMLElement && target.closest('button, a, [role="button"], [role="link"]');
  if (event.key === 'Enter' && onInteractive) return;
  if (event.key === '?') {
    shortcutsOpen.value = !shortcutsOpen.value;
    event.preventDefault();
    return;
  }
  if (shortcutsOpen.value) return;
  const key = event.key.toLowerCase();
  const match = [...registered.value].reverse().find((item) => item.key.toLowerCase() === key);
  if (match) {
    event.preventDefault();
    match.action();
  }
}
