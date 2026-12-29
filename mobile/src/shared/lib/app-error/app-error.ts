export type AppErrorKind =
  | 'network'
  | 'timeout'
  | 'cancelled'
  | 'unauthorized'
  | 'conflict'
  | 'server'
  | 'invalid-response'
  | 'validation';

/**
 * Единая ошибка приложения. Текст можно сразу показать пользователю.
 * Правила опираются на kind, а не на HTTP-коды: про HTTP знает только shared/api.
 */
export class AppError extends Error {
  readonly kind: AppErrorKind;

  constructor(kind: AppErrorKind, message: string) {
    super(message);
    this.name = 'AppError';
    this.kind = kind;
  }
}

export function isAppError(error: unknown, kind?: AppErrorKind): error is AppError {
  return error instanceof AppError && (kind === undefined || error.kind === kind);
}

export function errorMessage(error: unknown): string {
  return isAppError(error) ? error.message : 'Что-то пошло не так — попробуй ещё раз';
}
