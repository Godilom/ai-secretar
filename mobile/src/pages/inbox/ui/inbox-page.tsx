import { useState } from 'react';
import { FlatList, StyleSheet, View } from 'react-native';

import { needsDecision, useEmails } from '@/entities/email';
import { useAuth, useSession } from '@/features/auth';
import { errorMessage } from '@/shared/lib/app-error';
import type { Notifier } from '@/shared/lib/notifier';
import {
  Button,
  EmptyState,
  IconButton,
  Loading,
  Notice,
  Screen,
  TextField,
  useConfirm,
} from '@/shared/ui';

import { EmailCard } from './email-card';
import { FilterChip } from './filter-chip';
import { filterEmails } from '../model/filter-emails';

interface InboxPageProps {
  notifier: Pick<Notifier, 'needsPermission' | 'requestPermission'>;
  onOpenEmail: (uid: number) => void;
  onOpenCalendar: () => void;
}

export function InboxPage({ notifier, onOpenEmail, onOpenCalendar }: InboxPageProps) {
  const session = useSession();
  const { data: emails, error, isPending, refetch } = useEmails();
  const [search, setSearch] = useState('');
  const [onlyWaiting, setOnlyWaiting] = useState(true);
  const [isPulled, setPulled] = useState(false);

  const all = emails ?? [];
  const shown = filterEmails(all, { onlyWaiting, search });
  const waitingCount = all.filter(needsDecision).length;

  const refresh = () => {
    setPulled(true);
    void refetch().finally(() => {
      setPulled(false);
    });
  };

  return (
    <Screen
      title="Входящие"
      actions={<HeaderActions notifier={notifier} onOpenCalendar={onOpenCalendar} />}
    >
      <View style={styles.filters}>
        {session.status === 'signedIn' && session.isDemo && (
          <Notice
            icon="visibility"
            tone="warning"
            text="Демо: письма выдуманные, ответы никуда не уходят"
          />
        )}
        <TextField
          label="Поиск по письмам"
          showLabel={false}
          placeholder="Поиск по письмам"
          icon="search"
          value={search}
          onChangeText={setSearch}
          returnKeyType="search"
          trailing={
            search !== '' && (
              <IconButton
                icon="close"
                label="Очистить поиск"
                onPress={() => {
                  setSearch('');
                }}
              />
            )
          }
        />
        <View style={styles.chips} accessibilityRole="tablist">
          <FilterChip
            label={`Ждут решения (${String(waitingCount)})`}
            selected={onlyWaiting}
            onPress={() => {
              setOnlyWaiting(true);
            }}
          />
          <FilterChip
            label="Все"
            selected={!onlyWaiting}
            onPress={() => {
              setOnlyWaiting(false);
            }}
          />
        </View>
        {error && (
          <Notice
            icon="cloud-off"
            text={errorMessage(error)}
            action={<Button variant="text" label="Повторить" onPress={refresh} />}
          />
        )}
      </View>

      {isPending ? (
        <Loading />
      ) : (
        <FlatList
          data={shown}
          keyExtractor={(email) => String(email.uid)}
          renderItem={({ item }) => (
            <EmailCard
              email={item}
              onPress={() => {
                onOpenEmail(item.uid);
              }}
            />
          )}
          contentContainerStyle={styles.list}
          refreshing={isPulled}
          onRefresh={refresh}
          keyboardShouldPersistTaps="handled"
          ListEmptyComponent={
            // Список не загрузился — писать «писем нет» было бы неправдой
            emails ? (
              <NothingToShow
                isSearching={search.trim() !== ''}
                onlyWaiting={onlyWaiting}
                hasEmails={all.length > 0}
                onShowAll={() => {
                  setOnlyWaiting(false);
                }}
              />
            ) : undefined
          }
        />
      )}
    </Screen>
  );
}

function HeaderActions({
  notifier,
  onOpenCalendar,
}: Pick<InboxPageProps, 'notifier' | 'onOpenCalendar'>) {
  const session = useSession();
  const { signOut } = useAuth();
  const confirm = useConfirm();
  const [canEnable, setCanEnable] = useState(() => notifier.needsPermission());

  const enableNotifications = async () => {
    await notifier.requestPermission();
    setCanEnable(notifier.needsPermission());
  };

  const leave = async () => {
    const login = session.status === 'signedIn' ? session.login : '';
    const isSure = await confirm({
      title: 'Выйти?',
      text: `Ты вошёл как ${login}.`,
      confirmLabel: 'Выйти',
    });
    if (isSure) await signOut();
  };

  return (
    <>
      {canEnable && (
        <IconButton
          icon="notifications-active"
          label="Включить уведомления"
          onPress={() => {
            void enableNotifications();
          }}
        />
      )}
      <IconButton icon="calendar-month" label="Календарь" onPress={onOpenCalendar} />
      <IconButton
        icon="logout"
        label="Выйти из аккаунта"
        onPress={() => {
          void leave();
        }}
      />
    </>
  );
}

interface NothingToShowProps {
  isSearching: boolean;
  onlyWaiting: boolean;
  hasEmails: boolean;
  onShowAll: () => void;
}

function NothingToShow({ isSearching, onlyWaiting, hasEmails, onShowAll }: NothingToShowProps) {
  if (isSearching) {
    return <EmptyState icon="search-off" title="Ничего не нашлось" text="Попробуй другое слово" />;
  }
  if (onlyWaiting && hasEmails) {
    return (
      <EmptyState
        icon="task-alt"
        title="Ничего не висит, всё разобрано"
        text="Новые письма появятся здесь сами"
        action={<Button variant="text" label="Показать все письма" onPress={onShowAll} />}
      />
    );
  }
  return (
    <EmptyState
      icon="inbox"
      title="Писем пока нет"
      text="Как только секретарь прочитает почту, они будут здесь"
    />
  );
}

const styles = StyleSheet.create({
  filters: { paddingHorizontal: 16, paddingBottom: 8, gap: 10 },
  chips: { flexDirection: 'row', gap: 8 },
  list: { paddingHorizontal: 16, paddingBottom: 24, gap: 8 },
});
