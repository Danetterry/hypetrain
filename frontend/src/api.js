const timeoutFailure = (error, signal) => error?.name === 'TimeoutError' || signal?.reason?.name === 'TimeoutError';

function readFailure(error, signal) {
  if (timeoutFailure(error, signal)) return 'Не удалось получить полный ответ сервера за 30 секунд';
  if (signal?.aborted) return 'Запрос отменён';
  return 'Не удалось дочитать ответ сервера. Проверьте соединение и повторите запрос';
}

export async function api(path, { onResponse, signal = AbortSignal.timeout(30000), ...opts } = {}) {
  let response;
  try {
    response = await fetch('/api' + path, { ...opts, signal });
  } catch (err) {
    throw new Error(timeoutFailure(err, signal) ? 'Сервер не ответил за 30 секунд'
      : signal?.aborted ? 'Запрос отменён' : 'Нет соединения с сервером');
  }
  if (!response.ok) {
    let message;
    try {
      const text = (await response.text()).trim();
      message = text && !text.startsWith('<') ? text : 'Ошибка сервера HTTP ' + response.status;
    } catch (err) {
      message = 'HTTP ' + response.status + ': ' + readFailure(err, signal);
    }
    const error = new Error(message);
    error.status = response.status;
    throw error;
  }
  onResponse?.(response);
  if (response.status === 204 && response.headers.has('X-Feed-ID')) return Number(response.headers.get('X-Feed-ID'));
  if (response.status === 204 || response.status === 202) return;
  if (!response.headers.get('content-type')?.toLowerCase().includes('json')) {
    throw new Error('Сервер вернул неожиданный ответ');
  }
  try {
    return await response.json();
  } catch (err) {
    if (err instanceof SyntaxError && !signal?.aborted)
      throw new Error('Сервер вернул некорректный JSON. Повторите запрос');
    throw new Error(readFailure(err, signal));
  }
}

export const send = (method, path, body, options = {}) =>
  api(path, { ...options, method, headers: { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) });
