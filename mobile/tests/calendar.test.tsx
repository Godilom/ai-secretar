import { screen } from '@testing-library/react-native';

import { button, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

async function openCalendar(phone: TestPhone) {
  const user = await renderApp(phone.signIn());
  await user.press(await button('Календарь'));
  await button('Обновить');
  return user;
}

it('события по дням, с возвратом назад', async () => {
  const phone = new TestPhone();
  phone.gateway.calendar = [
    { id: '1', title: 'Планёрка', start: '2030-11-15 10:00', end: '2030-11-15 10:30' },
    { id: '2', title: '', start: '2030-11-15 12:00', end: '' },
    { id: '3', title: 'Врач', start: '2030-11-16 18:00', end: '2030-11-16 19:00' },
    { id: '4', title: 'Без времени', start: '', end: '' },
  ];
  const user = await openCalendar(phone);
  expect(await screen.findByText('Пятница, 15 ноября')).toBeOnTheScreen();
  expect(screen.getByText('Суббота, 16 ноября')).toBeOnTheScreen();
  expect(screen.getByText('Планёрка')).toBeOnTheScreen();
  expect(screen.getByText('10:30')).toBeOnTheScreen();
  expect(screen.getByText('(без названия)')).toBeOnTheScreen();
  expect(screen.queryByText('Без времени')).not.toBeOnTheScreen();

  await user.press(await button('Назад'));
  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
});

it('пустая неделя; «Обновить» подтягивает новое', async () => {
  const phone = new TestPhone();
  const user = await openCalendar(phone);
  expect(await screen.findByText('На неделю вперёд событий нет')).toBeOnTheScreen();
  phone.gateway.calendar = [{ id: '1', title: 'Врач', start: '2030-11-16 18:00', end: '' }];
  await user.press(await button('Обновить'));
  expect(await screen.findByText('Врач')).toBeOnTheScreen();
});

it('календарь не настроен — ошибка и «Повторить»', async () => {
  const phone = new TestPhone();
  phone.gateway.calendar = null;
  const user = await openCalendar(phone);
  expect(await screen.findByText(/не настроен/)).toBeOnTheScreen();
  phone.gateway.calendar = [];
  await user.press(await button('Повторить'));
  expect(await screen.findByText('На неделю вперёд событий нет')).toBeOnTheScreen();
});
