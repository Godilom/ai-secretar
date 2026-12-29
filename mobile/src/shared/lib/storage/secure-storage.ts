import * as SecureStore from 'expo-secure-store';

import type { KeyValueStorage } from './key-value-storage';

/** Телефон: Keystore на Android, Keychain на iOS — значения лежат зашифрованными */
export const secureStorage: KeyValueStorage = {
  get: (key) => SecureStore.getItemAsync(key),
  set: (key, value) => SecureStore.setItemAsync(key, value),
  remove: (key) => SecureStore.deleteItemAsync(key),
};
