import { isAppError } from '@/shared/lib/app-error';

import type { MailEvent, MailEventFeed } from './mail-event';

const RETRY_MS = 5_000;
/** Пустой ответ быстрее этого — сервер почему-то не ждёт, и без паузы мы бы его задолбили */
const MIN_WAIT_MS = 1_000;

export interface LiveUpdatesHandlers {
  onEvents: (events: MailEvent[]) => void;
  /** Шлюз перезапускался, часть событий могла потеряться — перечитать всё */
  onResync: () => void;
}

/**
 * Слушает ленту событий: «что нового после N?» → ответ сразу или в течение 25 секунд → снова.
 *
 * В обычной работе таймеров нет намеренно: на Android они замирают, когда приложение свёрнуто,
 * а ответы сети приходят. Таймер нужен только для паузы после ошибки, и wake() её прерывает.
 */
export class LiveUpdates {
  private readonly feed: MailEventFeed;
  private readonly handlers: LiveUpdatesHandlers;
  private controller: AbortController | null = null;
  private endPause: (() => void) | null = null;

  constructor(feed: MailEventFeed, handlers: LiveUpdatesHandlers) {
    this.feed = feed;
    this.handlers = handlers;
  }

  start(): void {
    if (this.controller) return;
    this.controller = new AbortController();
    void this.listen(this.controller.signal);
  }

  stop(): void {
    this.controller?.abort();
    this.controller = null;
    this.wake();
  }

  /** Не досиживать паузу после ошибки: приложение снова на экране */
  wake(): void {
    this.endPause?.();
  }

  private async listen(signal: AbortSignal): Promise<void> {
    let cursor: number | null = null;

    while (!signal.aborted) {
      try {
        if (cursor === null) {
          cursor = await this.feed.latestId(signal);
          continue;
        }
        const startedAt = Date.now();
        const { events, lastId } = await this.feed.after(cursor, signal);
        // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- stop() мог сработать во время await
        if (signal.aborted) return;

        const wasRestarted = lastId < cursor;
        cursor = lastId;
        if (wasRestarted) this.handlers.onResync();
        if (events.length > 0) this.handlers.onEvents(events);
        else if (Date.now() - startedAt < MIN_WAIT_MS) await this.pause(MIN_WAIT_MS);
      } catch (error) {
        // Сессия закончилась — приложение само покажет вход
        if (isAppError(error, 'unauthorized')) return;
        // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- stop() мог сработать во время await
        if (!signal.aborted) await this.pause(RETRY_MS);
      }
    }
  }

  private pause(ms: number): Promise<void> {
    return new Promise((resolve) => {
      const timer = setTimeout(resolve, ms);
      this.endPause = () => {
        clearTimeout(timer);
        this.endPause = null;
        resolve();
      };
    });
  }
}
