import { KeyboardAvoidingView, ScrollView, StyleSheet } from 'react-native';

import type { EmailAction } from '@/entities/email';
import { errorMessage } from '@/shared/lib/app-error';
import { Button, EmptyState, Loading, Screen, Section, Text, TextField } from '@/shared/ui';

import { ActionsBar } from './actions-bar';
import { EmailHeader, MeetingSection, SuspiciousNotice } from './email-sections';
import { useEmailScreen } from '../model/use-email-screen';

interface EmailPageProps {
  uid: number;
  onBack: () => void;
}

export function EmailPage({ uid, onBack }: EmailPageProps) {
  const { email, error, refetch, draft, isWorking, perform } = useEmailScreen(uid);
  const onAction = (action: EmailAction) => {
    void perform(action);
  };

  if (!email) {
    return (
      <Screen onBack={onBack}>
        {error ? (
          <EmptyState
            icon="cloud-off"
            title={errorMessage(error)}
            action={
              <Button
                variant="text"
                label="Повторить"
                onPress={() => {
                  void refetch();
                }}
              />
            }
          />
        ) : (
          <Loading />
        )}
      </Screen>
    );
  }

  const isDraftEditable = email.status === 'draft_ready' && !isWorking;

  return (
    <Screen onBack={onBack}>
      <KeyboardAvoidingView behavior="padding" style={styles.fill}>
        <ScrollView contentContainerStyle={styles.content} keyboardShouldPersistTaps="handled">
          <EmailHeader email={email} />
          {email.isSuspicious && <SuspiciousNotice email={email} />}
          <Section icon="mail-outline" title="Письмо">
            <Text selectable>{email.body || '(пустое письмо)'}</Text>
          </Section>
          {email.suggestedAction !== '' && (
            <Section icon="auto-awesome" title="Секретарь советует">
              <Text>{email.suggestedAction}</Text>
            </Section>
          )}
          {(email.meeting !== null || email.calendarNote !== '') && (
            <MeetingSection
              email={email}
              disabled={isWorking}
              onAdd={() => {
                onAction('addToCalendar');
              }}
            />
          )}
          {(email.draft !== '' || email.status === 'draft_ready') && (
            <Section icon="edit-note" title="Черновик ответа">
              <TextField
                label="Текст ответа"
                showLabel={false}
                multiline
                editable={isDraftEditable}
                value={draft.text}
                onChangeText={draft.setText}
                hint={isDraftEditable ? 'Можно поправить перед отправкой' : undefined}
              />
            </Section>
          )}
        </ScrollView>
        <ActionsBar
          email={email}
          draftText={draft.text}
          isWorking={isWorking}
          onAction={onAction}
        />
      </KeyboardAvoidingView>
    </Screen>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  content: { paddingHorizontal: 16, paddingBottom: 24, gap: 12 },
});
