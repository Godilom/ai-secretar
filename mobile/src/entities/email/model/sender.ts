/** `Иван Петров <ivan@mail.ru>` → `ivan@mail.ru` */
export function senderAddress(from: string): string {
  return (/<([^>]+)>/.exec(from)?.[1] ?? from).trim();
}

/** `"Иван Петров" <ivan@mail.ru>` → «Иван Петров»; `ivan@mail.ru` → «ivan» */
export function senderName(from: string): string {
  const name = (/^([^<]+)</.exec(from.trim())?.[1] ?? '').replaceAll('"', '').trim();
  if (name !== '') return name;
  const address = senderAddress(from);
  return /^[^@]+/.exec(address)?.[0] ?? address;
}
