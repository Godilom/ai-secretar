import { act, screen } from '@testing-library/react-native';

import { button, confirmButton, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

/** Телефон без связи: демо обязано работать и так */
async function openDemo() {
  const phone = new TestPhone();
  phone.isOnline = false;
  const user = await renderApp(phone);
  await user.press(await button('Посмотреть без сервера'));
  await screen.findByText('Созвон по проекту');
  return { phone, user };
}

it('демо открывается без сервера и интернета и предупреждает, что письма выдуманные', async () => {
  const { phone } = await openDemo();
  expect(screen.getByText(/Демо: письма выдуманные/)).toBeOnTheScreen();
  expect(phone.urls).toEqual([]);
});

it('в демо проходит весь путь: подтвердить → черновик → отправка', async () => {
  const { phone, user } = await openDemo();
  await user.press(await button('Анна Смирнова: Созвон по проекту'));
  await user.press(await button('Подтвердить'));
  await screen.findByDisplayValue(/Привет/, undefined, { timeout: 5_000 });
  await user.press(await button('Отправить'));
  await user.press(await confirmButton('Отправить'));
  expect(
    await screen.findByText('Ответ отправлен', undefined, { timeout: 5_000 }),
  ).toBeOnTheScreen();
  expect(phone.urls).toEqual([]);
});

it('через 20 секунд в демо «приходит» новое письмо', async () => {
  await openDemo();
  await act(() => jest.advanceTimersByTimeAsync(20_500));
  expect(await screen.findByText('Можно перенести встречу?')).toBeOnTheScreen();
});

it('после перезапуска демо остаётся открытым', async () => {
  const { phone } = await openDemo();
  await screen.unmount();
  await renderApp(phone);
  expect(await screen.findByText('Созвон по проекту')).toBeOnTheScreen();
});

it('после выхода из демо форма входа снова предлагает настоящий сервер', async () => {
  const { user } = await openDemo();
  await user.press(await button('Выйти из аккаунта'));
  await user.press(await confirmButton('Выйти'));
  expect(await button('Сервер: http://127.0.0.1:8080')).toBeOnTheScreen();
});

it('с настоящим сервером плашки «Демо» нет', async () => {
  await renderApp(new TestPhone().signIn());
  await screen.findByText('Входящие');
  expect(screen.queryByText(/Демо/)).not.toBeOnTheScreen();
});
