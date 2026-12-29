/** Адрес шлюза по умолчанию. Меняется при сборке: EXPO_PUBLIC_API_URL=https://… */
export const DEFAULT_SERVER_URL =
  (process.env.EXPO_PUBLIC_API_URL as string | undefined) ?? 'http://127.0.0.1:8080';

/** Демо-режим: по этому адресу отвечает имитация шлюза внутри приложения, в сеть ничего не уходит */
export const DEMO_SERVER_URL = 'http://demo';

export const REQUEST_TIMEOUT_MS = 15_000;
/** Шлюз сам ждёт календарь до 30 секунд — ждём чуть дольше него */
export const CALENDAR_TIMEOUT_MS = 35_000;
/** Шлюз держит запрос ленты до 25 секунд */
export const EVENTS_TIMEOUT_MS = 35_000;

export const EMAILS_LIMIT = 100;
/** Подстраховка на случай, если лента событий отвалилась */
export const INBOX_REFRESH_MS = 60_000;
/** Пока сервер пишет черновик или отправляет письмо */
export const BUSY_EMAIL_POLL_MS = 2_000;
