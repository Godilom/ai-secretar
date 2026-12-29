import { act, screen } from '@testing-library/react-native';

import type { GatewayEmail } from '@/app/demo/gateway-emulator';

import { button, confirmButton, renderApp, TestPhone } from './render-app';

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  jest.useRealTimers();
});

/** Открыть письмо с нужными полями */
async function openEmail(fields: Partial<GatewayEmail> = {}, prepare?: (phone: TestPhone) => void) {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 7, subject: 'Кино', body: 'го в кино?', ...fields });
  prepare?.(phone);
  const user = await renderApp(phone);
  await user.press(await screen.findByRole('tab', { name: 'Все' }));
  await user.press(await button(/: Кино$/));
  await button('Назад');
  await screen.findByText('Письмо');
  return { phone, user, email: () => phone.gateway.email(7) };
}

const draftReady = { status: 'draft_ready', draft: 'Давай в 15:00' };
const actionButtons = () =>
  screen
    .getAllByRole('button')
    .map((b) => b.props.accessibilityLabel as string)
    .filter((label) => !['Назад', 'В календарь'].includes(label) && !label.includes(': '));

describe('кнопки в каждом статусе', () => {
  it.each([
    ['pending', false, ['Отклонить', 'Подтвердить']],
    ['pending', true, ['Всё равно ответить', 'Отклонить']],
    ['draft_ready', false, ['Не отвечать', 'Переписать', 'Отправить']],
    ['draft_failed', false, ['Не отвечать', 'Повторить']],
    ['spam', true, ['Не спам']],
    ['drafting', false, []],
    ['sending', false, []],
    ['sent', false, []],
    ['rejected', false, []],
    ['skipped', false, []],
    ['из будущей версии', false, []],
  ])('%s, подозрительное: %s → %j', async (status, suspicious, expected) => {
    await openEmail({ status, suspicious, draft: 'Черновик' });
    const visible = actionButtons().filter((label) => label !== 'Выйти из аккаунта');
    expect(visible.filter((label) => label !== 'Календарь')).toEqual(expected);
  });
});

it('весь путь: подтвердить → черновик → правка → отправка', async () => {
  const { phone, user, email } = await openEmail({
    suggested_action: 'Ответить другу',
    received_at: '2026-01-02T03:04:00Z',
  });
  expect(screen.getByText('го в кино?')).toBeOnTheScreen();
  expect(screen.getByText('Ответить другу')).toBeOnTheScreen();

  await user.press(await button('Подтвердить'));
  expect(await screen.findByText('Секретарь пишет черновик…')).toBeOnTheScreen();
  const draft = await screen.findByDisplayValue('Привет! Давай, мне подходит.', undefined, {
    timeout: 5_000,
  });

  await user.clear(draft);
  await user.type(screen.getByLabelText('Текст ответа'), 'Давай в 15:30');
  await user.press(await button('Отправить'));
  expect(await screen.findByText('Отправить ответ?')).toBeOnTheScreen();
  expect(screen.getByText('Кому: friend@mail.ru\n\nДавай в 15:30')).toBeOnTheScreen();
  await user.press(await confirmButton('Отправить'));

  expect(
    await screen.findByText('Ответ отправлен', undefined, { timeout: 5_000 }),
  ).toBeOnTheScreen();
  expect(email()).toMatchObject({ status: 'sent', draft: 'Давай в 15:30' });
  const posts = phone.gateway.requests.filter((r) => r.startsWith('POST'));
  expect(posts).toEqual([
    'POST /api/emails/7/confirm',
    'POST /api/emails/7/draft',
    'POST /api/emails/7/send',
  ]);
});

it('передумал отправлять — ничего не ушло', async () => {
  const { user, email } = await openEmail(draftReady);
  await user.press(await button('Отправить'));
  await user.press(await button('Отмена'));
  expect(email().status).toBe('draft_ready');
});

it('пустой черновик отправить нельзя', async () => {
  const { user } = await openEmail(draftReady);
  await user.clear(screen.getByLabelText('Текст ответа'));
  expect(await button('Отправить')).toBeDisabled();
});

it('отправка сорвалась — приложение говорит об этом, черновик цел', async () => {
  const { user } = await openEmail(draftReady, (phone) => {
    phone.gateway.mailerFails = true;
  });
  await user.press(await button('Отправить'));
  await user.press(await confirmButton('Отправить'));
  expect(
    await screen.findByText('Не удалось отправить — попробуй ещё раз', undefined, {
      timeout: 5_000,
    }),
  ).toBeOnTheScreen();
  expect(screen.getByDisplayValue('Давай в 15:00')).toBeOnTheScreen();
  expect(await button('Отправить')).toBeEnabled();
});

it('черновик не вышел — «Повторить» запускает агента снова', async () => {
  const { phone, user, email } = await openEmail({}, (p) => {
    p.gateway.agentFails = true;
  });
  await user.press(await button('Подтвердить'));
  expect(
    await screen.findByText('Черновик не получился — можно повторить', undefined, {
      timeout: 5_000,
    }),
  ).toBeOnTheScreen();
  phone.gateway.agentFails = false;
  await user.press(await button('Повторить'));
  await screen.findByDisplayValue(/Привет/, undefined, { timeout: 5_000 });
  expect(email().status).toBe('draft_ready');
});

describe('переписать', () => {
  it('без правок — сразу', async () => {
    const { user, email } = await openEmail(draftReady);
    await user.press(await button('Переписать'));
    expect(email().status).toBe('drafting');
    expect(
      await screen.findByDisplayValue('Давай в 15:00 (вариант 2)', undefined, { timeout: 5_000 }),
    ).toBeOnTheScreen();
  });

  it('с правками — сначала спрашивает', async () => {
    const { user, email } = await openEmail(draftReady);
    await user.type(screen.getByLabelText('Текст ответа'), '!');
    await user.press(await button('Переписать'));
    expect(await screen.findByText(/Твои правки пропадут/)).toBeOnTheScreen();
    await user.press(await button('Отмена'));
    expect(email().status).toBe('draft_ready');
    expect(screen.getByDisplayValue('Давай в 15:00!')).toBeOnTheScreen();
  });
});

it.each([
  ['Отклонить', { status: 'pending' }, 'rejected', 'Отклонено'],
  ['Не спам', { status: 'spam', suspicious: true }, 'pending', 'Ждёт решения'],
])('«%s»', async (label, fields, status, pill) => {
  const { user, email } = await openEmail(fields);
  await user.press(await button(label));
  expect(await screen.findByText(pill)).toBeOnTheScreen();
  expect(email().status).toBe(status);
});

it('«Не отвечать» переспрашивает: вернуть черновик нельзя', async () => {
  const { user, email } = await openEmail(draftReady);
  await user.press(await button('Не отвечать'));
  await user.press(await button('Отмена'));
  expect(email().status).toBe('draft_ready');
  await user.press(await button('Не отвечать'));
  await user.press(await confirmButton('Не отвечать'));
  expect(await screen.findByText('Без ответа')).toBeOnTheScreen();
  expect(email().status).toBe('skipped');
});

it('письмо уже обработали в Telegram — объясняет и показывает свежий статус', async () => {
  const { user, email } = await openEmail();
  email().status = 'rejected'; // без события в ленте
  await user.press(await button('Подтвердить'));
  expect(await screen.findByText('сейчас нельзя: письмо в статусе rejected')).toBeOnTheScreen();
  expect(await screen.findByText('Отклонено')).toBeOnTheScreen();
});

it('правки не пропадают, когда письмо перечитывается', async () => {
  const { phone, user } = await openEmail(draftReady);
  await user.type(screen.getByLabelText('Текст ответа'), '!!');
  await act(async () => {
    phone.gateway.publish(phone.gateway.email(7), 'status', '', false);
    await jest.advanceTimersByTimeAsync(100);
  });
  expect(screen.getByDisplayValue('Давай в 15:00!!')).toBeOnTheScreen();
});

describe('календарь в письме', () => {
  const meeting = {
    ...draftReady,
    meeting_title: 'Кино с Мишей',
    meeting_start: '2030-11-15 19:00',
    meeting_end: '2030-11-15 21:00',
    calendar_note: 'Календарь: в пятницу в 19:00 — СВОБОДНО.',
  };

  it('встреча добавляется, и это видно', async () => {
    const { phone, user } = await openEmail(meeting);
    expect(screen.getByText('Пятница, 15 ноября, 19:00–21:00')).toBeOnTheScreen();
    expect(screen.getByText(/СВОБОДНО/)).toBeOnTheScreen();
    await user.press(await button('В календарь'));
    expect(
      await screen.findByText('Уже в календаре', undefined, { timeout: 5_000 }),
    ).toBeOnTheScreen();
    expect(phone.gateway.calendar).toHaveLength(1);
  });

  it('пока событие создаётся, не обещает, что оно уже там', async () => {
    await openEmail({ ...meeting, calendar_event_id: 'adding' });
    expect(screen.getByText('Добавляю в календарь…')).toBeOnTheScreen();
    expect(screen.queryByText('Уже в календаре')).not.toBeOnTheScreen();
  });

  it('календарь не настроен — понятная ошибка', async () => {
    const { user } = await openEmail(meeting, (phone) => {
      phone.gateway.calendar = null;
    });
    await user.press(await button('В календарь'));
    expect(await screen.findByText(/не настроен/)).toBeOnTheScreen();
  });
});

it('подозрительное письмо предупреждает и называет причину', async () => {
  await openEmail({ suspicious: true, suspicion_reason: 'обещают деньги ни за что', body: '' });
  expect(screen.getByText('Похоже на мошенничество')).toBeOnTheScreen();
  expect(screen.getByText(/обещают деньги ни за что/)).toBeOnTheScreen();
  expect(screen.getByText('(пустое письмо)')).toBeOnTheScreen();
});

it('спам подписан как спам', async () => {
  await openEmail({ status: 'spam', suspicious: true });
  expect(screen.getByText('Приглушено как спам')).toBeOnTheScreen();
});

it('письмо не загрузилось — «Повторить», затем «Назад»', async () => {
  const phone = new TestPhone().signIn();
  phone.gateway.add({ uid: 7, subject: 'Кино' });
  const user = await renderApp(phone);
  const card = await button(/: Кино$/);
  phone.isOnline = false;
  await user.press(card);
  expect(await screen.findByText(/Шлюз недоступен/)).toBeOnTheScreen();
  phone.isOnline = true;
  await user.press(await button('Повторить'));
  expect(await screen.findByText('Письмо')).toBeOnTheScreen();
  await user.press(await button('Назад'));
  expect(await screen.findByText('Входящие')).toBeOnTheScreen();
});

it('лента событий молчит — письмо всё равно обновится само', async () => {
  const { phone, user } = await openEmail();
  // Агент закончил, но событие до приложения не дошло
  phone.gateway.publish = () => undefined;
  await user.press(await button('Подтвердить'));
  await screen.findByText('Секретарь пишет черновик…');
  expect(
    await screen.findByDisplayValue(/Привет/, undefined, { timeout: 5_000 }),
  ).toBeOnTheScreen();
});
