import { AppError } from '@/shared/lib/app-error';

/**
 * Чтение ответа сервера без any и без веры на слово.
 * Без нужной структуры работать нельзя — это ошибка; пропавшее поле — просто пустое значение.
 */
export class JsonObject {
  private readonly data: Record<string, unknown>;

  private constructor(data: Record<string, unknown>) {
    this.data = data;
  }

  static from(value: unknown): JsonObject {
    if (typeof value !== 'object' || value === null || Array.isArray(value)) {
      throw new AppError('invalid-response', 'Шлюз прислал непонятный ответ');
    }
    return new JsonObject({ ...value });
  }

  static list(value: unknown): JsonObject[] {
    if (!Array.isArray(value)) {
      throw new AppError('invalid-response', 'Шлюз прислал непонятный ответ');
    }
    return value.map((item) => JsonObject.from(item));
  }

  string(key: string): string {
    const value = this.data[key];
    return typeof value === 'string' ? value : '';
  }

  boolean(key: string): boolean {
    return this.data[key] === true;
  }

  requiredNumber(key: string): number {
    const value = this.data[key];
    if (typeof value !== 'number') {
      throw new AppError('invalid-response', `В ответе шлюза нет поля ${key}`);
    }
    return value;
  }

  requiredString(key: string): string {
    const value = this.string(key);
    if (value === '') throw new AppError('invalid-response', `В ответе шлюза нет поля ${key}`);
    return value;
  }

  list(key: string): JsonObject[] {
    return JsonObject.list(this.data[key]);
  }
}
