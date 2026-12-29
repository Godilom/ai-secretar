import { createContext, use, useEffect, useSyncExternalStore, type ReactNode } from 'react';

import type { SessionService, SessionState } from '@/entities/session';

const SessionContext = createContext<SessionService | null>(null);

interface SessionProviderProps {
  service: SessionService;
  children: ReactNode;
}

/** Восстанавливает сессию при запуске и раздаёт её экранам */
export function SessionProvider({ service, children }: SessionProviderProps) {
  useEffect(() => {
    void service.restore();
  }, [service]);

  return <SessionContext value={service}>{children}</SessionContext>;
}

function useSessionService(): SessionService {
  const service = use(SessionContext);
  if (!service) throw new Error('Нет SessionProvider выше по дереву');
  return service;
}

export function useSession(): SessionState {
  const service = useSessionService();
  return useSyncExternalStore(service.subscribe, service.getState, service.getState);
}

export function useAuth(): Pick<SessionService, 'signIn' | 'signOut'> {
  return useSessionService();
}
