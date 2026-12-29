import { useState } from 'react';
import { RefreshControl, ScrollView, StyleSheet, View } from 'react-native';

import { groupByDay, useUpcomingEvents, type CalendarEvent } from '@/entities/calendar-event';
import { errorMessage } from '@/shared/lib/app-error';
import { formatDayTitle, formatTime } from '@/shared/lib/date';
import {
  Button,
  Card,
  EmptyState,
  IconButton,
  Loading,
  Notice,
  Screen,
  Text,
  useTheme,
} from '@/shared/ui';

export function CalendarPage({ onBack }: { onBack: () => void }) {
  const { data: events, error, isPending, refetch } = useUpcomingEvents();
  const [isRefreshing, setRefreshing] = useState(false);

  const refresh = () => {
    setRefreshing(true);
    void refetch().finally(() => {
      setRefreshing(false);
    });
  };

  return (
    <Screen
      title="Календарь"
      onBack={onBack}
      actions={
        <IconButton icon="refresh" label="Обновить" onPress={refresh} disabled={isRefreshing} />
      }
    >
      {isPending ? (
        <Loading />
      ) : (
        <ScrollView
          contentContainerStyle={styles.content}
          refreshControl={<RefreshControl refreshing={isRefreshing} onRefresh={refresh} />}
        >
          {error && (
            <Notice
              icon="cloud-off"
              text={errorMessage(error)}
              action={<Button variant="text" label="Повторить" onPress={refresh} />}
            />
          )}
          {events?.length === 0 && (
            <EmptyState
              icon="event-available"
              title="На неделю вперёд событий нет"
              text="Неделя свободна — можно соглашаться на встречи"
            />
          )}
          {groupByDay(events ?? []).map((day) => (
            <View key={day.date.toISOString()} style={styles.day}>
              <Text color="primary" weight="700" accessibilityRole="header">
                {formatDayTitle(day.date)}
              </Text>
              {day.events.map((event) => (
                <EventCard key={event.id} event={event} />
              ))}
            </View>
          ))}
        </ScrollView>
      )}
    </Screen>
  );
}

function EventCard({ event }: { event: CalendarEvent }) {
  const theme = useTheme();
  return (
    <Card style={styles.event}>
      <View style={styles.time}>
        <Text weight="700">{formatTime(event.start)}</Text>
        {event.end && (
          <Text variant="small" color="textMuted">
            {formatTime(event.end)}
          </Text>
        )}
      </View>
      <View style={[styles.line, { backgroundColor: theme.primary }]} />
      <Text variant="subtitle" style={styles.title}>
        {event.title}
      </Text>
    </Card>
  );
}

const styles = StyleSheet.create({
  content: { paddingHorizontal: 16, paddingBottom: 24, gap: 20 },
  day: { gap: 8 },
  event: { flexDirection: 'row', alignItems: 'center', gap: 14, padding: 14 },
  time: { minWidth: 44, alignItems: 'center' },
  line: { width: 4, alignSelf: 'stretch', borderRadius: 2 },
  title: { flex: 1 },
});
