const data = new Map<string, string>();

export const getItemAsync = jest.fn((key: string) => Promise.resolve(data.get(key) ?? null));
export const setItemAsync = jest.fn((key: string, value: string) => {
  data.set(key, value);
  return Promise.resolve();
});
export const deleteItemAsync = jest.fn((key: string) => {
  data.delete(key);
  return Promise.resolve();
});
