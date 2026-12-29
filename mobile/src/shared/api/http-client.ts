import { REQUEST_TIMEOUT_MS } from '@/shared/config';
import { AppError, type AppErrorKind } from '@/shared/lib/app-error';

import type { ServerConnection } from './connection';

export type FetchFn = (url: string, init: RequestInit) => Promise<Response>;

export interface RequestOptions {
  body?: unknown;
  signal?: AbortSignal | undefined;
  timeoutMs?: number;
}

const kindByStatus: Partial<Record<number, AppErrorKind>> = {
  401: 'unauthorized',
  409: 'conflict',
};

/** Запросы к Go-шлюзу: подставляет токен, следит за таймаутом и переводит любые сбои в AppError */
export class HttpClient {
  private readonly connection: ServerConnection;
  private readonly fetchFn: FetchFn;

  constructor(connection: ServerConnection, fetchFn: FetchFn = (url, init) => fetch(url, init)) {
    this.connection = connection;
    this.fetchFn = fetchFn;
  }

  get(path: string, options?: RequestOptions): Promise<unknown> {
    return this.send('GET', path, options);
  }

  post(path: string, options?: RequestOptions): Promise<unknown> {
    return this.send('POST', path, options);
  }

  private async send(
    method: string,
    path: string,
    { body, signal, timeoutMs = REQUEST_TIMEOUT_MS }: RequestOptions = {},
  ): Promise<unknown> {
    const { baseUrl, token } = this.connection;
    const controller = new AbortController();
    const abort = () => {
      controller.abort();
    };
    const timeout = { fired: false };
    const timer = setTimeout(() => {
      timeout.fired = true;
      abort();
    }, timeoutMs);
    if (signal?.aborted) abort();
    signal?.addEventListener('abort', abort);

    try {
      const response = await this.fetchFn(baseUrl + path, {
        method,
        signal: controller.signal,
        headers: {
          'Content-Type': 'application/json',
          ...(token === null ? {} : { Authorization: `Bearer ${token}` }),
        },
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
      const text = await response.text();
      return this.parse(response, text, token);
    } catch (error) {
      if (error instanceof AppError) throw error;
      if (signal?.aborted) throw new AppError('cancelled', 'Запрос отменён');
      if (timeout.fired) throw new AppError('timeout', `Шлюз не ответил вовремя (${baseUrl})`);
      throw new AppError('network', `Шлюз недоступен — он запущен? (${baseUrl})`);
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener('abort', abort);
    }
  }

  private parse(response: Response, text: string, token: string | null): unknown {
    const data = parseJson(text);

    if (!response.ok) {
      // Токен сравниваем с текущим: поздний ответ на старый токен не должен закрывать новую сессию
      if (response.status === 401 && token !== null && token === this.connection.token) {
        this.connection.onSessionExpired?.();
      }
      throw new AppError(
        kindByStatus[response.status] ?? 'server',
        serverMessage(data) ?? `Ошибка сервера ${String(response.status)}`,
      );
    }
    if (data === undefined) {
      throw new AppError('invalid-response', 'По этому адресу отвечает не шлюз секретаря');
    }
    return data;
  }
}

/** undefined — это не JSON (например, HTML-страница прокси); пустое тело — null */
function parseJson(text: string): unknown {
  if (text === '') return null;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return undefined;
  }
}

function serverMessage(data: unknown): string | null {
  if (typeof data === 'object' && data !== null && 'error' in data) {
    return typeof data.error === 'string' ? data.error : null;
  }
  return null;
}
