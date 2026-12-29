import { HttpClient, ServerConnection } from '@/shared/api';

import { HttpEmailRepository } from './http-email-repository';
import type { EmailAction } from '../model/email';

const full = {
  uid: 7,
  from: 'friend@mail.ru',
  subject: 'Кино',
  body: ' го в кино?\n',
  received_at: '2026-11-16T10:00:00+03:00',
  urgency: 'высокая',
  suggested_action: 'Подтвердить встречу',
  status: 'draft_ready',
  draft: 'Давай',
  suspicious: false,
  suspicion_reason: '',
  meeting_title: 'Кино с другом',
  meeting_start: '2026-11-17 15:00',
  meeting_end: '2026-11-17 16:00',
  calendar_note: 'Календарь: СВОБОДНО.',
  calendar_event_id: '',
};

function setup(answer: unknown) {
  const requests: string[] = [];
  const http = new HttpClient(new ServerConnection('http://gw'), (url, init) => {
    const body = typeof init.body === 'string' ? ` ${init.body}` : '';
    requests.push(`${init.method ?? ''} ${url.replace('http://gw', '')}${body}`);
    return Promise.resolve({
      ok: true,
      status: 200,
      text: () => Promise.resolve(JSON.stringify(answer)),
    } as Response);
  });
  return { requests, repository: new HttpEmailRepository(http) };
}

it('переводит ответ шлюза в письмо', async () => {
  const { requests, repository } = setup(full);
  await expect(repository.get(7)).resolves.toEqual({
    uid: 7,
    from: 'friend@mail.ru',
    subject: 'Кино',
    body: 'го в кино?',
    receivedAt: new Date('2026-11-16T10:00:00+03:00'),
    isUrgent: true,
    suggestedAction: 'Подтвердить встречу',
    status: 'draft_ready',
    draft: 'Давай',
    isSuspicious: false,
    suspicionReason: '',
    meeting: {
      title: 'Кино с другом',
      start: new Date(2026, 10, 17, 15, 0),
      end: new Date(2026, 10, 17, 16, 0),
    },
    calendarNote: 'Календарь: СВОБОДНО.',
    calendarState: 'available',
  });
  expect(requests).toEqual(['GET /api/emails/7']);
});

it('почти пустое письмо не роняет приложение', async () => {
  const { repository } = setup([{ uid: 1, status: 'новый_статус' }]);
  await expect(repository.list()).resolves.toEqual([
    expect.objectContaining({
      subject: '(без темы)',
      status: 'unknown',
      receivedAt: null,
      meeting: null,
      calendarState: 'none',
    }),
  ]);
});

it.each([
  ['adding', 'adding'],
  ['evt-1', 'added'],
])('calendar_event_id=%s → %s', async (id, state) => {
  const { repository } = setup({ ...full, meeting_title: '', calendar_event_id: id });
  await expect(repository.get(7)).resolves.toMatchObject({
    calendarState: state,
    meeting: { title: 'Встреча' },
  });
});

const paths: [EmailAction, string][] = [
  ['confirm', 'confirm'],
  ['reject', 'reject'],
  ['redraft', 'redraft'],
  ['send', 'send'],
  ['skip', 'skip'],
  ['markNotSpam', 'not_spam'],
  ['addToCalendar', 'calendar'],
];

it.each(paths)('действие %s идёт на /%s', async (action, path) => {
  const { requests, repository } = setup(full);
  await repository.perform(7, action);
  expect(requests).toEqual([`POST /api/emails/7/${path}`]);
});

it('список и сохранение черновика', async () => {
  const { requests, repository } = setup(full);
  await repository.saveDraft(7, 'Привет');
  expect(requests).toEqual(['POST /api/emails/7/draft {"draft":"Привет"}']);
  const list = setup([full]);
  await list.repository.list();
  expect(list.requests).toEqual(['GET /api/emails?limit=100']);
});
