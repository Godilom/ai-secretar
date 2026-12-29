import type { KeyValueStorage } from '@/shared/lib/storage';

import { DeviceSessionStorage } from './device-session-storage';

function memoryStorage(): KeyValueStorage & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    get: (key) => Promise.resolve(data.get(key) ?? null),
    set: (key, value) => {
      data.set(key, value);
      return Promise.resolve();
    },
    remove: (key) => {
      data.delete(key);
      return Promise.resolve();
    },
  };
}

it('сохраняет, читает и забывает сессию; адрес сервера при выходе остаётся', async () => {
  const storage = new DeviceSessionStorage(memoryStorage());
  await expect(storage.loadSession()).resolves.toBeNull();
  await storage.saveSession({ login: 'daniyal', token: 'tok' });
  await storage.saveServerUrl('https://gw.ru');
  await expect(storage.loadSession()).resolves.toEqual({ login: 'daniyal', token: 'tok' });
  await storage.clearSession();
  await expect(storage.loadSession()).resolves.toBeNull();
  await expect(storage.loadServerUrl()).resolves.toBe('https://gw.ru');
});

it.each(['не json', '{"login":"daniyal"}', '[]'])(
  'испорченная запись %s — сессии нет',
  async (text) => {
    const memory = memoryStorage();
    memory.data.set('session', text);
    await expect(new DeviceSessionStorage(memory).loadSession()).resolves.toBeNull();
  },
);

it('хранилище сломалось — приложение всё равно откроется', async () => {
  const broken = { ...memoryStorage(), get: () => Promise.reject(new Error('Keystore')) };
  const storage = new DeviceSessionStorage(broken);
  await expect(storage.loadSession()).resolves.toBeNull();
  await expect(storage.loadServerUrl()).resolves.toBeNull();
});
