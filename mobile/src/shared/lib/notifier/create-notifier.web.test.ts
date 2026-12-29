import { createNotifier } from './create-notifier.web';

class FakeNotification {
  static permission = 'default';
  static requestPermission = jest.fn(() => Promise.resolve());
  static last: FakeNotification | null = null;
  onclick: (() => void) | null = null;
  close = jest.fn();
  readonly title: string;
  readonly options: { body: string; tag: string };

  constructor(title: string, options: { body: string; tag: string }) {
    this.title = title;
    this.options = options;
    FakeNotification.last = this;
  }
}

const message = { id: '7', title: 'Новое письмо', body: 'Кино' };
const scope = globalThis as unknown as Record<string, unknown>;

beforeEach(() => {
  FakeNotification.permission = 'default';
  FakeNotification.last = null;
  scope.Notification = FakeNotification;
  scope.window = { focus: jest.fn() };
});

afterEach(() => {
  delete scope.Notification;
});

it('разрешение просит только по кнопке и без него молчит', async () => {
  const notifier = createNotifier();
  expect(notifier.needsPermission()).toBe(true);
  await notifier.show(message);
  expect(FakeNotification.last).toBeNull();
  await notifier.requestPermission();
  expect(FakeNotification.requestPermission).toHaveBeenCalled();
});

it('показывает уведомление, нажатие открывает письмо, пока не отписались', async () => {
  FakeNotification.permission = 'granted';
  const notifier = createNotifier();
  const opened: string[] = [];
  const unsubscribe = notifier.onOpen((id) => opened.push(id));
  await notifier.show(message);
  expect(FakeNotification.last).toMatchObject({ title: 'Новое письмо', options: { tag: '7' } });
  FakeNotification.last?.onclick?.();
  expect(opened).toEqual(['7']);
  unsubscribe();
  FakeNotification.last?.onclick?.();
  expect(opened).toEqual(['7']);
});

it('браузер без уведомлений — просто ничего не показывает', async () => {
  delete scope.Notification;
  const notifier = createNotifier();
  expect(notifier.needsPermission()).toBe(false);
  await notifier.requestPermission();
  await expect(notifier.show(message)).resolves.toBeUndefined();
});
