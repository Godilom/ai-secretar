import { act, screen } from '@testing-library/react-native';

import { button, mockAppState, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.restoreAllMocks();
  jest.useRealTimers();
});

const settle = (ms = 100) => act(() => jest.advanceTimersByTimeAsync(ms));
const letter = { uid: 9, from: 'Босс <boss@work.ru>', subject: 'Созвон', urgency: 'высокая' };

async function start() {
  const appState = mockAppState();
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 7, subject: 'Кино' });
  const user = await renderApp(phone);
  await screen.findByText('Кино');
  await settle();
  return { appState, phone, user };
}

it('новое письмо появляется сразу, плашка открывает его', async () => {
  const { phone, user } = await start();
  phone.gateway.receive({ ...letter, body: 'Через 10 минут' });
  expect(await screen.findByText('⚡ Срочное письмо\n«Созвон»')).toBeOnTheScreen();
  expect(await screen.findByText('Созвон')).toBeOnTheScreen();
  await user.press(await button('Открыть'));
  expect(await screen.findByText('Через 10 минут')).toBeOnTheScreen();
  expect(phone.shown).toEqual([]);
});

it('плашка сама исчезает', async () => {
  const { phone } = await start();
  phone.gateway.receive(letter);
  await screen.findByText(/Срочное письмо/);
  await settle(5_100);
  expect(screen.queryByText(/Срочное письмо/)).not.toBeOnTheScreen();
});

it('сводка о спаме — плашка без кнопки «Открыть»', async () => {
  const { phone } = await start();
  phone.gateway.publish(null, 'flood', '📛 Похоже на спам-атаку', true);
  expect(await screen.findByText('📛 Похоже на спам-атаку')).toBeOnTheScreen();
  expect(screen.queryByRole('button', { name: 'Открыть' })).not.toBeOnTheScreen();
});

it('свёрнуто — системное уведомление; нажатие открывает письмо поверх списка', async () => {
  const { appState, phone, user } = await start();
  await user.press(await button(/: Кино$/));
  await screen.findByText('Письмо');

  appState.set('background');
  phone.gateway.receive(letter);
  await settle();
  expect(phone.shown).toEqual([{ id: '9', title: '⚡ Срочное письмо', body: 'Босс — Созвон' }]);

  await act(async () => {
    appState.set('active');
    phone.tapNotification('summary');
    phone.tapNotification('9');
    await jest.advanceTimersByTimeAsync(100);
  });
  expect(await screen.findByText('Босс')).toBeOnTheScreen();
  await user.press(await button('Назад'));
  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
});

it('об открытом письме плашкой не дублируем', async () => {
  const { phone, user } = await start();
  await user.press(await button(/: Кино$/));
  await screen.findByText('Письмо');
  const email = phone.gateway.email(7);
  Object.assign(email, { status: 'draft_ready', draft: 'Из Telegram' });
  phone.gateway.publish(email, 'draft_ready', '✍️ Черновик готов — можно отправлять', true);
  expect(await screen.findByDisplayValue('Из Telegram')).toBeOnTheScreen();
  expect(screen.queryByText(/можно отправлять/)).not.toBeOnTheScreen();
});

it('шлюз перезапустили — список перечитан', async () => {
  const { phone } = await start();
  phone.gateway.publish(null, 'status', '', false);
  await settle();
  phone.gateway.add({ uid: 10, subject: 'Пропущенное' });
  phone.gateway.restart();
  expect(await screen.findByText('Пропущенное')).toBeOnTheScreen();
});

it('связь пропала и вернулась: при возврате в приложение почта свежая', async () => {
  const { appState, phone } = await start();
  phone.isOnline = false;
  phone.gateway.restart(); // обрываем висящий запрос ленты
  await settle(2_000);
  appState.set('background');
  phone.isOnline = true;
  phone.gateway.add({ uid: 10, subject: 'Пропущенное' });
  appState.set('active');
  expect(await screen.findByText('Пропущенное')).toBeOnTheScreen();
});

it('сбой уведомлений не ломает почту', async () => {
  const { appState, phone } = await start();
  phone.notifier.show = () => Promise.reject(new Error('нет разрешения'));
  appState.set('background');
  phone.gateway.receive(letter);
  expect(await screen.findByText('Созвон')).toBeOnTheScreen();
});

it('после обрыва лента оживает сразу при возврате, а не через 5 секунд', async () => {
  const { appState, phone } = await start();
  phone.isOnline = false;
  phone.gateway.publish(null, 'status', '', false); // отпускаем висящий запрос, следующий упадёт
  await settle();
  phone.isOnline = true;
  const feedRequests = () => phone.urls.filter((url) => url.includes('/api/events')).length;
  const before = feedRequests();
  appState.set('active');
  await settle();
  expect(feedRequests()).toBe(before + 1);
});
