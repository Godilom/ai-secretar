export {
  EmailRepositoryProvider,
  refreshEmails,
  useEmail,
  useEmailRepository,
  useEmails,
  useUpdateEmailCache,
} from './api/email-queries';
export { HttpEmailRepository } from './api/http-email-repository';
export {
  availableActions,
  isBusy,
  isDraftValid,
  needsDecision,
  type Email,
  type EmailAction,
  type EmailDecision,
  type EmailStatus,
} from './model/email';
export type { EmailRepository } from './model/email-repository';
export { sendReply } from './model/send-reply';
export { senderAddress, senderName } from './model/sender';
export { SenderAvatar } from './ui/sender-avatar';
export { StatusPill, UrgentPill } from './ui/status-pill';
