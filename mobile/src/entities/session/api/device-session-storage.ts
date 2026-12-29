import { JsonObject } from '@/shared/api';
import type { KeyValueStorage } from '@/shared/lib/storage';

import type { SessionStorage, StoredSession } from '../model/session-service';

const SESSION_KEY = 'session';
const SERVER_KEY = 'server_url';

/** Сессия в хранилище устройства. Не читается (повреждена, сбросили ключи) — значит, её нет */
export class DeviceSessionStorage implements SessionStorage {
  private readonly storage: KeyValueStorage;

  constructor(storage: KeyValueStorage) {
    this.storage = storage;
  }

  async loadServerUrl(): Promise<string | null> {
    try {
      return await this.storage.get(SERVER_KEY);
    } catch {
      return null;
    }
  }

  saveServerUrl(url: string): Promise<void> {
    return this.storage.set(SERVER_KEY, url);
  }

  async loadSession(): Promise<StoredSession | null> {
    try {
      const text = await this.storage.get(SESSION_KEY);
      if (text === null) return null;
      const json = JsonObject.from(JSON.parse(text));
      return { login: json.requiredString('login'), token: json.requiredString('token') };
    } catch {
      return null;
    }
  }

  saveSession(session: StoredSession): Promise<void> {
    return this.storage.set(SESSION_KEY, JSON.stringify(session));
  }

  clearSession(): Promise<void> {
    return this.storage.remove(SESSION_KEY);
  }
}
