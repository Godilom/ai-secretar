import { HttpCalendarRepository, type CalendarRepository } from '@/entities/calendar-event';
import { HttpEmailRepository, type EmailRepository } from '@/entities/email';
import { HttpMailEventFeed, type MailEventFeed } from '@/entities/mail-event';
import { DeviceSessionStorage, HttpAuthGateway, SessionService } from '@/entities/session';
import { HttpClient, ServerConnection, type FetchFn } from '@/shared/api';
import { DEFAULT_SERVER_URL } from '@/shared/config';
import { createNotifier, type Notifier } from '@/shared/lib/notifier';
import { secureStorage, type KeyValueStorage } from '@/shared/lib/storage';

import { withDemo } from '../demo/demo-fetch';

export interface Dependencies {
  session: SessionService;
  emails: EmailRepository;
  calendar: CalendarRepository;
  events: MailEventFeed;
  notifier: Notifier;
}

/** То, чем приложение соприкасается с внешним миром. В тестах подменяется */
export interface Platform {
  fetchFn?: FetchFn;
  storage?: KeyValueStorage;
  notifier?: Notifier;
}

/** Единственное место, где интерфейсы встречаются с реализациями */
export function createDependencies({
  fetchFn = (url, init) => fetch(url, init),
  storage,
  notifier,
}: Platform = {}): Dependencies {
  const connection = new ServerConnection(DEFAULT_SERVER_URL);
  const http = new HttpClient(connection, withDemo(fetchFn));
  return {
    session: new SessionService(
      new HttpAuthGateway(http),
      new DeviceSessionStorage(storage ?? secureStorage),
      connection,
    ),
    emails: new HttpEmailRepository(http),
    calendar: new HttpCalendarRepository(http),
    events: new HttpMailEventFeed(http),
    notifier: notifier ?? createNotifier(),
  };
}
