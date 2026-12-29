import { senderAddress, senderName } from './sender';

it.each([
  ['"Иван Петров" <ivan@mail.ru>', 'Иван Петров', 'ivan@mail.ru'],
  ['Иван <ivan@mail.ru>', 'Иван', 'ivan@mail.ru'],
  ['<ivan@mail.ru>', 'ivan', 'ivan@mail.ru'],
  ['friend@mail.ru', 'friend', 'friend@mail.ru'],
  ['@странный', '@странный', '@странный'],
  ['', '', ''],
])('%s', (from, name, address) => {
  expect(senderName(from)).toBe(name);
  expect(senderAddress(from)).toBe(address);
});
