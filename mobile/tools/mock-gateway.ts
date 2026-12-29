/**
 * Шлюз-имитация для разработки: приложение можно смотреть без почты, Ollama и Google.
 *   npm run mock     → http://127.0.0.1:8080, логин daniyal, пароль secret-password
 * Письма выдуманные. Каждые 40 секунд «приходит» новое.
 */
import { createServer } from 'node:http';

import { fillDemoMailbox, receiveDemoEmail } from '../src/app/demo/demo-mailbox.ts';
import { GatewayEmulator } from '../src/app/demo/gateway-emulator.ts';

const PORT = Number(process.env.PORT ?? 8080);

const gateway = new GatewayEmulator();
fillDemoMailbox(gateway);

let nextUid = 200;
if (process.env.QUIET !== '1') {
  setInterval(() => {
    nextUid++;
    receiveDemoEmail(gateway, nextUid);
  }, 40_000);
}

createServer((request, response) => {
  const chunks: Buffer[] = [];
  request.on('data', (chunk: Buffer) => chunks.push(chunk));
  request.on('end', () => {
    response.setHeader('Access-Control-Allow-Origin', '*');
    response.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type');
    if (request.method === 'OPTIONS') {
      response.writeHead(204).end();
      return;
    }
    void gateway
      .handle({
        method: request.method ?? 'GET',
        path: request.url ?? '/',
        token: request.headers.authorization?.replace(/^Bearer /, '') ?? null,
        body: Buffer.concat(chunks).toString('utf8'),
      })
      .then(({ status, body }) => {
        response.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8' });
        response.end(body === undefined ? '' : JSON.stringify(body));
      });
  });
}).listen(PORT, '0.0.0.0', () => {
  console.log(`Шлюз-имитация: http://127.0.0.1:${String(PORT)} — daniyal / secret-password`);
});
