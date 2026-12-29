import { useState } from 'react';
import { Image, KeyboardAvoidingView, ScrollView, StyleSheet, View } from 'react-native';

import { isUnencrypted, type Credentials } from '@/entities/session';
import { useAuth } from '@/features/auth';
import { DEFAULT_SERVER_URL, DEMO_SERVER_URL } from '@/shared/config';
import { errorMessage } from '@/shared/lib/app-error';
import { Button, IconButton, Notice, Screen, Text, TextField } from '@/shared/ui';

import logo from '../../../../assets/icon.png';

/** Единственный пользователь имитации шлюза. Не секрет: дальше телефона эти данные не уходят */
const DEMO_USER = { login: 'daniyal', password: 'secret-password' };

interface LoginPageProps {
  serverUrl: string;
  /** Почему пользователь снова здесь: например, сессия закончилась */
  notice: string | null;
}

export function LoginPage({ serverUrl, notice }: LoginPageProps) {
  const { signIn } = useAuth();
  const [login, setLogin] = useState('');
  const [password, setPassword] = useState('');
  const [server, setServer] = useState(
    serverUrl === DEMO_SERVER_URL ? DEFAULT_SERVER_URL : serverUrl,
  );
  const [isServerShown, setServerShown] = useState(false);
  const [isPasswordShown, setPasswordShown] = useState(false);
  const [isLoading, setLoading] = useState(false);
  const [error, setError] = useState(notice);

  const enter = async (credentials: Credentials) => {
    if (isLoading) return;
    setLoading(true);
    setError(null);
    try {
      await signIn(credentials);
    } catch (e) {
      setError(errorMessage(e));
      setLoading(false);
    }
  };
  const onSubmit = () => {
    void enter({ server, login, password });
  };
  const openDemo = () => {
    void enter({ server: DEMO_SERVER_URL, ...DEMO_USER });
  };

  return (
    <Screen>
      <KeyboardAvoidingView behavior="padding" style={styles.fill}>
        <ScrollView contentContainerStyle={styles.content} keyboardShouldPersistTaps="handled">
          <View style={styles.form}>
            <View style={styles.brand}>
              <Image source={logo} style={styles.logo} alt="" />
              <Text variant="headline" accessibilityRole="header">
                ИИ-секретарь
              </Text>
              <Text color="textMuted" style={styles.centered}>
                {'Разбирает почту, пишет ответы\nи следит за календарём'}
              </Text>
            </View>

            <TextField
              label="Логин"
              icon="person-outline"
              value={login}
              onChangeText={setLogin}
              autoCapitalize="none"
              autoCorrect={false}
              autoComplete="username"
              returnKeyType="next"
            />
            <TextField
              label="Пароль"
              icon="lock-outline"
              value={password}
              onChangeText={setPassword}
              secureTextEntry={!isPasswordShown}
              autoCapitalize="none"
              autoComplete="current-password"
              returnKeyType="go"
              onSubmitEditing={onSubmit}
              trailing={
                <IconButton
                  icon={isPasswordShown ? 'visibility-off' : 'visibility'}
                  label={isPasswordShown ? 'Скрыть пароль' : 'Показать пароль'}
                  onPress={() => {
                    setPasswordShown(!isPasswordShown);
                  }}
                />
              }
            />
            {isServerShown && (
              <TextField
                label="Адрес сервера"
                icon="dns"
                value={server}
                onChangeText={setServer}
                autoCapitalize="none"
                autoCorrect={false}
                keyboardType="url"
                hint={
                  isUnencrypted(server)
                    ? 'Без шифрования: подключайся так только в своей сети'
                    : 'Например, http://192.168.0.10:8080'
                }
                onSubmitEditing={onSubmit}
              />
            )}

            {error !== null && <Notice icon="error-outline" text={error} />}

            <Button label="Войти" onPress={onSubmit} loading={isLoading} />
            <Button
              variant="tonal"
              label="Посмотреть без сервера"
              onPress={openDemo}
              disabled={isLoading}
            />
            <Button
              variant="text"
              icon="settings"
              label={isServerShown ? 'Скрыть адрес сервера' : `Сервер: ${server}`}
              onPress={() => {
                setServerShown(!isServerShown);
              }}
            />
          </View>
        </ScrollView>
      </KeyboardAvoidingView>
    </Screen>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  content: { flexGrow: 1, justifyContent: 'center', alignItems: 'center', padding: 24 },
  form: { width: '100%', maxWidth: 400, gap: 14 },
  brand: { alignItems: 'center', gap: 8, marginBottom: 16 },
  logo: { width: 80, height: 80, marginBottom: 8 },
  centered: { textAlign: 'center' },
});
