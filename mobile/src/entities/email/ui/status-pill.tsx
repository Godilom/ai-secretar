import { Pill, type Theme } from '@/shared/ui';

import { isBusy, type EmailStatus } from '../model/email';

interface StatusView {
  label: string;
  background: keyof Theme;
  color: keyof Theme;
}

const waiting = { background: 'warningSoft', color: 'onWarningSoft' } as const;
const ready = { background: 'primarySoft', color: 'onPrimarySoft' } as const;
const failed = { background: 'dangerSoft', color: 'onDangerSoft' } as const;
const success = { background: 'successSoft', color: 'onSuccessSoft' } as const;
const closed = { background: 'neutralSoft', color: 'onNeutralSoft' } as const;

const views: Record<EmailStatus, StatusView> = {
  pending: { label: 'Ждёт решения', ...waiting },
  drafting: { label: 'Пишу черновик…', ...closed },
  draft_ready: { label: 'Черновик готов', ...ready },
  draft_failed: { label: 'Черновик не вышел', ...failed },
  sending: { label: 'Отправляю…', ...closed },
  sent: { label: 'Отправлено', ...success },
  rejected: { label: 'Отклонено', ...closed },
  skipped: { label: 'Без ответа', ...closed },
  spam: { label: 'Спам', ...closed },
  confirmed: { label: 'Подтверждено', ...success },
  done: { label: 'Готово', ...success },
  approved: { label: 'Одобрено', ...success },
  unknown: { label: 'Неизвестный статус', ...closed },
};

export function StatusPill({ status }: { status: EmailStatus }) {
  return <Pill {...views[status]} busy={isBusy({ status })} />;
}

export function UrgentPill() {
  return <Pill label="Срочно" icon="bolt" background="dangerSoft" color="onDangerSoft" />;
}
