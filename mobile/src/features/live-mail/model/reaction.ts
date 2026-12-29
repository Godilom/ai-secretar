import { senderName } from '@/entities/email';
import type { MailEvent } from '@/entities/mail-event';
import type { SystemNotification } from '@/shared/lib/notifier';

export interface Situation {
  isForeground: boolean;
  /** Письмо, которое сейчас открыто: о нём скажет сам экран письма */
  openedUid: number | null;
}

export type Reaction =
  | { kind: 'none' }
  | { kind: 'toast'; text: string; uid: number | null }
  | { kind: 'notification'; notification: SystemNotification };

const NO_REACTION: Reaction = { kind: 'none' };

export function reactionTo(event: MailEvent, { isForeground, openedUid }: Situation): Reaction {
  if (event.text === '') return NO_REACTION;

  if (!isForeground) {
    if (!event.isImportant) return NO_REACTION;
    const from = event.from && senderName(event.from);
    return {
      kind: 'notification',
      notification: {
        id: String(event.uid ?? 'summary'),
        title: event.text,
        body: [from, event.subject].filter(Boolean).join(' — '),
      },
    };
  }

  if (event.uid !== null && event.uid === openedUid) return NO_REACTION;
  const text = event.subject === '' ? event.text : `${event.text}\n«${event.subject}»`;
  return { kind: 'toast', text, uid: event.uid };
}

/** id уведомления → письмо, которое надо открыть. Сводка о спаме письмо не открывает */
export function uidFromNotification(id: string): number | null {
  return /^\d+$/.test(id) ? Number(id) : null;
}
