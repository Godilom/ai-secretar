import { AppError, errorMessage, isAppError } from './app-error';

it('свою ошибку показываем как есть, чужую — общими словами', () => {
  expect(errorMessage(new AppError('network', 'Шлюз недоступен'))).toBe('Шлюз недоступен');
  expect(errorMessage(new TypeError('undefined is not a function'))).toBe(
    'Что-то пошло не так — попробуй ещё раз',
  );
});

it('isAppError различает виды', () => {
  const error = new AppError('conflict', 'сейчас нельзя');
  expect(isAppError(error)).toBe(true);
  expect(isAppError(error, 'conflict')).toBe(true);
  expect(isAppError(error, 'network')).toBe(false);
  expect(isAppError(new Error('x'))).toBe(false);
});
