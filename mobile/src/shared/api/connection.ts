/** С каким сервером и под каким токеном сейчас работаем */
export class ServerConnection {
  baseUrl: string;
  token: string | null = null;
  /** Сервер ответил 401 на действующий токен: сессия истекла или её закрыли */
  onSessionExpired: (() => void) | null = null;

  constructor(baseUrl: string) {
    this.baseUrl = baseUrl;
  }
}
