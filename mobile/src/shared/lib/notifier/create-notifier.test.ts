import * as Notifications from 'expo-notifications';

import { createNotifier } from './create-notifier';

const response = (identifier: string) =>
  ({ notification: { request: { identifier } } }) as Notifications.NotificationResponse;

it('разрешение спрашивает сам, канал «Почта» создаёт заранее', async () => {
  const notifier = createNotifier();
  expect(notifier.needsPermission()).toBe(false);
  await notifier.requestPermission();
  expect(Notifications.setNotificationChannelAsync).toHaveBeenCalledWith(
    'mail',
    expect.objectContaining({ name: 'Почта' }),
  );
  expect(Notifications.requestPermissionsAsync).toHaveBeenCalled();
});

it('одно уведомление на письмо: id — номер письма', async () => {
  await createNotifier().show({ id: '7', title: 'Новое письмо', body: 'Кино' });
  expect(Notifications.scheduleNotificationAsync).toHaveBeenCalledWith({
    identifier: '7',
    content: { title: 'Новое письмо', body: 'Кино' },
    trigger: { channelId: 'mail' },
  });
});

it('нажатие сообщает номер письма, пока не отписались', () => {
  const remove = jest.fn();
  const add = jest.mocked(Notifications.addNotificationResponseReceivedListener);
  add.mockReturnValueOnce({ remove });
  const opened: string[] = [];
  const unsubscribe = createNotifier().onOpen((id) => opened.push(id));
  expect(opened).toEqual([]);
  add.mock.lastCall?.[0](response('7'));
  expect(opened).toEqual(['7']);
  unsubscribe();
  expect(remove).toHaveBeenCalled();
});

it('приложение запустили нажатием на уведомление — письмо откроется один раз', () => {
  jest.mocked(Notifications.getLastNotificationResponse).mockReturnValueOnce(response('9'));
  const opened: string[] = [];
  createNotifier().onOpen((id) => opened.push(id));
  expect(opened).toEqual(['9']);
  expect(Notifications.clearLastNotificationResponse).toHaveBeenCalled();
});
