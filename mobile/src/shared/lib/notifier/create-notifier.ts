import * as Notifications from 'expo-notifications';

import type { Notifier } from './notifier';

const CHANNEL_ID = 'mail';

const openedId = (response: Notifications.NotificationResponse) =>
  response.notification.request.identifier;

/** Телефон. Уведомления локальные: их показывает само приложение, Firebase не нужен */
export function createNotifier(): Notifier {
  return {
    // На телефоне разрешение спрашиваем сами, сразу после входа
    needsPermission: () => false,

    async requestPermission() {
      await Notifications.setNotificationChannelAsync(CHANNEL_ID, {
        name: 'Почта',
        description: 'Новые письма и готовые черновики',
        importance: Notifications.AndroidImportance.HIGH,
      });
      await Notifications.requestPermissionsAsync();
    },

    async show({ id, title, body }) {
      await Notifications.scheduleNotificationAsync({
        identifier: id,
        content: { title, body },
        trigger: { channelId: CHANNEL_ID },
      });
    },

    onOpen(listener) {
      const launchedBy = Notifications.getLastNotificationResponse();
      if (launchedBy) {
        // Иначе после повторного входа то же письмо откроется ещё раз
        Notifications.clearLastNotificationResponse();
        listener(openedId(launchedBy));
      }
      const subscription = Notifications.addNotificationResponseReceivedListener((response) => {
        Notifications.clearLastNotificationResponse();
        listener(openedId(response));
      });
      return () => {
        subscription.remove();
      };
    },
  };
}
