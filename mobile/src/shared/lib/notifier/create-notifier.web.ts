import type { Notifier } from './notifier';

/** Браузер: обычный Notification API. Разрешение — только по нажатию, иначе браузер откажет сам */
export function createNotifier(): Notifier {
  const listeners = new Set<(id: string) => void>();
  const isSupported = () => 'Notification' in globalThis;

  return {
    needsPermission: () => isSupported() && Notification.permission === 'default',

    async requestPermission() {
      if (isSupported()) await Notification.requestPermission();
    },

    show({ id, title, body }) {
      if (isSupported() && Notification.permission === 'granted') {
        const notification = new Notification(title, { body, tag: id, icon: '/favicon.ico' });
        notification.onclick = () => {
          window.focus();
          notification.close();
          listeners.forEach((listener) => {
            listener(id);
          });
        };
      }
      return Promise.resolve();
    },

    onOpen(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}
