import { AppError } from '@/shared/lib/app-error';

import { LiveUpdates } from './live-updates';
import type { MailEvent, MailEventFeed } from './mail-event';

const event = (id: number): MailEvent => ({
  id,
  uid: 7,
  from: 'a@b.ru',
  subject: 'Тема',
  text: 'Новое письмо',
  isImportant: true,
});

type Answer = Awaited<ReturnType<MailEventFeed['after']>> | Error;

/** Лента, ответы которой выдаёт тест */
function setup() {
  const asked: number[] = [];
  let reply: ((answer: Answer) => void) | null = null;
  const feed = {
    latestId: jest.fn(() => Promise.resolve(10)),
    after: jest.fn(
      (afterId: number) =>
        new Promise<Exclude<Answer, Error>>((resolve, reject) => {
          asked.push(afterId);
          reply = (answer) => {
            if (answer instanceof Error) reject(answer);
            else resolve(answer);
          };
        }),
    ),
  };
  const handlers = { onEvents: jest.fn(), onResync: jest.fn() };
  const live = new LiveUpdates(feed, handlers);
  const flush = () => jest.advanceTimersByTimeAsync(0);
  return {
    asked,
    feed,
    handlers,
    live,
    flush,
    answer: async (value: Answer) => {
      reply?.(value);
      await flush();
    },
  };
}

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

it('начинает с последнего события и идёт дальше без пауз', async () => {
  const { answer, asked, flush, handlers, live } = setup();
  live.start();
  live.start(); // второй запуск ничего не меняет
  await flush();
  expect(asked).toEqual([10]);

  await answer({ events: [event(11), event(12)], lastId: 12 });
  expect(handlers.onEvents).toHaveBeenCalledWith([event(11), event(12)]);
  // Таймеров нет: в фоне на Android они бы замерли, и лента остановилась бы
  expect(jest.getTimerCount()).toBe(0);
  expect(asked).toEqual([10, 12]);
  live.stop();
});

it('пустой ответ после ожидания — сразу спрашивает снова', async () => {
  const { answer, asked, flush, live } = setup();
  live.start();
  await flush();
  await jest.advanceTimersByTimeAsync(25_000);
  await answer({ events: [], lastId: 10 });
  expect(asked).toEqual([10, 10]);
  live.stop();
});

it('пустой ответ мгновенно — делает паузу, чтобы не долбить сервер', async () => {
  const { answer, asked, flush, live } = setup();
  live.start();
  await flush();
  await answer({ events: [], lastId: 10 });
  expect(asked).toHaveLength(1);
  await jest.advanceTimersByTimeAsync(1_000);
  expect(asked).toHaveLength(2);
  live.stop();
});

it('шлюз перезапустили — просит перечитать всё', async () => {
  const { answer, asked, flush, handlers, live } = setup();
  live.start();
  await flush();
  await answer({ events: [], lastId: 2 });
  expect(handlers.onResync).toHaveBeenCalledTimes(1);
  await jest.advanceTimersByTimeAsync(1_000);
  expect(asked).toEqual([10, 2]);
  live.stop();
});

it('после ошибки ждёт 5 секунд и продолжает с того же места', async () => {
  const { answer, asked, flush, live } = setup();
  live.start();
  await flush();
  await answer(new AppError('network', 'нет связи'));
  await jest.advanceTimersByTimeAsync(4_999);
  expect(asked).toHaveLength(1);
  await jest.advanceTimersByTimeAsync(1);
  expect(asked).toEqual([10, 10]);
  live.stop();
});

it('wake прерывает паузу: приложение вернулось на экран', async () => {
  const { answer, asked, flush, live } = setup();
  live.wake(); // без паузы ничего не делает
  live.start();
  await flush();
  await answer(new AppError('network', 'нет связи'));
  live.wake();
  await flush();
  expect(asked).toHaveLength(2);
  live.stop();
});

it('сессия закончилась — больше не спрашивает', async () => {
  const { answer, asked, flush, live } = setup();
  live.start();
  await flush();
  await answer(new AppError('unauthorized', 'нужно войти'));
  await jest.advanceTimersByTimeAsync(60_000);
  expect(asked).toHaveLength(1);
});

it('после stop ответы не доставляются, а запрос отменяется', async () => {
  const { answer, asked, feed, flush, handlers, live } = setup();
  live.start();
  await flush();
  const signal = (feed.after.mock.calls[0] as unknown as [number, AbortSignal])[1];
  live.stop();
  expect(signal.aborted).toBe(true);
  await answer({ events: [event(11)], lastId: 11 });
  expect(handlers.onEvents).not.toHaveBeenCalled();
  expect(asked).toHaveLength(1);
});

it('ошибка из-за stop не запускает повтор', async () => {
  const { answer, asked, flush, live } = setup();
  live.start();
  await flush();
  live.stop();
  await answer(new AppError('cancelled', 'отменено'));
  await jest.advanceTimersByTimeAsync(10_000);
  expect(asked).toHaveLength(1);
});
