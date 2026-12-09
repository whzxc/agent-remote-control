import { t, type MessageKey } from './i18n';
import en from './locales/en.json';
import zhCN from './locales/zh-CN.json';

const messagePatterns = Object.entries({ en, 'zh-CN': zhCN }).flatMap(([, messages]) =>
  Object.entries(messages).map(([key, message]) => {
    const names: string[] = [];
    const pattern = message.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\\\{(\w+)\\\}/g, (_match, name: string) => {
      names.push(name);
      return name === 'count' || name === 'minutes' ? '(\\d+(?:\\.\\d+)?)' : '(.*?)';
    });
    const base = key.replace(/\.(zero|one|two|few|many|other)$/, '');
    return {
      key: (Object.hasOwn(messages, base) ? base : key) as MessageKey,
      message,
      names,
      pattern: new RegExp(`^${pattern}$`, 's'),
    };
  }),
);
export function displayMessage(message: string | undefined | null, depth = 0): string {
  if (!message) return '';
  const exact = messagePatterns.find((entry) => entry.message === message);
  if (exact) return t(exact.key);
  for (const entry of messagePatterns) {
    if (!entry.names.length) continue;
    const match = message.match(entry.pattern);
    if (match)
      return t(
        entry.key,
        Object.fromEntries(
          entry.names.map((name, index) => [
            name,
            name === 'count'
              ? Number(match[index + 1])
              : depth < 3
                ? displayMessage(match[index + 1]!, depth + 1)
                : match[index + 1]!,
          ]),
        ),
      );
  }
  return message;
}
