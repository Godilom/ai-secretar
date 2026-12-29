import { AppError } from '@/shared/lib/app-error';

const ADDRESS = /^(?:(https?):\/\/)?(\[[0-9a-f:]+\]|[^\s/:?#@]+)(:\d{1,5})?(\/[^\s?#]*)?$/i;

const isLoopback = (host: string) =>
  host === 'localhost' || host === '[::1]' || /^127(\.\d{1,3}){3}$/.test(host);

/** Адрес, который не выходит в интернет: сам телефон, домашняя сеть, Tailscale, имя без точек */
function isLocal(host: string): boolean {
  if (isLoopback(host)) return true;

  // Ровно четыре числа: «10.evil.com» — это сайт, а не домашняя сеть
  const ip = /^(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}$/.exec(host);
  if (ip) {
    const [a, b] = [Number(ip[1]), Number(ip[2])];
    return (
      a === 10 ||
      (a === 192 && b === 168) ||
      (a === 169 && b === 254) ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 100 && b >= 64 && b <= 127)
    );
  }
  // Имя с цифры не берём: «134744072» — это тоже IP, и он внешний
  return /^[a-z][a-z0-9-]*(\.local)?$/.test(host);
}

/**
 * «192.168.0.10:8080/» → «http://192.168.0.10:8080», «secretary.ru» → «https://secretary.ru».
 * Пароль и письма по открытому http пускаем только внутри своей сети.
 */
export function normalizeServerUrl(input: string): string {
  const match = ADDRESS.exec(input.trim());
  const host = match?.[2]?.toLowerCase();
  if (!match || !host) {
    throw new AppError('validation', 'Непонятный адрес сервера. Пример: http://192.168.0.10:8080');
  }

  const scheme = match[1]?.toLowerCase() ?? (isLocal(host) ? 'http' : 'https');
  if (scheme === 'http' && !isLocal(host)) {
    throw new AppError(
      'validation',
      'Через интернет — только https: по http пароль и письма видны посторонним',
    );
  }
  const path = (match[4] ?? '').replace(/\/+$/, '');
  return `${scheme}://${host}${match[3] ?? ''}${path}`;
}

/** Данные пойдут по сети без шифрования. Сам телефон не в счёт */
export function isUnencrypted(url: string): boolean {
  const [, scheme, host] = ADDRESS.exec(url) ?? [];
  return scheme === 'http' && host !== undefined && !isLoopback(host);
}
