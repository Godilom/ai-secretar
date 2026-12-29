import { JsonObject, type HttpClient } from '@/shared/api';
import { CALENDAR_TIMEOUT_MS } from '@/shared/config';
import { parseWallClock } from '@/shared/lib/date';

import type { CalendarEvent, CalendarRepository } from '../model/calendar-event';

function toEvents(json: JsonObject): CalendarEvent[] {
  const start = parseWallClock(json.string('start'));
  if (!start) return []; // без времени событие некуда поставить
  return [
    {
      id: json.string('id'),
      title: json.string('title') || '(без названия)',
      start,
      end: parseWallClock(json.string('end')),
    },
  ];
}

export class HttpCalendarRepository implements CalendarRepository {
  private readonly http: HttpClient;

  constructor(http: HttpClient) {
    this.http = http;
  }

  async upcoming(signal?: AbortSignal): Promise<CalendarEvent[]> {
    const data = await this.http.get('/api/calendar', { signal, timeoutMs: CALENDAR_TIMEOUT_MS });
    return JsonObject.from(data).list('events').flatMap(toEvents);
  }
}
