import type { ReactNode } from 'react';
import { ActivityIndicator, StyleSheet, View, type StyleProp, type ViewStyle } from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';

import { Icon, type IconName } from './icon';
import { IconButton } from './icon-button';
import { Text } from './text';
import { radius, useTheme, type Theme } from './theme';

interface ScreenProps {
  title?: string;
  onBack?: () => void;
  actions?: ReactNode;
  children: ReactNode;
}

/** Каркас экрана: шапка и содержимое. На широком экране не растягивается на всю ширину */
export function Screen({ title, onBack, actions, children }: ScreenProps) {
  const theme = useTheme();
  const hasHeader = title !== undefined || onBack !== undefined;
  return (
    <SafeAreaView style={[styles.screen, { backgroundColor: theme.background }]}>
      <View style={styles.column}>
        {hasHeader && (
          <View style={styles.header}>
            {onBack && <IconButton icon="arrow-back" label="Назад" onPress={onBack} />}
            <Text variant="title" accessibilityRole="header" style={styles.headerTitle}>
              {title}
            </Text>
            {actions}
          </View>
        )}
        {children}
      </View>
    </SafeAreaView>
  );
}

export function Card({ children, style }: { children: ReactNode; style?: StyleProp<ViewStyle> }) {
  const theme = useTheme();
  return (
    <View
      style={[styles.card, { backgroundColor: theme.surface, borderColor: theme.border }, style]}
    >
      {children}
    </View>
  );
}

interface SectionProps {
  icon: IconName;
  title: string;
  children: ReactNode;
}

export function Section({ icon, title, children }: SectionProps) {
  return (
    <Card style={styles.section}>
      <View style={styles.sectionTitle}>
        <Icon name={icon} size={18} color="primary" />
        <Text color="primary" weight="700">
          {title}
        </Text>
      </View>
      {children}
    </Card>
  );
}

interface PillProps {
  label: string;
  background: keyof Theme;
  color: keyof Theme;
  icon?: IconName;
  busy?: boolean;
}

export function Pill({ label, background, color, icon, busy = false }: PillProps) {
  const theme = useTheme();
  return (
    <View style={[styles.pill, { backgroundColor: theme[background] }]}>
      {busy && <ActivityIndicator size={10} color={theme[color]} />}
      {icon && <Icon name={icon} size={12} color={color} />}
      <Text variant="small" color={color} weight="600">
        {label}
      </Text>
    </View>
  );
}

interface NoticeProps {
  icon: IconName;
  title?: string;
  text: string;
  tone?: 'danger' | 'warning';
  action?: ReactNode;
}

/** Цветная плашка: ошибка или предупреждение */
export function Notice({ icon, title, text, tone = 'danger', action }: NoticeProps) {
  const theme = useTheme();
  const isDanger = tone === 'danger';
  const color = isDanger ? 'onDangerSoft' : 'onWarningSoft';
  return (
    <View
      accessibilityRole="alert"
      style={[styles.notice, { backgroundColor: isDanger ? theme.dangerSoft : theme.warningSoft }]}
    >
      <Icon name={icon} color={color} />
      <View style={styles.noticeText}>
        {title !== undefined && (
          <Text color={color} weight="700">
            {title}
          </Text>
        )}
        <Text color={color}>{text}</Text>
      </View>
      {action}
    </View>
  );
}

interface EmptyStateProps {
  icon: IconName;
  title: string;
  text?: string;
  action?: ReactNode;
}

export function EmptyState({ icon, title, text, action }: EmptyStateProps) {
  const theme = useTheme();
  return (
    <View style={styles.empty}>
      <View style={[styles.emptyIcon, { backgroundColor: theme.primarySoft }]}>
        <Icon name={icon} size={40} color="onPrimarySoft" />
      </View>
      <Text variant="subtitle" weight="600" style={styles.centered}>
        {title}
      </Text>
      {text !== undefined && (
        <Text color="textMuted" style={styles.centered}>
          {text}
        </Text>
      )}
      {action}
    </View>
  );
}

export function Loading() {
  const theme = useTheme();
  return (
    <View style={styles.loading} accessibilityLabel="Загрузка" accessibilityRole="progressbar">
      <ActivityIndicator size="large" color={theme.primary} />
    </View>
  );
}

const styles = StyleSheet.create({
  screen: { flex: 1, alignItems: 'center' },
  column: { flex: 1, width: '100%', maxWidth: 760 },
  header: { flexDirection: 'row', alignItems: 'center', minHeight: 56, paddingHorizontal: 4 },
  headerTitle: { flex: 1, paddingHorizontal: 12 },
  card: { borderRadius: radius.large, borderWidth: 1 },
  section: { padding: 16, gap: 10 },
  sectionTitle: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  pill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 10,
    paddingVertical: 3,
    borderRadius: radius.pill,
  },
  notice: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 14,
    paddingVertical: 10,
    borderRadius: radius.medium,
  },
  noticeText: { flex: 1, gap: 2 },
  empty: { alignItems: 'center', gap: 10, paddingHorizontal: 32, paddingVertical: 48 },
  emptyIcon: {
    width: 88,
    height: 88,
    borderRadius: 44,
    alignItems: 'center',
    justifyContent: 'center',
    marginBottom: 8,
  },
  centered: { textAlign: 'center' },
  loading: { flex: 1, alignItems: 'center', justifyContent: 'center' },
});
