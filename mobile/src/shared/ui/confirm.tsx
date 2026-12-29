import { createContext, use, useCallback, useState, type ReactNode } from 'react';
import { Modal, ScrollView, StyleSheet, View } from 'react-native';

import { Button } from './button';
import { Card } from './surfaces';
import { Text } from './text';
import { useTheme } from './theme';

interface Question {
  title: string;
  text: string;
  confirmLabel: string;
}

type Ask = (question: Question) => Promise<boolean>;

const ConfirmContext = createContext<Ask | null>(null);

/** Спросить «точно?». true — пользователь подтвердил */
export function useConfirm(): Ask {
  const ask = use(ConfirmContext);
  if (!ask) throw new Error('Нет ConfirmProvider выше по дереву');
  return ask;
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const theme = useTheme();
  const [pending, setPending] = useState<{
    question: Question;
    resolve: (answer: boolean) => void;
  } | null>(null);

  const ask = useCallback<Ask>(
    (question) =>
      new Promise((resolve) => {
        setPending({ question, resolve });
      }),
    [],
  );

  const answer = (value: boolean) => {
    pending?.resolve(value);
    setPending(null);
  };

  return (
    <ConfirmContext value={ask}>
      {children}
      {pending && (
        <Modal
          transparent
          animationType="fade"
          onRequestClose={() => {
            answer(false);
          }}
        >
          <View style={[styles.overlay, { backgroundColor: theme.overlay }]}>
            <Card style={styles.dialog}>
              <Text variant="title" accessibilityRole="header">
                {pending.question.title}
              </Text>
              <ScrollView style={styles.text}>
                <Text>{pending.question.text}</Text>
              </ScrollView>
              <View style={styles.buttons}>
                <Button
                  variant="text"
                  label="Отмена"
                  onPress={() => {
                    answer(false);
                  }}
                />
                <Button
                  label={pending.question.confirmLabel}
                  onPress={() => {
                    answer(true);
                  }}
                />
              </View>
            </Card>
          </View>
        </Modal>
      )}
    </ConfirmContext>
  );
}

const styles = StyleSheet.create({
  overlay: { flex: 1, alignItems: 'center', justifyContent: 'center', padding: 24 },
  dialog: { width: '100%', maxWidth: 440, maxHeight: '80%', padding: 20, gap: 14 },
  text: { flexGrow: 0 },
  buttons: { flexDirection: 'row', justifyContent: 'flex-end', gap: 8 },
});
