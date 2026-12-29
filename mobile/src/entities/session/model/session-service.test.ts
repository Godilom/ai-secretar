import { DEMO_SERVER_URL } from '@/shared/config';
import { AppError } from '@/shared/lib/app-error';

import {
  SessionService,
  type AuthGateway,
  type Connection,
  type SessionStorage,
  type StoredSession,
} from './session-service';

function setup(saved: { session?: StoredSession; serverUrl?: string } = {}) {
  const connection: Connection = {
    baseUrl: 'http://127.0.0.1:8080',
    token: null,
    onSessionExpired: null,
  };
  const memory = { session: saved.session ?? null, serverUrl: saved.serverUrl ?? null };
  const storage: SessionStorage = {
    loadServerUrl: () => Promise.resolve(memory.serverUrl),
    saveServerUrl: (url) => {
      memory.serverUrl = url;
      return Promise.resolve();
    },
    loadSession: () => Promise.resolve(memory.session),
    saveSession: (session) => {
      memory.session = session;
      return Promise.resolve();
    },
    clearSession: () => {
      memory.session = null;
      return Promise.resolve();
    },
  };
  const gateway = {
    login: jest.fn((login: string, _password: string) => Promise.resolve({ login, token: 'tok' })),
    me: jest.fn(() => Promise.resolve('daniyal')),
    logout: jest.fn(() => Promise.resolve()),
  } satisfies AuthGateway;
  const service = new SessionService(gateway, storage, connection);
  return { connection, gateway, memory, service };
}

const session = { login: 'daniyal', token: 'tok' };
const credentials = { server: '192.168.0.10:8080', login: ' daniyal ', password: 'secret' };

describe('restore', () => {
  it('ничего не сохранено — экран входа с последним сервером', async () => {
    const { service } = setup({ serverUrl: 'https://gw.ru' });
    expect(service.getState()).toEqual({ status: 'restoring' });
    await service.restore();
    expect(service.getState()).toEqual({
      status: 'signedOut',
      serverUrl: 'https://gw.ru',
      notice: null,
    });
  });

  it('живая сессия — сразу внутрь', async () => {
    const { connection, service } = setup({ session });
    await service.restore();
    expect(service.getState()).toEqual({
      status: 'signedIn',
      login: 'daniyal',
      isDemo: false,
    });
    expect(connection.token).toBe('tok');
  });

  it('нет связи — вход не слетает', async () => {
    const { gateway, memory, service } = setup({ session });
    gateway.me.mockRejectedValue(new AppError('network', 'Шлюз недоступен'));
    await service.restore();
    expect(service.getState()).toEqual({
      status: 'signedIn',
      login: 'daniyal',
      isDemo: false,
    });
    expect(memory.session).toEqual(session);
  });

  it('сервер закрыл сессию — забываем её и просим войти', async () => {
    const { connection, gateway, memory, service } = setup({ session });
    gateway.me.mockImplementation(() => {
      connection.onSessionExpired?.();
      return Promise.reject(new AppError('unauthorized', 'нужно войти'));
    });
    await service.restore();
    expect(service.getState()).toMatchObject({
      status: 'signedOut',
      notice: 'Сессия закончилась — войди снова',
    });
    expect(memory.session).toBeNull();
    expect(connection.token).toBeNull();
  });
});

describe('signIn', () => {
  it('запоминает сессию и адрес сервера', async () => {
    const { connection, gateway, memory, service } = setup();
    await service.signIn(credentials);
    expect(gateway.login).toHaveBeenCalledWith('daniyal', 'secret');
    expect(memory).toEqual({ session, serverUrl: 'http://192.168.0.10:8080' });
    expect(connection).toMatchObject({ baseUrl: 'http://192.168.0.10:8080', token: 'tok' });
    expect(service.getState()).toEqual({
      status: 'signedIn',
      login: 'daniyal',
      isDemo: false,
    });
  });

  it.each([
    [{ ...credentials, login: ' ' }, 'Введи логин и пароль'],
    [{ ...credentials, password: '' }, 'Введи логин и пароль'],
    [{ ...credentials, server: 'http://evil.ru' }, 'только https'],
  ])('с ошибкой в форме на сервер не ходим', async (bad, message) => {
    const { gateway, service } = setup();
    await expect(service.signIn(bad)).rejects.toThrow(message);
    expect(gateway.login).not.toHaveBeenCalled();
  });

  it('демо-сервер помечает сессию как демо', async () => {
    const { service } = setup();
    await service.signIn({ ...credentials, server: DEMO_SERVER_URL });
    expect(service.getState()).toMatchObject({ status: 'signedIn', isDemo: true });
  });

  it('неверный пароль ничего не сохраняет', async () => {
    const { gateway, memory, service } = setup();
    gateway.login.mockRejectedValue(new AppError('unauthorized', 'неверный логин или пароль'));
    await expect(service.signIn(credentials)).rejects.toThrow('неверный логин или пароль');
    expect(memory).toEqual({ session: null, serverUrl: null });
  });
});

describe('signOut', () => {
  it.each([
    ['шлюз отвечает', () => Promise.resolve()],
    ['шлюз недоступен', () => Promise.reject(new AppError('network', 'нет связи'))],
  ])('%s — на телефоне выходим в любом случае', async (_name, logout) => {
    const { connection, gateway, memory, service } = setup({ session });
    await service.restore();
    gateway.logout.mockImplementation(logout);
    await service.signOut();
    expect(service.getState()).toMatchObject({ status: 'signedOut', notice: null });
    expect(memory.session).toBeNull();
    expect(connection.token).toBeNull();
  });
});

it('подписчики узнают об изменениях, пока не отпишутся', async () => {
  const { service } = setup();
  const listener = jest.fn();
  const unsubscribe = service.subscribe(listener);
  await service.restore();
  expect(listener).toHaveBeenCalledTimes(1);
  unsubscribe();
  await service.signIn(credentials);
  expect(listener).toHaveBeenCalledTimes(1);
});
