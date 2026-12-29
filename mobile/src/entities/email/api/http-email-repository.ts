import { JsonObject, type HttpClient } from '@/shared/api';
import { EMAILS_LIMIT } from '@/shared/config';
import { parseTimestamp, parseWallClock } from '@/shared/lib/date';

import {
  EMAIL_STATUSES,
  type CalendarState,
  type Email,
  type EmailAction,
  type EmailStatus,
  type Meeting,
} from '../model/email';
import type { EmailRepository } from '../model/email-repository';

const actionPath: Record<EmailAction, string> = {
  confirm: 'confirm',
  reject: 'reject',
  redraft: 'redraft',
  send: 'send',
  skip: 'skip',
  markNotSpam: 'not_spam',
  addToCalendar: 'calendar',
};

function toStatus(value: string): EmailStatus {
  return EMAIL_STATUSES.find((status) => status === value) ?? 'unknown';
}

function toMeeting(json: JsonObject): Meeting | null {
  const start = parseWallClock(json.string('meeting_start'));
  if (!start) return null;
  return {
    title: json.string('meeting_title') || 'Встреча',
    start,
    end: parseWallClock(json.string('meeting_end')),
  };
}

function toCalendarState(eventId: string, meeting: Meeting | null): CalendarState {
  if (eventId === 'adding') return 'adding';
  if (eventId !== '') return 'added';
  return meeting ? 'available' : 'none';
}

function toEmail(json: JsonObject): Email {
  const meeting = toMeeting(json);
  return {
    uid: json.requiredNumber('uid'),
    from: json.string('from'),
    subject: json.string('subject') || '(без темы)',
    body: json.string('body').trim(),
    receivedAt: parseTimestamp(json.string('received_at')),
    isUrgent: json.string('urgency') === 'высокая',
    suggestedAction: json.string('suggested_action'),
    status: toStatus(json.string('status')),
    draft: json.string('draft'),
    isSuspicious: json.boolean('suspicious'),
    suspicionReason: json.string('suspicion_reason'),
    meeting,
    calendarNote: json.string('calendar_note'),
    calendarState: toCalendarState(json.string('calendar_event_id'), meeting),
  };
}

export class HttpEmailRepository implements EmailRepository {
  private readonly http: HttpClient;

  constructor(http: HttpClient) {
    this.http = http;
  }

  async list(signal?: AbortSignal): Promise<Email[]> {
    const data = await this.http.get(`/api/emails?limit=${String(EMAILS_LIMIT)}`, { signal });
    return JsonObject.list(data).map(toEmail);
  }

  async get(uid: number, signal?: AbortSignal): Promise<Email> {
    return toEmail(JsonObject.from(await this.http.get(`/api/emails/${String(uid)}`, { signal })));
  }

  async perform(uid: number, action: EmailAction): Promise<Email> {
    const path = `/api/emails/${String(uid)}/${actionPath[action]}`;
    return toEmail(JsonObject.from(await this.http.post(path)));
  }

  async saveDraft(uid: number, text: string): Promise<Email> {
    const path = `/api/emails/${String(uid)}/draft`;
    return toEmail(JsonObject.from(await this.http.post(path, { body: { draft: text } })));
  }
}
