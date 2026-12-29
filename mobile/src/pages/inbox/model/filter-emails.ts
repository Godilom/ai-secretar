import { needsDecision, type Email } from '@/entities/email';

export interface InboxFilter {
  onlyWaiting: boolean;
  search: string;
}

/** Поиск по теме, отправителю и тексту, без учёта регистра */
export function filterEmails(
  emails: readonly Email[],
  { onlyWaiting, search }: InboxFilter,
): Email[] {
  const query = search.trim().toLowerCase();
  return emails.filter(
    (email) =>
      (!onlyWaiting || needsDecision(email)) &&
      [email.subject, email.from, email.body].some((text) => text.toLowerCase().includes(query)),
  );
}
