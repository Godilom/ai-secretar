/**
 * Имитация Go-шлюза в памяти: те же адреса, коды, тексты ошибок и смены статусов.
 * На ней работают демо-режим приложения, тесты (tests/) и сервер для разработки (npm run mock).
 *
 * Источник правды — go-gateway: api.go, api_actions.go, actions.go, auth.go, events.go.
 * Поменялся контракт там — поменяй и здесь.
 */

export interface GatewayEmail {
  uid: number;
  from: string;
  subject: string;
  body: string;
  received_at: string;
  urgency: string;
  requires_confirmation: boolean;
  suggested_action: string;
  status: string;
  draft: string;
  suspicious: boolean;
  suspicion_reason: string;
  meeting_title: string;
  meeting_start: string;
  meeting_end: string;
  calendar_note: string;
  calendar_event_id: string;
}

export interface GatewayRequest {
  method: string;
  /** Путь с параметрами: /api/emails?limit=100 */
  path: string;
  token: string | null;
  body: string;
}

export interface GatewayResponse {
  status: number;
  /** undefined — пустое тело, как у 204 */
  body?: unknown;
}

interface GatewayEvent {
  id: number;
  type: string;
  uid: number;
  from: string;
  subject: string;
  status: string;
  text: string;
  important: boolean;
}

interface CalendarItem {
  id: string;
  title: string;
  start: string;
  end: string;
}

const EVENTS_WAIT_MS = 25_000;
const MAX_LOGIN_FAILS = 5;

/** Действие → в какой статус переводит и из каких пускает */
const transitions: Record<string, { to: string; from: string[]; code: number }> = {
  confirm: { to: 'drafting', from: ['pending'], code: 202 },
  reject: { to: 'rejected', from: ['pending'], code: 200 },
  redraft: { to: 'drafting', from: ['draft_ready', 'draft_failed'], code: 202 },
  send: { to: 'sending', from: ['draft_ready'], code: 202 },
  skip: { to: 'skipped', from: ['draft_ready', 'draft_failed'], code: 200 },
  not_spam: { to: 'pending', from: ['spam'], code: 200 },
};

const fail = (status: number, error: string, extra: object = {}): GatewayResponse => ({
  status,
  body: { error, ...extra },
});

export class GatewayEmulator {
  readonly user = { login: 'daniyal', password: 'secret-password' };
  /** Журнал запросов для проверок: «POST /api/emails/7/send» */
  readonly requests: string[] = [];
  readonly tokens = new Set<string>();
  calendar: CalendarItem[] | null = [];

  /** Сколько «думает» агент и отправляется письмо */
  workMs = 1_500;
  agentFails = false;
  /** Демо: любая сохранённая сессия действительна */
  acceptsAnyToken = false;
  mailerFails = false;
  calendarFails = false;

  private readonly emails = new Map<number, GatewayEmail>();
  private events: GatewayEvent[] = [];
  private lastEventId = 0;
  private waiters = new Set<() => void>();
  private loginFails = 0;

  add(email: Partial<GatewayEmail> & Pick<GatewayEmail, 'uid'>): GatewayEmail {
    const full: GatewayEmail = {
      from: 'friend@mail.ru',
      subject: 'Тема',
      body: 'Текст',
      received_at: new Date().toISOString(),
      urgency: 'средняя',
      requires_confirmation: true,
      suggested_action: '',
      status: 'pending',
      draft: '',
      suspicious: false,
      suspicion_reason: '',
      meeting_title: '',
      meeting_start: '',
      meeting_end: '',
      calendar_note: '',
      calendar_event_id: '',
      ...email,
    };
    this.emails.set(full.uid, full);
    return full;
  }

  email(uid: number): GatewayEmail {
    const email = this.emails.get(uid);
    if (!email) throw new Error(`Нет письма ${String(uid)}`);
    return email;
  }

  /** Пришло новое письмо: сохранили и сообщили в ленту */
  receive(email: Partial<GatewayEmail> & Pick<GatewayEmail, 'uid'>): void {
    const saved = this.add(email);
    const text = saved.suspicious
      ? '🚨 Подозрительное письмо'
      : saved.urgency === 'высокая'
        ? '⚡ Срочное письмо'
        : 'Новое письмо';
    this.publish(saved, 'new_email', text, true);
  }

  publish(email: GatewayEmail | null, type: string, text: string, important: boolean): void {
    this.events.push({
      id: ++this.lastEventId,
      type,
      uid: email?.uid ?? 0,
      from: email?.from ?? '',
      subject: email?.subject ?? '',
      status: email?.status ?? '',
      text,
      important,
    });
    this.wakeAll();
  }

  /** Шлюз перезапустили: лента начинается заново */
  restart(): void {
    this.events = [];
    this.lastEventId = 0;
    this.wakeAll();
  }

  async handle({ method, path, token, body }: GatewayRequest): Promise<GatewayResponse> {
    const url = new URL(path, 'http://gateway');
    this.requests.push(`${method} ${url.pathname}`);
    const route = `${method} ${url.pathname}`;

    if (route === 'GET /api/health') return { status: 200, body: { status: 'ok' } };
    if (route === 'POST /api/login') return this.login(body);
    if (token === null || !(this.acceptsAnyToken || this.tokens.has(token))) {
      return fail(401, 'нужно войти: POST /api/login');
    }

    switch (route) {
      case 'POST /api/logout':
        this.tokens.delete(token);
        return { status: 204 };
      case 'GET /api/me':
        return { status: 200, body: { login: this.user.login } };
      case 'GET /api/emails':
        return { status: 200, body: this.list(Number(url.searchParams.get('limit') ?? 50)) };
      case 'GET /api/events':
        return this.waitForEvents(url.searchParams.get('after'));
      case 'GET /api/calendar':
        return this.listCalendar();
    }

    const match = /^\/api\/emails\/(\d+)(?:\/(\w+))?$/.exec(url.pathname);
    const email = match && this.emails.get(Number(match[1]));
    if (!match) return fail(404, 'нет такого адреса');
    if (!email) return fail(404, 'письмо не найдено');
    if (method === 'GET') return { status: 200, body: { ...email } };
    return this.act(email, match[2] ?? '', body);
  }

  private login(body: string): GatewayResponse {
    const { login, password } = JSON.parse(body) as { login: string; password: string };
    if (this.loginFails >= MAX_LOGIN_FAILS) {
      return fail(429, 'слишком много неудачных попыток — подожди 15 минут');
    }
    if (login !== this.user.login || password !== this.user.password) {
      this.loginFails++;
      return fail(401, 'неверный логин или пароль');
    }
    this.loginFails = 0;
    const token = `token-${String(this.tokens.size + 1)}`;
    this.tokens.add(token);
    return { status: 200, body: { token, login, expires_at: '2027-01-01T00:00:00Z' } };
  }

  private list(limit: number): GatewayEmail[] {
    return [...this.emails.values()]
      .sort((a, b) => b.received_at.localeCompare(a.received_at))
      .slice(0, limit)
      .map((email) => ({ ...email }));
  }

  private act(email: GatewayEmail, action: string, body: string): GatewayResponse {
    if (action === 'draft') return this.editDraft(email, body);
    if (action === 'calendar') return this.addToCalendar(email);

    const transition = transitions[action];
    if (!transition) return fail(404, 'нет такого действия');
    if (!transition.from.includes(email.status)) return this.wrongStatus(email);

    this.setStatus(email, transition.to);
    if (transition.to === 'drafting')
      this.later(() => {
        this.finishDraft(email);
      });
    if (transition.to === 'sending')
      this.later(() => {
        this.finishSending(email);
      });
    return { status: transition.code, body: { ...email } };
  }

  private editDraft(email: GatewayEmail, body: string): GatewayResponse {
    const text = (JSON.parse(body) as { draft: string }).draft.trim();
    if (text === '' || Array.from(text).length > 5000) {
      return fail(400, 'черновик пустой или длиннее 5000 символов');
    }
    if (email.status !== 'draft_ready') return this.wrongStatus(email);
    email.draft = text;
    this.publish(email, 'status', '', false);
    return { status: 200, body: { ...email } };
  }

  private addToCalendar(email: GatewayEmail): GatewayResponse {
    if (!this.calendar) {
      return fail(503, 'календарь (нет CALENDAR_API_KEY в .env) не настроен(а)');
    }
    if (email.meeting_start === '') return fail(409, 'в письме нет встречи с временем');
    if (email.calendar_event_id !== '') return fail(409, 'уже в календаре');

    // Как в Go: письмо в ответе прочитано до пометки «adding»
    const answer = { ...email };
    email.calendar_event_id = 'adding';
    this.later(() => {
      if (this.calendarFails) {
        email.calendar_event_id = '';
        this.publish(email, 'calendar_failed', 'Не удалось добавить в календарь', true);
        return;
      }
      email.calendar_event_id = `event-${String(email.uid)}`;
      this.calendar?.push({
        id: email.calendar_event_id,
        title: email.meeting_title,
        start: email.meeting_start,
        end: email.meeting_end,
      });
      this.publish(email, 'calendar_added', '📅 Добавлено в календарь', false);
    });
    return { status: 202, body: answer };
  }

  private finishDraft(email: GatewayEmail): void {
    if (this.agentFails) {
      email.status = 'draft_failed';
      this.publish(email, 'draft_failed', 'Черновик не получился — можно повторить', true);
      return;
    }
    email.draft =
      email.draft === '' ? 'Привет! Давай, мне подходит.' : `${email.draft} (вариант 2)`;
    email.status = 'draft_ready';
    this.publish(email, 'draft_ready', '✍️ Черновик готов — можно отправлять', true);
  }

  private finishSending(email: GatewayEmail): void {
    if (this.mailerFails) {
      email.status = 'draft_ready';
      this.publish(email, 'send_failed', 'Не удалось отправить ответ — попробуй ещё раз', true);
      return;
    }
    email.status = 'sent';
    this.publish(email, 'sent', '📤 Ответ отправлен', false);
  }

  private setStatus(email: GatewayEmail, status: string): void {
    email.status = status;
    this.publish(email, 'status', '', false);
  }

  private wrongStatus({ status }: GatewayEmail): GatewayResponse {
    return fail(409, `сейчас нельзя: письмо в статусе ${status}`, { status });
  }

  private listCalendar(): GatewayResponse {
    if (!this.calendar) {
      return fail(503, 'календарь (нет CALENDAR_API_KEY в .env) не настроен(а)');
    }
    return { status: 200, body: { from: '', to: '', events: this.calendar } };
  }

  private async waitForEvents(afterParam: string | null): Promise<GatewayResponse> {
    if (afterParam === null) {
      return { status: 200, body: { events: [], last_id: this.lastEventId } };
    }
    const after = Number(afterParam);
    const fresh = () => this.events.filter((event) => event.id > after);
    if (fresh().length === 0 && after <= this.lastEventId) await this.nextEvent();
    return { status: 200, body: { events: fresh(), last_id: this.lastEventId } };
  }

  private nextEvent(): Promise<void> {
    return new Promise((resolve) => {
      const finish = () => {
        clearTimeout(timer);
        this.waiters.delete(finish);
        resolve();
      };
      const timer = setTimeout(finish, EVENTS_WAIT_MS);
      this.waiters.add(finish);
    });
  }

  private wakeAll(): void {
    [...this.waiters].forEach((wake) => {
      wake();
    });
  }

  private later(work: () => void): void {
    setTimeout(work, this.workMs);
  }
}
