import {
  formatDayTitle,
  formatFullDate,
  formatShortDate,
  isSameDay,
  parseTimestamp,
  parseWallClock,
} from './date';

const now = new Date(2026, 10, 18, 15, 0);

describe('formatShortDate', () => {
  it.each([
    [new Date(2026, 10, 18, 14, 59, 30), 'сейчас'],
    [new Date(2026, 10, 18, 14, 55), '5 мин'],
    [new Date(2026, 10, 18, 9, 5), '09:05'],
    [new Date(2026, 10, 18, 16, 0), '16:00'],
    [new Date(2026, 10, 17, 23, 0), 'вчера'],
    [new Date(2026, 2, 8, 12, 0), '8 марта'],
    [new Date(2025, 10, 17, 12, 0), '17.11.2025'],
  ])('%s → %s', (date, expected) => {
    expect(formatShortDate(date, now)).toBe(expected);
  });
});

describe('formatFullDate', () => {
  it.each([
    [new Date(2026, 10, 18, 14, 5), 'сегодня в 14:05'],
    [new Date(2026, 10, 17, 14, 5), 'вчера в 14:05'],
    [new Date(2026, 10, 2, 9, 30), '2 ноября в 09:30'],
    [new Date(2025, 10, 2, 9, 30), '2 ноября 2025 в 09:30'],
  ])('%s → %s', (date, expected) => {
    expect(formatFullDate(date, now)).toBe(expected);
  });
});

describe('formatDayTitle', () => {
  it.each([
    [new Date(2026, 10, 18), 'Сегодня, 18 ноября'],
    [new Date(2026, 10, 19), 'Завтра, 19 ноября'],
    [new Date(2026, 10, 20), 'Пятница, 20 ноября'],
  ])('%s → %s', (date, expected) => {
    expect(formatDayTitle(date, now)).toBe(expected);
  });
});

it('без now берёт текущее время', () => {
  const today = new Date();
  expect(formatShortDate(today)).toBe('сейчас');
  expect(formatFullDate(today)).toMatch(/^сегодня/);
  expect(formatDayTitle(today)).toMatch(/^Сегодня/);
});

it('parseTimestamp понимает наносекунды из Go и отбрасывает мусор', () => {
  expect(parseTimestamp('2026-11-16T10:00:00.123456789+03:00')?.toISOString()).toBe(
    '2026-11-16T07:00:00.123Z',
  );
  expect(parseTimestamp('вчера')).toBeNull();
});

it('parseWallClock читает время владельца как местное', () => {
  expect(parseWallClock('2026-11-17 15:30')).toEqual(new Date(2026, 10, 17, 15, 30));
  expect(parseWallClock('')).toBeNull();
});

it('isSameDay сравнивает дни, а не время', () => {
  expect(isSameDay(new Date(2026, 10, 18, 1), new Date(2026, 10, 18, 23))).toBe(true);
  expect(isSameDay(new Date(2026, 10, 18, 23), new Date(2026, 10, 19, 1))).toBe(false);
});
