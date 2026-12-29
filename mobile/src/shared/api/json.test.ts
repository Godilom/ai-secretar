import { JsonObject } from './json';

it('читает поля, а пропавшие заменяет пустыми', () => {
  const json = JsonObject.from({ s: 'текст', n: 5, b: true, items: [{ s: 'a' }], wrong: 1 });
  expect(json.string('s')).toBe('текст');
  expect(json.string('wrong')).toBe('');
  expect(json.string('nope')).toBe('');
  expect(json.boolean('b')).toBe(true);
  expect(json.boolean('nope')).toBe(false);
  expect(json.requiredNumber('n')).toBe(5);
  expect(json.requiredString('s')).toBe('текст');
  expect(json.list('items').map((i) => i.string('s'))).toEqual(['a']);
});

it('без нужной структуры — ошибка, а не тихая поломка', () => {
  const broken = expect.objectContaining({ kind: 'invalid-response' }) as Error;
  expect(() => JsonObject.from(null)).toThrow(broken);
  expect(() => JsonObject.from([])).toThrow(broken);
  expect(() => JsonObject.list({})).toThrow(broken);
  expect(() => JsonObject.from({}).requiredNumber('uid')).toThrow('нет поля uid');
  expect(() => JsonObject.from({}).requiredString('token')).toThrow('нет поля token');
});
