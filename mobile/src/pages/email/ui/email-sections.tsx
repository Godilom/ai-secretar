import { StyleSheet, View } from 'react-native';

import {
  SenderAvatar,
  senderAddress,
  senderName,
  StatusPill,
  UrgentPill,
  type Email,
} from '@/entities/email';
import { formatDayTitle, formatFullDate, formatTime } from '@/shared/lib/date';
import { Button, Icon, Notice, radius, Section, Text, useTheme } from '@/shared/ui';

export function EmailHeader({ email }: { email: Email }) {
  return (
    <View style={styles.header}>
      <Text variant="headline" accessibilityRole="header">
        {email.subject}
      </Text>
      <View style={styles.pills}>
        <StatusPill status={email.status} />
        {email.isUrgent && <UrgentPill />}
      </View>
      <View style={styles.sender}>
        <SenderAvatar email={email} />
        <View style={styles.fill}>
          <Text weight="600">{senderName(email.from)}</Text>
          <Text variant="small" color="textMuted">
            {[senderAddress(email.from), email.receivedAt && formatFullDate(email.receivedAt)]
              .filter(Boolean)
              .join(' · ')}
          </Text>
        </View>
      </View>
    </View>
  );
}

export function SuspiciousNotice({ email }: { email: Email }) {
  return (
    <Notice
      icon="gpp-maybe"
      title={email.status === 'spam' ? 'Приглушено как спам' : 'Похоже на мошенничество'}
      text={[
        email.suspicionReason,
        'Не переходи по ссылкам и ничего не отправляй, пока не проверишь.',
      ]
        .filter(Boolean)
        .join('\n')}
    />
  );
}

interface MeetingSectionProps {
  email: Email;
  disabled: boolean;
  onAdd: () => void;
}

export function MeetingSection({ email, disabled, onAdd }: MeetingSectionProps) {
  const theme = useTheme();
  const { meeting, calendarState } = email;

  return (
    <Section icon="event" title="Календарь">
      {meeting && (
        <View style={[styles.meeting, { backgroundColor: theme.primarySoft }]}>
          <Icon name="schedule" color="onPrimarySoft" />
          <View style={styles.fill}>
            <Text color="onPrimarySoft" weight="600">
              {meeting.title}
            </Text>
            <Text variant="small" color="onPrimarySoft">
              {`${formatDayTitle(meeting.start)}, ${formatTime(meeting.start)}`}
              {meeting.end && `–${formatTime(meeting.end)}`}
            </Text>
          </View>
        </View>
      )}
      {email.calendarNote !== '' && <Text>{email.calendarNote}</Text>}
      {calendarState === 'added' && (
        <Text color="primary" weight="600">
          Уже в календаре
        </Text>
      )}
      {calendarState === 'adding' && <Text color="textMuted">Добавляю в календарь…</Text>}
      {calendarState === 'available' && (
        <Button
          variant="tonal"
          icon="event-available"
          label="В календарь"
          onPress={onAdd}
          disabled={disabled}
        />
      )}
    </Section>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  header: { gap: 10 },
  pills: { flexDirection: 'row', flexWrap: 'wrap', gap: 6 },
  sender: { flexDirection: 'row', alignItems: 'center', gap: 12, marginTop: 4 },
  meeting: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    padding: 12,
    borderRadius: radius.small,
  },
});
