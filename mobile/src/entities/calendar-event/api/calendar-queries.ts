import { useQuery } from '@tanstack/react-query';
import { createContext, use } from 'react';

import type { CalendarRepository } from '../model/calendar-event';

const CalendarRepositoryContext = createContext<CalendarRepository | null>(null);

export const CalendarRepositoryProvider = CalendarRepositoryContext.Provider;

export function useUpcomingEvents() {
  const repository = use(CalendarRepositoryContext);
  if (!repository) throw new Error('Нет CalendarRepositoryProvider выше по дереву');
  return useQuery({
    queryKey: ['calendar'],
    queryFn: ({ signal }) => repository.upcoming(signal),
  });
}
