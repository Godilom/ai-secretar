import type { Email, EmailAction } from './email';

/** Откуда берутся письма. Правила и экраны знают только этот интерфейс, а не HTTP */
export interface EmailRepository {
  list(signal?: AbortSignal): Promise<Email[]>;
  get(uid: number, signal?: AbortSignal): Promise<Email>;
  /** Долгие действия идут на сервере в фоне: вернётся письмо в промежуточном статусе */
  perform(uid: number, action: EmailAction): Promise<Email>;
  saveDraft(uid: number, text: string): Promise<Email>;
}
