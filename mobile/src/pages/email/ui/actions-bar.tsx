import { ActivityIndicator, StyleSheet, View } from 'react-native';

import {
  availableActions,
  isBusy,
  isDraftValid,
  type Email,
  type EmailDecision,
} from '@/entities/email';
import { Button, IconButton, Text, useTheme, type IconName } from '@/shared/ui';

interface ActionsBarProps {
  email: Email;
  draftText: string;
  isWorking: boolean;
  onAction: (action: EmailDecision) => void;
}

function actionView(action: EmailDecision, email: Email): { label: string; icon: IconName } {
  switch (action) {
    case 'confirm':
      return email.isSuspicious
        ? { label: 'Всё равно ответить', icon: 'edit-note' }
        : { label: 'Подтвердить', icon: 'edit-note' };
    case 'reject':
      return { label: 'Отклонить', icon: 'close' };
    case 'redraft':
      return email.status === 'draft_failed'
        ? { label: 'Повторить', icon: 'refresh' }
        : { label: 'Переписать', icon: 'refresh' };
    case 'send':
      return { label: 'Отправить', icon: 'send' };
    case 'skip':
      return { label: 'Не отвечать', icon: 'do-not-disturb-on' };
    case 'markNotSpam':
      return { label: 'Не спам', icon: 'restore' };
  }
}

/** Нижняя панель: что можно сделать с письмом сейчас. Всегда под пальцем */
export function ActionsBar({ email, draftText, isWorking, onAction }: ActionsBarProps) {
  const theme = useTheme();
  const actions = availableActions(email);
  const isServerBusy = isBusy(email);
  if (actions.length === 0 && !isServerBusy) return null; // письмо закрыто

  return (
    <View style={[styles.bar, { backgroundColor: theme.surface, borderColor: theme.border }]}>
      {isServerBusy && (
        <>
          <ActivityIndicator size="small" color={theme.primary} />
          <Text>
            {email.status === 'sending' ? 'Отправляю ответ…' : 'Секретарь пишет черновик…'}
          </Text>
        </>
      )}
      {actions.map((action, index) => {
        const { label, icon } = actionView(action, email);
        const isMain = index === actions.length - 1;
        const press = () => {
          onAction(action);
        };
        // Трём кнопкам с подписями на телефоне тесно — второстепенную сжимаем до значка
        if (actions.length > 2 && index === 0) {
          return (
            <IconButton
              key={action}
              icon={icon}
              label={label}
              onPress={press}
              disabled={isWorking}
            />
          );
        }
        return (
          <Button
            key={action}
            label={label}
            // Значок — только у главной кнопки: на узком экране подписи второй не хватает места
            {...(isMain ? { icon, variant: 'filled' } : { variant: 'outlined' })}
            onPress={press}
            disabled={isWorking || (action === 'send' && !isDraftValid(draftText))}
            style={styles.button}
          />
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  bar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    minHeight: 72,
    paddingHorizontal: 16,
    paddingVertical: 12,
    borderTopWidth: 1,
  },
  button: { flex: 1 },
});
