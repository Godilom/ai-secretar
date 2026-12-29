import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useEffectEvent } from 'react';
import { AppState } from 'react-native';

import { refreshEmails } from '@/entities/email';
import { LiveUpdates, type MailEvent, type MailEventFeed } from '@/entities/mail-event';
import type { Notifier } from '@/shared/lib/notifier';
import { useToast } from '@/shared/ui';

import { reactionTo, uidFromNotification } from './reaction';

interface LiveMailOptions {
  feed: MailEventFeed;
  notifier: Notifier;
  getOpenedUid: () => number | null;
  onOpenEmail: (uid: number) => void;
}

/**
 * Живая почта: обновляет письма по ленте событий, показывает плашки и уведомления,
 * открывает письмо по нажатию на них. Работает, пока пользователь вошёл.
 */
export function useLiveMail({ feed, notifier, getOpenedUid, onOpenEmail }: LiveMailOptions): void {
  const queryClient = useQueryClient();
  const showToast = useToast();

  const react = useEffectEvent((event: MailEvent) => {
    const reaction = reactionTo(event, {
      isForeground: AppState.currentState === 'active',
      openedUid: getOpenedUid(),
    });
    if (reaction.kind === 'notification') {
      // Нет разрешения или сервиса — не повод ломать обновление почты
      notifier.show(reaction.notification).catch(() => undefined);
    }
    if (reaction.kind === 'toast') {
      const { text, uid } = reaction;
      showToast({
        text,
        ...(uid === null
          ? {}
          : {
              action: {
                label: 'Открыть',
                onPress: () => {
                  onOpenEmail(uid);
                },
              },
            }),
      });
    }
  });

  const openFromNotification = useEffectEvent((id: string) => {
    const uid = uidFromNotification(id);
    if (uid !== null) onOpenEmail(uid);
  });

  useEffect(() => {
    const live = new LiveUpdates(feed, {
      onEvents: (events) => {
        void refreshEmails(queryClient);
        events.forEach(react);
      },
      onResync: () => {
        void refreshEmails(queryClient);
      },
    });
    live.start();

    const appState = AppState.addEventListener('change', (state) => {
      if (state !== 'active') return;
      live.wake();
      void refreshEmails(queryClient);
    });
    return () => {
      live.stop();
      appState.remove();
    };
  }, [feed, queryClient]);

  useEffect(() => {
    if (!notifier.needsPermission()) {
      notifier.requestPermission().catch(() => undefined);
    }
    return notifier.onOpen(openFromNotification);
  }, [notifier]);
}
