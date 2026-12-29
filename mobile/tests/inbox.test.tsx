import { act, screen } from '@testing-library/react-native';

import { button, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

function phoneWithMail() {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 1, from: 'Анна <anna@work.ru>', subject: 'Отчёт', urgency: 'высокая' });
  phone.gateway.add({ uid: 2, from: 'misha@mail.ru', subject: 'Кино', body: 'го в субботу' });
  phone.gateway.add({ uid: 3, subject: 'Старое', status: 'sent', calendar_event_id: 'e1' });
  phone.gateway.add({ uid: 4, subject: 'Вы выиграли', status: 'spam', suspicious: true });
  return phone;
}

const tab = (name: string | RegExp) => screen.findByRole('tab', { name });

it('сначала — только те, что ждут решения, «Все» показывает остальные', async () => {
  const user = await renderApp(phoneWithMail());
  expect(await screen.findByText('Отчёт')).toBeOnTheScreen();
  expect(screen.getByText('Кино')).toBeOnTheScreen();
  expect(screen.getByText('Срочно')).toBeOnTheScreen();
  expect(screen.queryByText('Старое')).not.toBeOnTheScreen();
  expect(await tab('Ждут решения (2)')).toBeSelected();

  await user.press(await tab('Все'));
  expect(screen.getByText('Старое')).toBeOnTheScreen();
  expect(screen.getByText('В календаре')).toBeOnTheScreen();
  expect(screen.getByText('Вы выиграли')).toBeOnTheScreen();

  await user.press(await tab(/^Ждут решения/));
  expect(screen.queryByText('Старое')).not.toBeOnTheScreen();
});

it.each([
  ['по теме', 'отчёт', 'Отчёт'],
  ['по отправителю', 'MISHA', 'Кино'],
  ['по тексту', 'субботу', 'Кино'],
])('поиск %s', async (_name, query, found) => {
  const user = await renderApp(phoneWithMail());
  await screen.findByText('Отчёт');
  await user.type(screen.getByLabelText('Поиск по письмам'), query);
  expect(screen.getByText(found)).toBeOnTheScreen();
  expect(screen.getAllByRole('button', { name: /: / })).toHaveLength(1);
});

it('ничего не нашлось — очистить поиск', async () => {
  const user = await renderApp(phoneWithMail());
  await screen.findByText('Отчёт');
  await user.type(screen.getByLabelText('Поиск по письмам'), 'нет такого');
  expect(screen.getByText('Ничего не нашлось')).toBeOnTheScreen();
  await user.press(await button('Очистить поиск'));
  expect(screen.getByText('Отчёт')).toBeOnTheScreen();
});

it('всё разобрано — предлагает показать остальные', async () => {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 3, subject: 'Старое', status: 'sent' });
  const user = await renderApp(phone);
  expect(await screen.findByText('Ничего не висит, всё разобрано')).toBeOnTheScreen();
  await user.press(await button('Показать все письма'));
  expect(screen.getByText('Старое')).toBeOnTheScreen();
});

it('писем нет совсем', async () => {
  await renderApp(new TestPhone().signIn());
  expect(await screen.findByText('Писем пока нет')).toBeOnTheScreen();
});

it('потянуть вниз — список обновится', async () => {
  const phone = phoneWithMail();
  await renderApp(phone);
  await screen.findByText('Отчёт');
  phone.gateway.add({ uid: 9, subject: 'Свежее' });
  const list = screen.container.queryAll((node) => 'onRefresh' in node.props)[0];
  await act(async () => {
    (list?.props as { onRefresh?: () => void } | undefined)?.onRefresh?.();
    await jest.advanceTimersByTimeAsync(10);
  });
  expect(await screen.findByText('Свежее')).toBeOnTheScreen();
});

it('раз в минуту список перечитывается сам, даже если лента молчит', async () => {
  const phone = phoneWithMail();
  await renderApp(phone);
  await screen.findByText('Отчёт');
  phone.gateway.add({ uid: 9, subject: 'Свежее' });
  await act(() => jest.advanceTimersByTimeAsync(60_000));
  expect(await screen.findByText('Свежее')).toBeOnTheScreen();
});

it('кнопка уведомлений есть, только пока разрешение не спрашивали', async () => {
  const phone = phoneWithMail();
  phone.needsPermission = true;
  const user = await renderApp(phone);
  await user.press(await button('Включить уведомления'));
  expect(phone.needsPermission).toBe(false);
  expect(screen.queryByRole('button', { name: 'Включить уведомления' })).not.toBeOnTheScreen();
});
