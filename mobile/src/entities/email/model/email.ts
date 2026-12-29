/** Жизнь письма описана в go-gateway/storage.go; здесь — те же статусы */
export const EMAIL_STATUSES = [
  'pending',
  'drafting',
  'draft_ready',
  'draft_failed',
  'sending',
  'sent',
  'rejected',
  'skipped',
  'spam',
  'confirmed',
  'done',
  'approved',
] as const;

/** unknown — шлюз обновили раньше приложения, и он прислал незнакомый статус */
export type EmailStatus = (typeof EMAIL_STATUSES)[number] | 'unknown';

/** Решения по письму — кнопки нижней панели */
export type EmailDecision = 'confirm' | 'reject' | 'redraft' | 'send' | 'skip' | 'markNotSpam';

export type EmailAction = EmailDecision | 'addToCalendar';

/** none — встречи нет; adding — шлюз создаёт событие прямо сейчас */
export type CalendarState = 'none' | 'available' | 'adding' | 'added';

export interface Meeting {
  title: string;
  start: Date;
  end: Date | null;
}

export interface Email {
  uid: number;
  from: string;
  subject: string;
  body: string;
  receivedAt: Date | null;
  isUrgent: boolean;
  suggestedAction: string;
  status: EmailStatus;
  draft: string;
  isSuspicious: boolean;
  suspicionReason: string;
  meeting: Meeting | null;
  calendarNote: string;
  calendarState: CalendarState;
}

export const MAX_DRAFT_LENGTH = 5000;

/** Ход за владельцем: письмо ждёт решения или черновик ждёт отправки */
export function needsDecision({ status }: Pick<Email, 'status'>): boolean {
  return status === 'pending' || status === 'draft_ready' || status === 'draft_failed';
}

/** Сервер пишет черновик или отправляет письмо — кнопки пока не нужны */
export function isBusy({ status }: Pick<Email, 'status'>): boolean {
  return status === 'drafting' || status === 'sending';
}

/** Скоро изменится само — стоит перечитать */
export function isChanging(email: Pick<Email, 'status' | 'calendarState'>): boolean {
  return isBusy(email) || email.calendarState === 'adding';
}

/**
 * Что можно сделать с письмом сейчас. Последнее действие — главное (крупная кнопка).
 * У подозрительного письма главное «Отклонить», чтобы не подтвердить мошенника по привычке.
 */
export function availableActions(
  email: Pick<Email, 'status' | 'isSuspicious'>,
): readonly EmailDecision[] {
  switch (email.status) {
    case 'pending':
      return email.isSuspicious ? ['confirm', 'reject'] : ['reject', 'confirm'];
    case 'draft_ready':
      return ['skip', 'redraft', 'send'];
    case 'draft_failed':
      return ['skip', 'redraft'];
    case 'spam':
      return ['markNotSpam'];
    default:
      return [];
  }
}

export function isDraftValid(text: string): boolean {
  const { length } = Array.from(text.trim());
  return length > 0 && length <= MAX_DRAFT_LENGTH;
}
