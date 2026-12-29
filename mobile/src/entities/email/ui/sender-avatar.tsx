import { StyleSheet, View } from 'react-native';

import { Icon, Text, useTheme } from '@/shared/ui';

import type { Email } from '../model/email';
import { senderAddress, senderName } from '../model/sender';

const HUES = [
  '#4F46E5',
  '#0E7490',
  '#047857',
  '#B45309',
  '#BE185D',
  '#7C3AED',
  '#1D4ED8',
  '#4D7C0F',
] as const;

/** Цвет постоянный для одного адреса */
function hueFor(from: string): string {
  const sum = Array.from(senderAddress(from).toLowerCase()).reduce(
    (total, char) => total + (char.codePointAt(0) ?? 0),
    0,
  );
  return HUES[sum % HUES.length] ?? HUES[0];
}

export function SenderAvatar({ email }: { email: Pick<Email, 'from' | 'isSuspicious'> }) {
  const theme = useTheme();
  if (email.isSuspicious) {
    return (
      <View style={[styles.circle, { backgroundColor: theme.dangerSoft }]}>
        <Icon name="gpp-maybe" size={24} color="onDangerSoft" />
      </View>
    );
  }
  const [letter = '?'] = Array.from(senderName(email.from));
  return (
    <View style={[styles.circle, { backgroundColor: hueFor(email.from) }]} aria-hidden>
      <Text variant="subtitle" weight="700" style={styles.letter}>
        {letter.toUpperCase()}
      </Text>
    </View>
  );
}

const styles = StyleSheet.create({
  circle: {
    width: 44,
    height: 44,
    borderRadius: 22,
    alignItems: 'center',
    justifyContent: 'center',
  },
  letter: { color: '#FFFFFF' },
});
