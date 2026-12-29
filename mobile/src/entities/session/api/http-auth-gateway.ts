import { JsonObject, type HttpClient } from '@/shared/api';

import type { AuthGateway, StoredSession } from '../model/session-service';

export class HttpAuthGateway implements AuthGateway {
  private readonly http: HttpClient;

  constructor(http: HttpClient) {
    this.http = http;
  }

  async login(login: string, password: string): Promise<StoredSession> {
    const data = await this.http.post('/api/login', { body: { login, password } });
    const json = JsonObject.from(data);
    return { login: json.requiredString('login'), token: json.requiredString('token') };
  }

  async me(): Promise<string> {
    return JsonObject.from(await this.http.get('/api/me')).requiredString('login');
  }

  async logout(): Promise<void> {
    await this.http.post('/api/logout');
  }
}
