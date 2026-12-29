import { screen } from '@testing-library/react-native';

import { button, confirmButton, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

async function fillLogin(user: Awaited<ReturnType<typeof renderApp>>, password: string) {
  await user.type(await screen.findByLabelText('Логин'), 'daniyal');
  await user.type(screen.getByLabelText('Пароль'), password);
}

it('вход: ошибка сервера видна, верный пароль пускает и запоминается', async () => {
  const phone = new TestPhone();
  const user = await renderApp(phone);

  await fillLogin(user, 'wrong');
  await user.press(await button('Войти'));
  expect(await screen.findByText('неверный логин или пароль')).toBeOnTheScreen();

  await user.clear(screen.getByLabelText('Пароль'));
  await user.type(screen.getByLabelText('Пароль'), 'secret-password');
  await user.press(await button('Войти'));
  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
  expect(phone.saved.get('session')).toContain('token-1');
});

it('пустая форма не ходит на сервер', async () => {
  const phone = new TestPhone();
  const user = await renderApp(phone);
  await user.press(await button('Войти'));
  expect(await screen.findByText('Введи логин и пароль')).toBeOnTheScreen();
  expect(phone.urls).toEqual([]);
});

it('пароль можно показать и скрыть', async () => {
  const user = await renderApp(new TestPhone());
  const password = await screen.findByLabelText('Пароль');
  expect(password.props.secureTextEntry).toBe(true);
  await user.press(await button('Показать пароль'));
  expect(screen.getByLabelText('Пароль').props.secureTextEntry).toBe(false);
  await user.press(await button('Скрыть пароль'));
  expect(screen.getByLabelText('Пароль').props.secureTextEntry).toBe(true);
});

it('адрес сервера меняется на экране входа и запоминается', async () => {
  const phone = new TestPhone();
  const user = await renderApp(phone);

  await user.press(await button(/^Сервер:/));
  const field = screen.getByLabelText('Адрес сервера');
  await user.clear(field);
  await user.type(field, 'http://192.168.0.10:8080');
  expect(screen.getByText(/Без шифрования/)).toBeOnTheScreen();
  await fillLogin(user, 'secret-password');
  await user.press(await button('Войти'));

  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
  expect(phone.urls[0]).toBe('http://192.168.0.10:8080/api/login');
  expect(phone.saved.get('server_url')).toBe('http://192.168.0.10:8080');
});

it('по открытому http в интернет пароль не уходит', async () => {
  const phone = new TestPhone();
  const user = await renderApp(phone);
  await user.press(await button(/^Сервер:/));
  await user.clear(screen.getByLabelText('Адрес сервера'));
  await user.type(screen.getByLabelText('Адрес сервера'), 'http://secretary.ru');
  await fillLogin(user, 'secret-password');
  await user.press(await button('Войти'));
  expect(await screen.findByText(/только https/)).toBeOnTheScreen();
  expect(phone.urls).toEqual([]);
});

it('сохранённая сессия — сразу во входящие', async () => {
  await renderApp(new TestPhone().signIn());
  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
});

it('запуск без связи: вход не слетает, письма появятся после «Повторить»', async () => {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 7, subject: 'Кино' });
  phone.isOnline = false;
  const user = await renderApp(phone);

  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
  expect(await screen.findByText(/Шлюз недоступен/)).toBeOnTheScreen();
  expect(screen.queryByText('Писем пока нет')).not.toBeOnTheScreen();
  expect(phone.saved.has('session')).toBe(true);

  phone.isOnline = true;
  await user.press(await button('Повторить'));
  expect(await screen.findByText('Кино')).toBeOnTheScreen();
  expect(screen.queryByText(/Шлюз недоступен/)).not.toBeOnTheScreen();
});

it('сессия истекла при запуске — экран входа с объяснением', async () => {
  const phone = new TestPhone().signIn();
  phone.gateway.tokens.clear();
  await renderApp(phone);
  expect(await screen.findByText('Сессия закончилась — войди снова')).toBeOnTheScreen();
  expect(phone.saved.has('session')).toBe(false);
});

it('сессию закрыли посреди работы — назад на вход', async () => {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 7, subject: 'Кино' });
  const user = await renderApp(phone);
  await screen.findByText('Кино');
  phone.gateway.tokens.clear();
  await user.press(await button('friend: Кино'));
  expect(await screen.findByText('Сессия закончилась — войди снова')).toBeOnTheScreen();
});

it('выход спрашивает подтверждение и закрывает сессию на сервере', async () => {
  const phone = new TestPhone().signIn();
  const user = await renderApp(phone);

  await user.press(await button('Выйти из аккаунта'));
  expect(await screen.findByText('Ты вошёл как daniyal.')).toBeOnTheScreen();
  await user.press(await button('Отмена'));
  expect(screen.queryByText('Ты вошёл как daniyal.')).not.toBeOnTheScreen();
  expect(phone.gateway.tokens.size).toBe(1);

  await user.press(await button('Выйти из аккаунта'));
  await user.press(await confirmButton('Выйти'));
  expect(await screen.findByText('ИИ-секретарь')).toBeOnTheScreen();
  expect(phone.gateway.tokens.size).toBe(0);
  expect(phone.saved.has('session')).toBe(false);
});
