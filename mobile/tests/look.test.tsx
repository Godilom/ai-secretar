import { act, render, screen } from '@testing-library/react-native';
import * as ReactNative from 'react-native';

import { createDependencies } from '@/app/composition/create-dependencies';
import { useUpcomingEvents } from '@/entities/calendar-event';
import { useEmailRepository } from '@/entities/email';
import { useSession } from '@/features/auth';
import { useConfirm, useToast } from '@/shared/ui';

import { button, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.restoreAllMocks();
  jest.useRealTimers();
});

it('тёмная тема включается вместе с системной', async () => {
  jest.spyOn(ReactNative, 'useColorScheme').mockReturnValue('dark');
  await renderApp(new TestPhone().signIn());
  expect(await screen.findByText('Входящие')).toHaveStyle({ color: '#E5E4EC' });
});

it('системная кнопка «Назад» закрывает вопрос как «Отмена»', async () => {
  const phone = new TestPhone().signIn();
  const user = await renderApp(phone);
  await user.press(await button('Выйти из аккаунта'));
  await screen.findByText('Выйти?');
  const modal = screen.container.queryAll((node) => 'onRequestClose' in node.props)[0];
  await act(async () => {
    (modal?.props as { onRequestClose?: () => void } | undefined)?.onRequestClose?.();
    await jest.advanceTimersByTimeAsync(10);
  });
  expect(screen.queryByText('Выйти?')).not.toBeOnTheScreen();
  expect(phone.gateway.tokens.size).toBe(1);
});

it('без подмен приложение собирается на настоящих хранилище, сети и уведомлениях', async () => {
  const dependencies = createDependencies();
  await dependencies.session.restore();
  expect(dependencies.session.getState()).toMatchObject({
    status: 'signedOut',
    serverUrl: 'http://127.0.0.1:8080',
  });
});

it('хук вне своего провайдера сразу говорит, чего не хватает', async () => {
  jest.spyOn(console, 'error').mockImplementation(() => undefined);
  const hooks: [() => unknown, string][] = [
    [useToast, 'ToastProvider'],
    [useConfirm, 'ConfirmProvider'],
    [useEmailRepository, 'EmailRepositoryProvider'],
    [useUpcomingEvents, 'CalendarRepositoryProvider'],
    [useSession, 'SessionProvider'],
  ];
  for (const [useHook, provider] of hooks) {
    const Lonely = () => {
      useHook();
      return null;
    };
    await expect(render(<Lonely />)).rejects.toThrow(provider);
  }
});
