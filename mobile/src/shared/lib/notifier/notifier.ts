export interface SystemNotification {
  /** Новое уведомление с тем же id заменяет старое: «черновик готов» вместо «новое письмо» */
  id: string;
  title: string;
  body: string;
}

/** Системные уведомления: шторка телефона или всплывающее окно браузера */
export interface Notifier {
  /** Разрешение не спрашивали, а просить его можно только по нажатию кнопки (браузер) */
  needsPermission(): boolean;
  requestPermission(): Promise<void>;
  show(notification: SystemNotification): Promise<void>;
  /** Нажали на уведомление — в том числе то, которым запустили закрытое приложение */
  onOpen(listener: (id: string) => void): () => void;
}
