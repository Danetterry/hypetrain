export async function api(path, { onResponse, ...opts } = {}) {
  let response;
  try {
    response = await fetch('/api' + path, { signal: AbortSignal.timeout(30000), ...opts });
  } catch (err) {
    throw new Error(err.name === 'TimeoutError' ? 'Сервер не ответил за 30 секунд' : 'Нет соединения с сервером');
  }
  if (!response.ok) {
    const message = (await response.text()).trim();
    const error = new Error(message && !message.startsWith('<') ? message : 'Ошибка сервера HTTP ' + response.status);
    error.status = response.status;
    throw error;
  }
  onResponse?.(response);
  if (response.status === 204 && response.headers.has('X-Feed-ID')) return Number(response.headers.get('X-Feed-ID'));
  if (response.status === 204 || response.status === 202) return;
  if (!response.headers.get('content-type')?.includes('json')) {
    throw new Error('Сервер вернул неожиданный ответ');
  }
  return response.json();
}

export const send = (method, path, body, options = {}) =>
  api(path, { ...options, method, headers: { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) });
