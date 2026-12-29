import type { MailEvent } from '@/entities/mail-event';

import { reactionTo, uidFromNotification } from './reaction';

const event: MailEvent = {
  id: 1,
  uid: 7,
  from: 'Иван <ivan@mail.ru>',
  subject: 'Кино',
  text: 'Новое письмо',
  isImportant: true,
};
const open = { isForeground: true, openedUid: null };
const minimized = { isForeground: false, openedUid: null };

it('приложение открыто — плашка', () => {
  expect(reactionTo(event, open)).toEqual({ kind: 'toast', text: 'Новое письмо\n«Кино»', uid: 7 });
  expect(reactionTo({ ...event, subject: '' }, open)).toMatchObject({ text: 'Новое письмо' });
});

it('про открытое письмо плашки нет, про другое — есть', () => {
  expect(reactionTo(event, { ...open, openedUid: 7 }).kind).toBe('none');
  expect(reactionTo(event, { ...open, openedUid: 8 }).kind).toBe('toast');
});

it('приложение свёрнуто — уведомление, но только о важном', () => {
  expect(reactionTo(event, minimized)).toEqual({
    kind: 'notification',
    notification: { id: '7', title: 'Новое письмо', body: 'Иван — Кино' },
  });
  expect(reactionTo({ ...event, isImportant: false }, minimized).kind).toBe('none');
});

it('сводка о спаме — без письма', () => {
  const summary = { ...event, uid: null, from: '', subject: '', text: '📛 Похоже на спам-атаку' };
  expect(reactionTo(summary, minimized)).toMatchObject({
    notification: { id: 'summary', body: '' },
  });
  expect(reactionTo(summary, open)).toMatchObject({ kind: 'toast', uid: null });
});

it('без текста показывать нечего', () => {
  expect(reactionTo({ ...event, text: '' }, open).kind).toBe('none');
});

it('uidFromNotification', () => {
  expect(uidFromNotification('7')).toBe(7);
  expect(uidFromNotification('summary')).toBeNull();
});
