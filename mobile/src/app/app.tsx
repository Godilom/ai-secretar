import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { StatusBar } from 'expo-status-bar';
import { useState } from 'react';
import { SafeAreaProvider } from 'react-native-safe-area-context';

import { CalendarRepositoryProvider } from '@/entities/calendar-event';
import { EmailRepositoryProvider } from '@/entities/email';
import { SessionProvider, useSession } from '@/features/auth';
import { LoginPage } from '@/pages/login';
import { ConfirmProvider, Loading, Screen, ToastProvider } from '@/shared/ui';

import type { Dependencies } from './composition/create-dependencies';
import { SignedInNavigator } from './navigation/signed-in-navigator';

export function App({ dependencies }: { dependencies: Dependencies }) {
  return (
    <SafeAreaProvider>
      <StatusBar style="auto" />
      <SessionProvider service={dependencies.session}>
        <CurrentScreen dependencies={dependencies} />
      </SessionProvider>
    </SafeAreaProvider>
  );
}

function CurrentScreen({ dependencies }: { dependencies: Dependencies }) {
  const session = useSession();
  switch (session.status) {
    case 'restoring':
      return (
        <Screen>
          <Loading />
        </Screen>
      );
    case 'signedOut':
      return <LoginPage serverUrl={session.serverUrl} notice={session.notice} />;
    case 'signedIn':
      return <SignedIn dependencies={dependencies} />;
  }
}

/** Живёт от входа до выхода: вместе с ним исчезают и загруженные письма */
function SignedIn({ dependencies }: { dependencies: Dependencies }) {
  const [queryClient] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  return (
    <QueryClientProvider client={queryClient}>
      <EmailRepositoryProvider value={dependencies.emails}>
        <CalendarRepositoryProvider value={dependencies.calendar}>
          <ToastProvider>
            <ConfirmProvider>
              <SignedInNavigator events={dependencies.events} notifier={dependencies.notifier} />
            </ConfirmProvider>
          </ToastProvider>
        </CalendarRepositoryProvider>
      </EmailRepositoryProvider>
    </QueryClientProvider>
  );
}
