import { render, screen, userEvent } from '@testing-library/react-native';
import { AppState, type AppStateStatus } from 'react-native';

import { App } from '@/app/app';
import { createDependencies } from '@/app/composition/create-dependencies';
import type { FetchFn } from '@/shared/api';
import type { Notifier, SystemNotification } from '@/shared/lib/notifier';
import type { KeyValueStorage } from '@/shared/lib/storage';

import { GatewayEmulator } from '../tools/gateway-emulator';

/** Телефон: хранилище, сеть и уведомления, которыми управляет тест */
export class TestPhone {
  readonly gateway = new GatewayEmulator();
  readonly saved = new Map<string, string>();
  readonly shown: SystemNotification[] = [];
  readonly urls: string[] = [];
  isOnline = true;
  needsPermission = false;
  private openListener: ((id: string) => void) | null = null;

  /** Пользователь уже входил раньше */
  signIn(): this {
    this.gateway.tokens.add('saved-token');
    this.saved.set('session', JSON.stringify({ login: 'daniyal', token: 'saved-token' }));
    return this;
  }

  tapNotification(id: string): void {
    this.openListener?.(id);
  }

  readonly storage: KeyValueStorage = {
    get: (key) => Promise.resolve(this.saved.get(key) ?? null),
    set: (key, value) => {
      this.saved.set(key, value);
      return Promise.resolve();
    },
    remove: (key) => {
      this.saved.delete(key);
      return Promise.resolve();
    },
  };

  readonly notifier: Notifier = {
    needsPermission: () => this.needsPermission,
    requestPermission: () => {
      this.needsPermission = false;
      return Promise.resolve();
    },
    show: (notification) => {
      this.shown.push(notification);
      return Promise.resolve();
    },
    onOpen: (listener) => {
      this.openListener = listener;
      return () => {
        this.openListener = null;
      };
    },
  };

  readonly fetchFn: FetchFn = async (url, init) => {
    this.urls.push(url);
    if (!this.isOnline) throw new TypeError('Network request failed');
    const { origin } = new URL(url);
    const headers = init.headers as Record<string, string>;
    const aborted = new Promise<never>((_resolve, reject) => {
      init.signal?.addEventListener('abort', () => {
        reject(new Error('Aborted'));
      });
    });
    const { status, body } = await Promise.race([
      aborted,
      this.gateway.handle({
        method: init.method ?? 'GET',
        path: url.slice(origin.length),
        token: headers.Authorization?.replace('Bearer ', '') ?? null,
        body: typeof init.body === 'string' ? init.body : '',
      }),
    ]);
    return {
      ok: status < 400,
      status,
      text: () => Promise.resolve(body === undefined ? '' : JSON.stringify(body)),
    } as Response;
  };
}

export async function renderApp(phone: TestPhone) {
  await render(<App dependencies={createDependencies(phone)} />);
  return userEvent.setup({ advanceTimers: jest.advanceTimersByTimeAsync });
}

export const button = (name: string | RegExp) => screen.findByRole('button', { name });

/** Кнопка в окне «точно?» — та же надпись есть и на экране под ним */
export async function confirmButton(name: string) {
  await screen.findByRole('button', { name: 'Отмена' });
  const last = screen.getAllByRole('button', { name }).at(-1);
  if (!last) throw new Error(`Нет кнопки «${name}»`);
  return last;
}

/** Свернуть приложение или вернуться в него */
export function mockAppState() {
  const listeners = new Set<(state: AppStateStatus) => void>();
  jest.spyOn(AppState, 'addEventListener').mockImplementation((_type, listener) => {
    const typed = listener as (state: AppStateStatus) => void;
    listeners.add(typed);
    return { remove: () => listeners.delete(typed) };
  });
  const set = (state: AppStateStatus) => {
    AppState.currentState = state;
    listeners.forEach((listener) => {
      listener(state);
    });
  };
  AppState.currentState = 'active';
  return { set };
}
