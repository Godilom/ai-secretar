/**
 * Шлюз-имитация для разработки: приложение можно смотреть без почты, Ollama и Google.
 *   npm run mock     → http://127.0.0.1:8080, логин daniyal, пароль secret-password
 * Письма выдуманные. Каждые 40 секунд «приходит» новое.
 */
import { createServer } from 'node:http';

import { GatewayEmulator } from './gateway-emulator.ts';

const PORT = Number(process.env.PORT ?? 8080);
const MINUTE = 60_000;

const gateway = new GatewayEmulator();
const ago = (minutes: number) => new Date(Date.now() - minutes * MINUTE).toISOString();
const two = (n: number) => String(n).padStart(2, '0');
const dayAhead = (days: number, time: string) => {
  const d = new Date(Date.now() + days * 24 * 60 * MINUTE);
  return `${String(d.getFullYear())}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${time}`;
};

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
  subject: 'Кино в субботу',
  body: 'погнали в кино в субботу в 19:00?',
  received_at: ago(50),
  suggested_action: 'Ответить другу.',
  status: 'draft_ready',
  draft: 'Привет! Давай, в субботу в 19:00 мне удобно.',
  meeting_title: 'Кино с Мишей',
  meeting_start: dayAhead(2, '19:00'),
  meeting_end: dayAhead(2, '21:00'),
  calendar_note: 'Календарь: в субботу в 19:00 — СВОБОДНО.',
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

let nextUid = 200;
if (process.env.QUIET !== '1') {
  setInterval(() => {
    nextUid++;
    gateway.receive({
      uid: nextUid,
      from: 'Новый отправитель <new@mail.example>',
      subject: `Письмо ${String(nextUid)}`,
      body: 'Это письмо пришло, пока приложение было открыто.',
    });
  }, 40_000);
}

createServer((request, response) => {
  const chunks: Buffer[] = [];
  request.on('data', (chunk: Buffer) => chunks.push(chunk));
  request.on('end', () => {
    response.setHeader('Access-Control-Allow-Origin', '*');
    response.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type');
    if (request.method === 'OPTIONS') {
      response.writeHead(204).end();
      return;
    }
    void gateway
      .handle({
        method: request.method ?? 'GET',
        path: request.url ?? '/',
        token: request.headers.authorization?.replace(/^Bearer /, '') ?? null,
        body: Buffer.concat(chunks).toString('utf8'),
      })
      .then(({ status, body }) => {
        response.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8' });
        response.end(body === undefined ? '' : JSON.stringify(body));
      });
  });
}).listen(PORT, '0.0.0.0', () => {
  console.log(`Шлюз-имитация: http://127.0.0.1:${String(PORT)} — daniyal / secret-password`);
});
