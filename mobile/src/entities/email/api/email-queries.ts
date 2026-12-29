import { useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { createContext, use, useCallback } from 'react';

import { BUSY_EMAIL_POLL_MS, INBOX_REFRESH_MS } from '@/shared/config';

import { isChanging, type Email } from '../model/email';
import type { EmailRepository } from '../model/email-repository';

const emailsKey = ['emails'] as const;
const listKey = [...emailsKey, 'list'] as const;
const emailKey = (uid: number) => [...emailsKey, 'one', uid] as const;

const EmailRepositoryContext = createContext<EmailRepository | null>(null);

export const EmailRepositoryProvider = EmailRepositoryContext.Provider;

export function useEmailRepository(): EmailRepository {
  const repository = use(EmailRepositoryContext);
  if (!repository) throw new Error('Нет EmailRepositoryProvider выше по дереву');
  return repository;
}

export function useEmails() {
  const repository = useEmailRepository();
  return useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) => repository.list(signal),
    refetchInterval: INBOX_REFRESH_MS,
  });
}

/** Одно письмо. Пока сервер занят им, перечитывается само */
export function useEmail(uid: number) {
  const repository = useEmailRepository();
  return useQuery({
    queryKey: emailKey(uid),
    queryFn: ({ signal }) => repository.get(uid, signal),
    refetchInterval: ({ state }) =>
      state.data && isChanging(state.data) ? BUSY_EMAIL_POLL_MS : false,
  });
}

/** Показать свежую версию письма сразу, не дожидаясь перечитывания */
export function useUpdateEmailCache() {
  const queryClient = useQueryClient();
  return useCallback(
    async (email: Email) => {
      const key = emailKey(email.uid);
      // Ответ на запрос, начатый до нажатия кнопки, уже устарел
      await queryClient.cancelQueries({ queryKey: key });
      queryClient.setQueryData(key, email);
      void queryClient.invalidateQueries({ queryKey: listKey });
    },
    [queryClient],
  );
}

export function refreshEmails(queryClient: QueryClient): Promise<void> {
  return queryClient.invalidateQueries({ queryKey: emailsKey });
}
