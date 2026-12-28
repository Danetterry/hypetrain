export const operations = {
  preview: 'Предпросмотр', add: 'Добавление / сохранение', refresh: 'Обновление фида', catalog: 'Каталог адаптеров', resolve: 'Поиск маршрутов RSSHub',
};
export const sources = {
  'rsshub/twitter': 'RSSHub / X (Twitter)', rsshub: 'RSSHub', 'rss-bridge/reddit': 'RSS-Bridge / Reddit',
  'rss-bridge': 'RSS-Bridge', 'reddit-api': 'Reddit API', rss: 'RSS / Atom', auto: 'Авто', html: 'HTML',
  json: 'JSON API', unknown: 'Не определён',
};
export const transports = {
  direct: 'Прямое подключение', xray: 'Xray', tor: 'Tor', proxy: 'Прокси', fixed: 'Закреплённый прокси',
  default: 'По умолчанию', unknown: 'Не определён',
};
export const categories = {
  dns: 'DNS', connect: 'Соединение', timeout: 'Тайм-аут', http: 'HTTP',
  auth: 'Авторизация / доступ', rate_limit: 'Лимит запросов', parse: 'Разбор ответа',
  empty: 'Нет публикаций', invalid: 'Параметры источника', storage_full: 'Хранилище заполнено', internal: 'Внутренняя ошибка',
};

const known = (values, input, fallback) => Object.hasOwn(values, input) ? input : fallback;
// The server emits fixed, sanitized message/action phrases. Never use extra
// response fields, HTML markup, URLs, or raw error strings as journal entries.
const phrase = (value) => typeof value === 'string' && value.length <= 600 &&
  !/[<>\u0000-\u001f\u007f]|(?:https?|socks5):\/\/|(?:token|secret|password|authorization)\s*[:=]/i.test(value)
  ? value : '';

export function safeJournal(records) {
  if (!Array.isArray(records)) throw new Error('Неверный формат журнала');
  return records.slice(0, 180).filter((entry) => entry && typeof entry === 'object').map((entry, index) => {
    const time = typeof entry.time === 'string' ? Date.parse(entry.time) : NaN;
    return {
      id: Number.isSafeInteger(entry.id) && entry.id >= 0 ? entry.id : 'local-' + index,
      time: Number.isFinite(time) ? new Date(time).toISOString() : null,
      operation: known(operations, entry.operation, null),
      source: known(sources, entry.source, 'unknown'),
      feed_id: Number.isSafeInteger(entry.feed_id) && entry.feed_id >= 0 ? entry.feed_id : null,
      transport: known(transports, entry.transport, 'unknown'),
      outcome: entry.outcome === 'ok' ? 'ok' : entry.outcome === 'error' ? 'error' : 'unknown',
      category: known(categories, entry.category, null),
      http_status: Number.isInteger(entry.http_status) && entry.http_status >= 100 && entry.http_status <= 599
        ? entry.http_status : null,
      message: phrase(entry.message),
      action: phrase(entry.action),
    };
  });
}

export function copyJournalEntry(entry) {
  // Rebuild the copy text from the same sanitized schema, not the API object.
  const [safe] = safeJournal([entry]);
  return JSON.stringify(safe, null, 2);
}
