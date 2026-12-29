import type { FetchFn } from '@/shared/api';
import { DEMO_SERVER_URL } from '@/shared/config';

import { fillDemoMailbox, receiveDemoEmail } from './demo-mailbox';
import { GatewayEmulator } from './gateway-emulator';

/** Через сколько после входа «придёт» новое письмо */
const NEW_EMAIL_MS = 20_000;

/** Запросы к имитации шлюза в памяти вместо сети */
export function emulatorFetch(gateway: GatewayEmulator): FetchFn {
  return async (url, init) => {
    const headers = init.headers as Record<string, string>;
    const aborted = new Promise<never>((_resolve, reject) => {
      init.signal?.addEventListener('abort', () => {
        reject(new Error('Aborted'));
      });
    });
    const answer = gateway.handle({
      method: init.method ?? 'GET',
      path: url.replace(/^\w+:\/\/[^/]+/, ''),
      token: headers.Authorization?.replace('Bearer ', '') ?? null,
      body: typeof init.body === 'string' ? init.body : '',
    });
    const { status, body } = await Promise.race([aborted, answer]);
    return {
      ok: status < 400,
      status,
      text: () => Promise.resolve(body === undefined ? '' : JSON.stringify(body)),
    } as Response;
  };
}

/** Демо-адрес обслуживает имитация внутри приложения, остальные — настоящая сеть */
export function withDemo(network: FetchFn): FetchFn {
  let demo: FetchFn | null = null;

  const startDemo = (): FetchFn => {
    const gateway = new GatewayEmulator();
    // Имитация живёт до закрытия приложения, а сохранённая сессия — дольше: её узнаём и после перезапуска
    gateway.acceptsAnyToken = true;
    fillDemoMailbox(gateway);
    setTimeout(() => {
      receiveDemoEmail(gateway, 201);
    }, NEW_EMAIL_MS);
    return emulatorFetch(gateway);
  };

  return (url, init) => {
    if (!url.startsWith(`${DEMO_SERVER_URL}/`)) return network(url, init);
    demo ??= startDemo();
    return demo(url, init);
  };
}
