import { createNavigationContainerRef, NavigationContainer } from '@react-navigation/native';
import {
  createNativeStackNavigator,
  type NativeStackScreenProps,
} from '@react-navigation/native-stack';
import { useState } from 'react';

import { useLiveMail } from '@/features/live-mail';
import { CalendarPage } from '@/pages/calendar';
import { EmailPage } from '@/pages/email';
import { InboxPage } from '@/pages/inbox';

import type { Dependencies } from '../composition/create-dependencies';

type Screens = {
  Inbox: undefined;
  Email: { uid: number };
  Calendar: undefined;
};

const Stack = createNativeStackNavigator<Screens>();

type SignedInNavigatorProps = Pick<Dependencies, 'events' | 'notifier'>;

export function SignedInNavigator({ events, notifier }: SignedInNavigatorProps) {
  const [navigation] = useState(() => createNavigationContainerRef<Screens>());
  const [isReady, setReady] = useState(false);

  const openEmail = (uid: number) => {
    // Из уведомления: под письмом всегда список, а не другое письмо
    navigation.reset({ index: 1, routes: [{ name: 'Inbox' }, { name: 'Email', params: { uid } }] });
  };

  return (
    <NavigationContainer
      ref={navigation}
      onReady={() => {
        setReady(true);
      }}
      documentTitle={{ formatter: () => 'ИИ-секретарь' }}
    >
      {isReady && (
        <LiveMail
          feed={events}
          notifier={notifier}
          getOpenedUid={() => {
            const route = navigation.getCurrentRoute();
            return route?.name === 'Email' ? (route.params as Screens['Email']).uid : null;
          }}
          onOpenEmail={openEmail}
        />
      )}
      <Stack.Navigator screenOptions={{ headerShown: false }}>
        <Stack.Screen name="Inbox">
          {({ navigation: stack }: NativeStackScreenProps<Screens, 'Inbox'>) => (
            <InboxPage
              notifier={notifier}
              onOpenEmail={(uid) => {
                stack.navigate('Email', { uid });
              }}
              onOpenCalendar={() => {
                stack.navigate('Calendar');
              }}
            />
          )}
        </Stack.Screen>
        <Stack.Screen name="Email">
          {({ route, navigation: { goBack } }: NativeStackScreenProps<Screens, 'Email'>) => (
            <EmailPage key={route.params.uid} uid={route.params.uid} onBack={goBack} />
          )}
        </Stack.Screen>
        <Stack.Screen name="Calendar">
          {({ navigation: { goBack } }: NativeStackScreenProps<Screens, 'Calendar'>) => (
            <CalendarPage onBack={goBack} />
          )}
        </Stack.Screen>
      </Stack.Navigator>
    </NavigationContainer>
  );
}

/** Отдельный компонент: запускается, когда навигация готова открыть письмо из уведомления */
function LiveMail(props: Parameters<typeof useLiveMail>[0]) {
  useLiveMail(props);
  return null;
}
