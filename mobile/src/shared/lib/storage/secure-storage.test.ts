import { secureStorage } from './secure-storage';

it('телефон: записать, прочитать, удалить', async () => {
  await expect(secureStorage.get('k')).resolves.toBeNull();
  await secureStorage.set('k', 'значение');
  await expect(secureStorage.get('k')).resolves.toBe('значение');
  await secureStorage.remove('k');
  await expect(secureStorage.get('k')).resolves.toBeNull();
});
