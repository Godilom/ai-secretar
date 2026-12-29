import type { Email } from './email';
import type { EmailRepository } from './email-repository';
import { sendReply } from './send-reply';

function fakeRepository() {
  const calls: string[] = [];
  const done = Promise.resolve({ status: 'sending' } as Email);
  const repository: EmailRepository = {
    list: () => Promise.resolve([]),
    get: () => done,
    perform: (uid, action) => {
      calls.push(`${action} ${String(uid)}`);
      return done;
    },
    saveDraft: (uid, text) => {
      calls.push(`save ${String(uid)} ${text}`);
      return done;
    },
  };
  return { calls, repository };
}

const email = { uid: 7, draft: 'Давай в 15:00' };

it('правки сохраняются до отправки', async () => {
  const { calls, repository } = fakeRepository();
  await expect(sendReply(repository, email, ' Давай в 15:30 ')).resolves.toMatchObject({
    status: 'sending',
  });
  expect(calls).toEqual(['save 7 Давай в 15:30', 'send 7']);
});

it('без правок лишнего запроса нет', async () => {
  const { calls, repository } = fakeRepository();
  await sendReply(repository, email, 'Давай в 15:00\n');
  expect(calls).toEqual(['send 7']);
});

it('пустой черновик не уходит', async () => {
  const { calls, repository } = fakeRepository();
  await expect(sendReply(repository, email, '  ')).rejects.toMatchObject({ kind: 'validation' });
  expect(calls).toEqual([]);
});

it('если правки не сохранились, старый текст не отправляется', async () => {
  const { calls, repository } = fakeRepository();
  repository.saveDraft = () => Promise.reject(new Error('нет связи'));
  await expect(sendReply(repository, email, 'новое')).rejects.toThrow('нет связи');
  expect(calls).toEqual([]);
});
