import { AppError } from '@/shared/lib/app-error';

import { isDraftValid, MAX_DRAFT_LENGTH, type Email } from './email';
import type { EmailRepository } from './email-repository';

/** Отправить ответ. Правки сначала сохраняем — уйти должен именно исправленный текст */
export async function sendReply(
  repository: EmailRepository,
  email: Pick<Email, 'uid' | 'draft'>,
  text: string,
): Promise<Email> {
  if (!isDraftValid(text)) {
    throw new AppError(
      'validation',
      `Черновик пустой или длиннее ${String(MAX_DRAFT_LENGTH)} символов`,
    );
  }
  if (text.trim() !== email.draft.trim()) {
    await repository.saveDraft(email.uid, text.trim());
  }
  return repository.perform(email.uid, 'send');
}
