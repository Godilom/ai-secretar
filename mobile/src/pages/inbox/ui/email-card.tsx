import { Pressable, StyleSheet, View } from 'react-native';

import {
  needsDecision,
  SenderAvatar,
  senderName,
  StatusPill,
  UrgentPill,
  type Email,
} from '@/entities/email';
import { formatShortDate } from '@/shared/lib/date';
import { Card, Pill, Text } from '@/shared/ui';

interface EmailCardProps {
  email: Email;
  onPress: () => void;
}

export function EmailCard({ email, onPress }: EmailCardProps) {
  const isWaiting = needsDecision(email);
  const preview = email.body.replace(/\s+/g, ' ');

  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`${senderName(email.from)}: ${email.subject}`}
      onPress={onPress}
      style={({ pressed }) => pressed && styles.pressed}
    >
      <Card style={styles.card}>
        <SenderAvatar email={email} />
        <View style={styles.content}>
          <View style={styles.top}>
            <Text
              color="textMuted"
              weight={isWaiting ? '600' : '400'}
              numberOfLines={1}
              style={styles.sender}
            >
              {senderName(email.from)}
            </Text>
            {email.receivedAt && (
              <Text variant="small" color={isWaiting ? 'primary' : 'textMuted'}>
                {formatShortDate(email.receivedAt)}
              </Text>
            )}
          </View>
          <Text variant="subtitle" weight={isWaiting ? '700' : '500'} numberOfLines={1}>
            {email.subject}
          </Text>
          {preview !== '' && (
            <Text color="textMuted" numberOfLines={1}>
              {preview}
            </Text>
          )}
          <View style={styles.pills}>
            <StatusPill status={email.status} />
            {email.isUrgent && isWaiting && <UrgentPill />}
            {email.calendarState === 'added' && (
              <Pill
                icon="event-available"
                label="В календаре"
                background="neutralSoft"
                color="onNeutralSoft"
              />
            )}
          </View>
        </View>
      </Card>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  card: { flexDirection: 'row', gap: 12, padding: 14 },
  content: { flex: 1, gap: 2 },
  top: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  sender: { flex: 1 },
  pills: { flexDirection: 'row', flexWrap: 'wrap', gap: 6, marginTop: 8 },
  pressed: { opacity: 0.6 },
});
