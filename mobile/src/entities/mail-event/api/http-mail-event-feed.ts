import { JsonObject, type HttpClient } from '@/shared/api';
import { EVENTS_TIMEOUT_MS } from '@/shared/config';

import type { MailEvent, MailEventFeed } from '../model/mail-event';

function toEvent(json: JsonObject): MailEvent {
  return {
    id: json.requiredNumber('id'),
    uid: json.requiredNumber('uid') || null,
    from: json.string('from'),
    subject: json.string('subject'),
    text: json.string('text'),
    isImportant: json.boolean('important'),
  };
}

export class HttpMailEventFeed implements MailEventFeed {
  private readonly http: HttpClient;

  constructor(http: HttpClient) {
    this.http = http;
  }

  async latestId(signal: AbortSignal): Promise<number> {
    return JsonObject.from(await this.http.get('/api/events', { signal })).requiredNumber(
      'last_id',
    );
  }

  async after(afterId: number, signal: AbortSignal) {
    const json = JsonObject.from(
      await this.http.get(`/api/events?after=${String(afterId)}`, {
        signal,
        timeoutMs: EVENTS_TIMEOUT_MS,
      }),
    );
    return { events: json.list('events').map(toEvent), lastId: json.requiredNumber('last_id') };
  }
}
