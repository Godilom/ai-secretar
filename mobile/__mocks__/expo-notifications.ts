/** Нативной части в тестах нет — подставляем функции, вызовы которых можно проверить */
export const AndroidImportance = { HIGH: 6 };

export const setNotificationChannelAsync = jest.fn(() => Promise.resolve(null));
export const requestPermissionsAsync = jest.fn(() => Promise.resolve({ granted: true }));
export const scheduleNotificationAsync = jest.fn(() => Promise.resolve('id'));
export const getLastNotificationResponse = jest.fn((): unknown => null);
export const clearLastNotificationResponse = jest.fn();
export const addNotificationResponseReceivedListener = jest.fn(
  (_listener: (response: unknown) => void) => ({ remove: jest.fn() }),
);
