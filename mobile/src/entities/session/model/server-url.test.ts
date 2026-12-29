import { isUnencrypted, normalizeServerUrl } from './server-url';

it.each([
  ['192.168.0.10:8080/', 'http://192.168.0.10:8080'],
  [' http://127.0.0.1:8080 ', 'http://127.0.0.1:8080'],
  ['localhost:8080', 'http://localhost:8080'],
  ['10.0.2.2:8080', 'http://10.0.2.2:8080'],
  ['169.254.1.1', 'http://169.254.1.1'],
  ['172.16.0.5', 'http://172.16.0.5'],
  ['100.100.1.2:8080', 'http://100.100.1.2:8080'],
  ['[::1]:8080', 'http://[::1]:8080'],
  ['my-pc:8080', 'http://my-pc:8080'],
  ['my-pc.local', 'http://my-pc.local'],
  ['Secretary.RU', 'https://secretary.ru'],
  ['https://secretary.ru/gateway//', 'https://secretary.ru/gateway'],
  ['HTTPS://secretary.ru', 'https://secretary.ru'],
])('%s → %s', (input, expected) => {
  expect(normalizeServerUrl(input)).toBe(expected);
});

it.each([
  'http://secretary.ru',
  'http://8.8.8.8:8080',
  'http://172.32.0.1',
  'http://192.169.0.1',
  'http://169.255.0.1',
  'http://100.128.0.1',
  'http://100.1.0.1',
  'http://10.evil.com',
  'http://127.evil.com',
  'http://134744072',
])('%s — открытый http наружу запрещён', (input) => {
  expect(() => normalizeServerUrl(input)).toThrow('только https');
});

it.each(['', 'ftp://x.ru', 'не адрес', 'http://', 'http://localhost@evil.ru'])(
  '«%s» — непонятный адрес',
  (input) => {
    expect(() => normalizeServerUrl(input)).toThrow('Непонятный адрес');
  },
);

it('isUnencrypted предупреждает только о сети', () => {
  expect(isUnencrypted('http://192.168.0.10:8080')).toBe(true);
  expect(isUnencrypted('http://127.0.0.1:8080')).toBe(false);
  expect(isUnencrypted('https://secretary.ru')).toBe(false);
  expect(isUnencrypted('не адрес')).toBe(false);
});
