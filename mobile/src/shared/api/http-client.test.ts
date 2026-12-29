import { ServerConnection } from './connection';
import { HttpClient, type FetchFn } from './http-client';

const reply = (body: string, status = 200) => ({
  ok: status < 400,
  status,
  text: () => Promise.resolve(body),
});

function setup(fetchImpl: (url: string, init: RequestInit) => Promise<unknown>) {
  const connection = new ServerConnection('http://gw');
  const fetchFn = jest.fn(fetchImpl);
  return { connection, fetchFn, http: new HttpClient(connection, fetchFn as unknown as FetchFn) };
}

/** Сервер, который молчит, пока запрос не отменят */
const silent = (_url: string, init: RequestInit) =>
  new Promise((_resolve, reject) => {
    const fail = () => {
      reject(new Error('Aborted'));
    };
    if (init.signal?.aborted) fail();
    init.signal?.addEventListener('abort', fail);
  });

it('подставляет адрес, токен и тело', async () => {
  const { connection, fetchFn, http } = setup(() => Promise.resolve(reply('{"a":1}')));
  connection.token = 'tok';

  await expect(http.post('/api/x', { body: { b: 'привет' } })).resolves.toEqual({ a: 1 });

  expect(fetchFn).toHaveBeenCalledWith(
    'http://gw/api/x',
    expect.objectContaining({
      method: 'POST',
      body: '{"b":"привет"}',
      headers: { 'Content-Type': 'application/json', Authorization: 'Bearer tok' },
    }),
  );
});

it('пустой ответ (204) — это null, а без токена нет и заголовка', async () => {
  const { fetchFn, http } = setup(() => Promise.resolve(reply('', 204)));
  await expect(http.get('/api/x')).resolves.toBeNull();
  expect(fetchFn.mock.calls[0]?.[1].headers).toEqual({ 'Content-Type': 'application/json' });
});

it.each([
  [401, 'unauthorized', '{"error":"нужно войти"}', 'нужно войти'],
  [409, 'conflict', '{"error":"сейчас нельзя"}', 'сейчас нельзя'],
  [429, 'server', '{"error":"подожди"}', 'подожди'],
  [502, 'server', '<html>Bad gateway</html>', 'Ошибка сервера 502'],
  [500, 'server', '{"error":42}', 'Ошибка сервера 500'],
])('ответ %i становится ошибкой %s', async (status, kind, body, message) => {
  const { http } = setup(() => Promise.resolve(reply(body, status)));
  await expect(http.get('/api/x')).rejects.toMatchObject({ kind, message });
});

it('ответ 200, но не JSON — по адресу не шлюз', async () => {
  const { http } = setup(() => Promise.resolve(reply('<html></html>')));
  await expect(http.get('/api/x')).rejects.toMatchObject({ kind: 'invalid-response' });
});

it('нет связи — понятный текст с адресом', async () => {
  const { http } = setup(() => Promise.reject(new TypeError('Network request failed')));
  await expect(http.get('/api/x')).rejects.toMatchObject({
    kind: 'network',
    message: 'Шлюз недоступен — он запущен? (http://gw)',
  });
});

it('молчащий сервер — таймаут, а не вечное ожидание', async () => {
  const { http } = setup(silent);
  await expect(http.get('/api/x', { timeoutMs: 5 })).rejects.toMatchObject({ kind: 'timeout' });
});

it('отмена снаружи прерывает запрос — и начатый, и ещё не начатый', async () => {
  const { http } = setup(silent);
  const controller = new AbortController();
  const request = http.get('/api/x', { signal: controller.signal });
  controller.abort();
  await expect(request).rejects.toMatchObject({ kind: 'cancelled' });
  await expect(http.get('/api/x', { signal: controller.signal })).rejects.toMatchObject({
    kind: 'cancelled',
  });
});

describe('истёкшая сессия', () => {
  it('401 на действующий токен сообщает об этом', async () => {
    const { connection, http } = setup(() => Promise.resolve(reply('{}', 401)));
    connection.token = 'tok';
    connection.onSessionExpired = jest.fn();
    await expect(http.get('/api/x')).rejects.toMatchObject({ kind: 'unauthorized' });
    expect(connection.onSessionExpired).toHaveBeenCalledTimes(1);
  });

  it('401 на неверный пароль или на старый токен сессию не трогает', async () => {
    const { connection, http } = setup(() => {
      connection.token = 'new';
      return Promise.resolve(reply('{}', 401));
    });
    connection.onSessionExpired = jest.fn();
    await http.get('/api/login').catch(() => null);
    connection.token = 'old';
    await http.get('/api/x').catch(() => null);
    expect(connection.onSessionExpired).not.toHaveBeenCalled();
  });
});
