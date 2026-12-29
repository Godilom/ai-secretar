import type { KeyValueStorage } from './key-value-storage';

/** Браузер: защищённого хранилища там нет, поэтому обычный localStorage */
export const secureStorage: KeyValueStorage = {
  get: (key) => Promise.resolve(localStorage.getItem(key)),
  set: (key, value) => {
    localStorage.setItem(key, value);
    return Promise.resolve();
  },
  remove: (key) => {
    localStorage.removeItem(key);
    return Promise.resolve();
  },
};
