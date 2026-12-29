import type { GatewayEmulator } from './gateway-emulator';

const MINUTE = 60_000;

const ago = (minutes: number) => new Date(Date.now() - minutes * MINUTE).toISOString();
const two = (n: number) => String(n).padStart(2, '0');

/** «2026-11-17 15:00» через столько-то дней — в таком виде время отдаёт шлюз */
function dayAhead(days: number, time: string): string {
  const d = new Date();
  d.setDate(d.getDate() + days);
  return `${String(d.getFullYear())}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${time}`;
}

/** Выдуманная почта: по письму на каждую ситуацию, которую умеет приложение */
export function fillDemoMailbox(gateway: GatewayEmulator): void {
  gateway.calendar = [
    { id: 'e1', title: 'Планёрка', start: dayAhead(0, '10:00'), end: dayAhead(0, '10:30') },
    { id: 'e2', title: 'Стоматолог', start: dayAhead(1, '18:00'), end: dayAhead(1, '19:00') },
  ];

  gateway.add({
    uid: 101,
    from: 'Анна Смирнова <anna@company.example>',
    subject: 'Созвон по проекту',
    body: 'Добрый день!\n\nДавайте созвонимся завтра в 15:00 и обсудим сроки. Удобно ли вам?',
    received_at: ago(4),
    urgency: 'высокая',
    suggested_action: 'Подтвердить созвон или предложить другое время.',
  });
  gateway.add({
    uid: 102,
    from: 'misha@mail.example',
    subject: 'Кино',
    body: 'погнали послезавтра в кино в 19:00?',
    received_at: ago(50),
    suggested_action: 'Ответить другу.',
    status: 'draft_ready',
    draft: 'Привет! Давай, в 19:00 мне удобно.',
    meeting_title: 'Кино с Мишей',
    meeting_start: dayAhead(2, '19:00'),
    meeting_end: dayAhead(2, '21:00'),
    calendar_note: 'Календарь: послезавтра в 19:00 — СВОБОДНО.',
  });
  gateway.add({
    uid: 103,
    from: 'security@bank-verify.example',
    subject: 'Ваш аккаунт будет заблокирован',
    body: 'Чтобы избежать блокировки, срочно введите данные карты по ссылке.',
    received_at: ago(180),
    suspicious: true,
    suspicion_reason: 'просят пароль, код или данные карты; давят срочностью',
    suggested_action: 'Ничего не делать.',
  });
  gateway.add({
    uid: 104,
    from: 'Кадры <hr@company.example>',
    subject: 'График отпусков',
    body: 'Пришлите, пожалуйста, желаемые даты отпуска до пятницы.',
    received_at: ago(60 * 26),
    status: 'draft_failed',
  });
  gateway.add({
    uid: 105,
    from: 'director@firma.example',
    subject: 'Презентация',
    body: 'Когда пришлёте презентацию?',
    received_at: ago(60 * 50),
    status: 'sent',
    draft: 'Здравствуйте! Уточню и сегодня напишу точный срок.',
  });
  gateway.add({
    uid: 106,
    from: 'bomber@evil.example',
    subject: 'Письмо №42',
    body: 'купи купи купи',
    received_at: ago(60 * 72),
    urgency: 'низкая',
    status: 'spam',
    suspicious: true,
    suspicion_reason: 'похоже на бомбер: 42 писем за час с одного адреса',
  });
}

/** Письмо, которое «приходит», пока приложение открыто */
export function receiveDemoEmail(gateway: GatewayEmulator, uid: number): void {
  gateway.receive({
    uid,
    from: 'Олег Иванов <oleg@company.example>',
    subject: 'Можно перенести встречу?',
    body: 'Привет! Не успеваю к десяти, давай в полдень?',
    received_at: new Date().toISOString(),
    urgency: 'высокая',
    suggested_action: 'Согласиться или предложить другое время.',
  });
}
