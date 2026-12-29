import { useMutation } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';

import {
  sendReply,
  useEmail,
  useEmailRepository,
  useUpdateEmailCache,
  type Email,
  type EmailAction,
} from '@/entities/email';
import { errorMessage } from '@/shared/lib/app-error';
import { useConfirm, useToast } from '@/shared/ui';

import { outcomeMessage } from './outcome-message';

/** Состояние экрана письма: само письмо, правка черновика и действия */
export function useEmailScreen(uid: number) {
  const { data: email, error, refetch } = useEmail(uid);
  const draft = useDraft(email);
  const repository = useEmailRepository();
  const updateCache = useUpdateEmailCache();
  const showToast = useToast();
  const confirm = useConfirm();
  useOutcomeToast(email);

  const { mutate, isPending: isWorking } = useMutation({
    mutationFn: (run: () => Promise<Email>) => run(),
    onSuccess: updateCache,
    onError: (e) => {
      showToast({ text: errorMessage(e) });
      // «Сейчас нельзя» значит, что письмо уже в другом статусе, — покажем актуальный
      void refetch();
    },
  });

  const perform = async (action: EmailAction) => {
    if (!email || !(await isConfirmed(action, email))) return;
    mutate(() =>
      action === 'send'
        ? sendReply(repository, email, draft.text)
        : repository.perform(uid, action),
    );
  };

  /** Переспрашиваем только там, где действие не отменить или пропадёт текст */
  const isConfirmed = (action: EmailAction, current: Email): Promise<boolean> | true => {
    if (action === 'send') {
      return confirm({
        title: 'Отправить ответ?',
        text: `Кому: ${current.from}\n\n${draft.text.trim()}`,
        confirmLabel: 'Отправить',
      });
    }
    if (action === 'skip') {
      return confirm({
        title: 'Не отвечать на письмо?',
        text: 'Черновик не уйдёт, а вернуться к нему будет нельзя.',
        confirmLabel: 'Не отвечать',
      });
    }
    if (action === 'redraft' && draft.isEdited) {
      return confirm({
        title: 'Переписать черновик?',
        text: 'Твои правки пропадут — агент напишет новый вариант.',
        confirmLabel: 'Переписать',
      });
    }
    return true;
  };

  return { email, error, refetch, draft, isWorking, perform };
}

/** Текст черновика. Правки не затираем, пока черновик не сменился на сервере */
function useDraft(email: Email | undefined) {
  const saved = email?.draft ?? '';
  const [state, setState] = useState({ saved, text: saved });
  if (state.saved !== saved) setState({ saved, text: saved });

  return {
    text: state.text,
    isEdited: state.text.trim() !== saved.trim(),
    setText: (text: string) => {
      setState({ saved, text });
    },
  };
}

function useOutcomeToast(email: Email | undefined) {
  const showToast = useToast();
  const previous = useRef(email?.status);
  const status = email?.status;

  useEffect(() => {
    const message = previous.current && status && outcomeMessage(previous.current, status);
    previous.current = status;
    if (message) showToast({ text: message });
  }, [status, showToast]);
}
