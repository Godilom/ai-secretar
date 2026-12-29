import { secureStorage } from './secure-storage.web';

const memory = new Map<string, string>();
(globalThis as unknown as Record<string, unknown>).localStorage = {
  getItem: (key: string) => memory.get(key) ?? null,
  setItem: (key: string, value: string) => memory.set(key, value),
  removeItem: (key: string) => memory.delete(key),
};

it('браузер: записать, прочитать, удалить', async () => {
  await expect(secureStorage.get('k')).resolves.toBeNull();
  await secureStorage.set('k', 'значение');
  expect(memory.get('k')).toBe('значение');
  await secureStorage.remove('k');
  await expect(secureStorage.get('k')).resolves.toBeNull();
});
