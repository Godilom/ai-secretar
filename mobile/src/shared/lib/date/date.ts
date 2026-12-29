const MONTHS_SHORT = [
  'янв',
  'февр',
  'марта',
  'апр',
  'мая',
  'июня',
  'июля',
  'авг',
  'сент',
  'окт',
  'нояб',
  'дек',
] as const;

const MONTHS = [
  'января',
  'февраля',
  'марта',
  'апреля',
  'мая',
  'июня',
  'июля',
  'августа',
  'сентября',
  'октября',
  'ноября',
  'декабря',
] as const;

const WEEKDAYS = [
  'Воскресенье',
  'Понедельник',
  'Вторник',
  'Среда',
  'Четверг',
  'Пятница',
  'Суббота',
] as const;

const MINUTE_MS = 60_000;
const DAY_MS = 24 * 60 * MINUTE_MS;

const two = (n: number) => String(n).padStart(2, '0');

/** Номер календарного дня. Через UTC — чтобы перевод часов не сдвигал счёт дней */
const dayNumber = (d: Date) => Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / DAY_MS;

const dayAndMonth = (d: Date) => `${String(d.getDate())} ${MONTHS[d.getMonth()] ?? ''}`;

const validOrNull = (d: Date) => (Number.isNaN(d.getTime()) ? null : d);

/**
 * «2026-11-16T10:00:00.123456789+03:00» → Date.
 * Go пишет до 9 знаков после секунд, а в JS гарантированы только 3 — лишние отрезаем.
 */
export function parseTimestamp(value: string): Date | null {
  return validOrNull(new Date(value.replace(/(\.\d{3})\d+/, '$1')));
}

/** «2026-11-17 15:00» (время владельца, без часового пояса) → Date */
export function parseWallClock(value: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2}) (\d{2}):(\d{2})$/.exec(value);
  if (!m) return null;
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]));
}

export function formatTime(d: Date): string {
  return `${two(d.getHours())}:${two(d.getMinutes())}`;
}

/** Для списка писем: «сейчас», «12 мин», «14:05», «вчера», «17 нояб», «17.11.2025» */
export function formatShortDate(d: Date, now: Date = new Date()): string {
  const minutes = Math.floor((now.getTime() - d.getTime()) / MINUTE_MS);
  if (minutes === 0) return 'сейчас';
  if (minutes > 0 && minutes < 60) return `${String(minutes)} мин`;

  const days = dayNumber(now) - dayNumber(d);
  if (days === 0) return formatTime(d);
  if (days === 1) return 'вчера';
  if (d.getFullYear() === now.getFullYear()) {
    return `${String(d.getDate())} ${MONTHS_SHORT[d.getMonth()] ?? ''}`;
  }
  return `${two(d.getDate())}.${two(d.getMonth() + 1)}.${String(d.getFullYear())}`;
}

/** Для экрана письма: «сегодня в 14:05», «17 ноября в 09:30» */
export function formatFullDate(d: Date, now: Date = new Date()): string {
  const days = dayNumber(now) - dayNumber(d);
  const year = d.getFullYear() === now.getFullYear() ? '' : ` ${String(d.getFullYear())}`;
  const day = days === 0 ? 'сегодня' : days === 1 ? 'вчера' : dayAndMonth(d) + year;
  return `${day} в ${formatTime(d)}`;
}

/** Заголовок дня: «Сегодня, 18 ноября», «Завтра, 19 ноября», «Пятница, 20 ноября» */
export function formatDayTitle(d: Date, now: Date = new Date()): string {
  const days = dayNumber(d) - dayNumber(now);
  const name = days === 0 ? 'Сегодня' : days === 1 ? 'Завтра' : (WEEKDAYS[d.getDay()] ?? '');
  return `${name}, ${dayAndMonth(d)}`;
}

export function isSameDay(a: Date, b: Date): boolean {
  return dayNumber(a) === dayNumber(b);
}
