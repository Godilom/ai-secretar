import { DEMO_SERVER_URL } from '@/shared/config';
import { AppError, isAppError } from '@/shared/lib/app-error';

import { normalizeServerUrl } from './server-url';

export interface StoredSession {
  login: string;
  token: string;
}

export interface SessionStorage {
  loadServerUrl(): Promise<string | null>;
  saveServerUrl(url: string): Promise<void>;
  loadSession(): Promise<StoredSession | null>;
  saveSession(session: StoredSession): Promise<void>;
  clearSession(): Promise<void>;
}

export interface AuthGateway {
  login(login: string, password: string): Promise<StoredSession>;
  /** Проверить, что сессия жива; возвращает логин */
  me(): Promise<string>;
  logout(): Promise<void>;
}

/** Куда и с каким токеном ходят запросы */
export interface Connection {
  baseUrl: string;
  token: string | null;
  onSessionExpired: (() => void) | null;
}

export type SessionState =
  | { status: 'restoring' }
  | { status: 'signedOut'; serverUrl: string; notice: string | null }
  | { status: 'signedIn'; login: string; isDemo: boolean };

export interface Credentials {
  server: string;
  login: string;
  password: string;
}

/** Вход, выход и восстановление сессии. Не знает ни о React, ни об HTTP */
export class SessionService {
  private state: SessionState = { status: 'restoring' };
  private readonly listeners = new Set<() => void>();
  private readonly gateway: AuthGateway;
  private readonly storage: SessionStorage;
  private readonly connection: Connection;

  constructor(gateway: AuthGateway, storage: SessionStorage, connection: Connection) {
    this.gateway = gateway;
    this.storage = storage;
    this.connection = connection;
    connection.onSessionExpired = () => {
      void this.close('Сессия закончилась — войди снова');
    };
  }

  getState = (): SessionState => this.state;

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  /**
   * При запуске. Сессию забываем, только если сервер сказал, что она недействительна.
   * Нет связи — это не повод просить пароль: входим под сохранённым логином.
   */
  async restore(): Promise<void> {
    const serverUrl = await this.storage.loadServerUrl();
    if (serverUrl !== null) this.connection.baseUrl = serverUrl;

    const saved = await this.storage.loadSession();
    if (!saved) {
      this.setSignedOut(null);
      return;
    }

    this.connection.token = saved.token;
    try {
      this.setSignedIn(await this.gateway.me());
    } catch (error) {
      // О недействительной сессии уже сообщил onSessionExpired
      if (!isAppError(error, 'unauthorized')) {
        this.setSignedIn(saved.login);
      }
    }
  }

  signIn = async ({ server, login, password }: Credentials): Promise<void> => {
    if (login.trim() === '' || password === '') {
      throw new AppError('validation', 'Введи логин и пароль');
    }
    this.connection.baseUrl = normalizeServerUrl(server);

    const session = await this.gateway.login(login.trim(), password);
    this.connection.token = session.token;
    await this.storage.saveSession(session);
    await this.storage.saveServerUrl(this.connection.baseUrl);
    this.setSignedIn(session.login);
  };

  signOut = async (): Promise<void> => {
    try {
      await this.gateway.logout();
    } catch {
      // Шлюз недоступен — на телефоне всё равно выходим
    }
    await this.close(null);
  };

  private async close(notice: string | null): Promise<void> {
    this.connection.token = null;
    this.setSignedOut(notice);
    await this.storage.clearSession();
  }

  private setSignedIn(login: string): void {
    const isDemo = this.connection.baseUrl === DEMO_SERVER_URL;
    this.setState({ status: 'signedIn', login, isDemo });
  }

  private setSignedOut(notice: string | null): void {
    this.setState({ status: 'signedOut', serverUrl: this.connection.baseUrl, notice });
  }

  private setState(state: SessionState): void {
    this.state = state;
    this.listeners.forEach((listener) => {
      listener();
    });
  }
}
