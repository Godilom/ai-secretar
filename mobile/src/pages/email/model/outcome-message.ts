import type { EmailStatus } from '@/entities/email';

/**
 * Чем кончилась фоновая работа сервера. Без этого неудачная отправка
 * выглядит как «ничего не произошло».
 */
export function outcomeMessage(before: EmailStatus, after: EmailStatus): string | null {
  if (before === 'sending' && after === 'sent') return 'Ответ отправлен';
  if (before === 'sending' && after === 'draft_ready') {
    return 'Не удалось отправить — попробуй ещё раз';
  }
  if (before === 'drafting' && after === 'draft_failed') {
    return 'Черновик не получился — можно повторить';
  }
  return null;
}
