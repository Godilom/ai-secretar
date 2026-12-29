import { groupByDay } from './calendar-event';

const event = (id: string, day: number, hour: number) => ({
  id,
  title: id,
  start: new Date(2026, 10, day, hour),
  end: null,
});

it('раскладывает события по дням и по порядку', () => {
  const days = groupByDay([event('поздно', 18, 20), event('завтра', 19, 9), event('рано', 18, 9)]);
  expect(days.map((d) => d.events.map((e) => e.id))).toEqual([['рано', 'поздно'], ['завтра']]);
});

it('пустой календарь — нет дней', () => {
  expect(groupByDay([])).toEqual([]);
});
