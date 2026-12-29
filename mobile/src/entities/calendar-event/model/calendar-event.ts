import { isSameDay } from '@/shared/lib/date';

export interface CalendarEvent {
  id: string;
  title: string;
  start: Date;
  end: Date | null;
}

export interface CalendarRepository {
  /** События с сегодняшнего дня на неделю вперёд */
  upcoming(signal?: AbortSignal): Promise<CalendarEvent[]>;
}

export interface CalendarDay {
  date: Date;
  events: CalendarEvent[];
}

/** События по дням, раньше — выше */
export function groupByDay(events: readonly CalendarEvent[]): CalendarDay[] {
  const days: CalendarDay[] = [];
  const sorted = [...events].sort((a, b) => a.start.getTime() - b.start.getTime());
  for (const event of sorted) {
    const last = days.at(-1);
    if (last && isSameDay(last.date, event.start)) last.events.push(event);
    else days.push({ date: event.start, events: [event] });
  }
  return days;
}
