/** Событие ленты шлюза: «пришло письмо», «черновик готов», «отправлено»… */
export interface MailEvent {
  id: number;
  /** null — событие не про конкретное письмо (сводка о спаме) */
  uid: number | null;
  from: string;
  subject: string;
  /** Готовая фраза для уведомления; пусто — показывать нечего */
  text: string;
  /** Стоит показать системное уведомление, если приложение свёрнуто */
  isImportant: boolean;
}

export interface MailEventFeed {
  /** Номер последнего события: старые не нужны, слушаем с этого места */
  latestId(signal: AbortSignal): Promise<number>;
  /** Что случилось после события afterId. Если ничего — сервер держит запрос до 25 секунд */
  after(afterId: number, signal: AbortSignal): Promise<{ events: MailEvent[]; lastId: number }>;
}
