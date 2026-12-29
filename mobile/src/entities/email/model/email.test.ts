import {
  availableActions,
  EMAIL_STATUSES,
  isBusy,
  isChanging,
  isDraftValid,
  needsDecision,
  type EmailAction,
  type EmailStatus,
} from './email';

type Expected = [EmailStatus, EmailAction[]];

const actionsByStatus: Expected[] = [
  ['pending', ['reject', 'confirm']],
  ['drafting', []],
  ['draft_ready', ['skip', 'redraft', 'send']],
  ['draft_failed', ['skip', 'redraft']],
  ['sending', []],
  ['sent', []],
  ['rejected', []],
  ['skipped', []],
  ['spam', ['markNotSpam']],
  ['confirmed', []],
  ['done', []],
  ['approved', []],
  ['unknown', []],
];

describe('availableActions', () => {
  it('описаны все статусы', () => {
    expect(actionsByStatus.map(([s]) => s).sort()).toEqual([...EMAIL_STATUSES, 'unknown'].sort());
  });

  it.each(actionsByStatus)('%s → %j', (status, actions) => {
    expect(availableActions({ status, isSuspicious: false })).toEqual(actions);
  });

  it('у подозрительного письма главное действие — отклонить', () => {
    expect(availableActions({ status: 'pending', isSuspicious: true }).at(-1)).toBe('reject');
  });
});

it('решения ждут новые письма и черновики', () => {
  const waiting = EMAIL_STATUSES.filter((status) => needsDecision({ status }));
  expect(waiting).toEqual(['pending', 'draft_ready', 'draft_failed']);
});

it('сервер занят, пока пишет черновик или отправляет', () => {
  expect(EMAIL_STATUSES.filter((status) => isBusy({ status }))).toEqual(['drafting', 'sending']);
});

it('перечитывать стоит и пока событие добавляется в календарь', () => {
  expect(isChanging({ status: 'draft_ready', calendarState: 'adding' })).toBe(true);
  expect(isChanging({ status: 'sending', calendarState: 'none' })).toBe(true);
  expect(isChanging({ status: 'draft_ready', calendarState: 'added' })).toBe(false);
});

it.each([
  ['Привет!', true],
  ['   ', false],
  ['я'.repeat(5000), true],
  ['я'.repeat(5001), false],
  // Сервер считает символы, а не половинки суррогатных пар
  ['😀'.repeat(5000), true],
])('isDraftValid', (text, expected) => {
  expect(isDraftValid(text)).toBe(expected);
});
