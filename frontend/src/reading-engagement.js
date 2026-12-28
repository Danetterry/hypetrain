export function trackReading(send, success, now = () => performance.now()) {
  // Accumulate only genuinely visible and focused reading.
  let elapsed = 0, started = null, timer, attempts = 0, retryAt = 0;
  let disposed = false, finished = false, sending = false;
  function pause() {
    clearTimeout(timer);
    if (started != null) {
      elapsed += Math.max(0, now() - started);
      started = null;
    }
  }
  function schedule() {
    pause();
    if (disposed || finished || sending || document.hidden || !document.hasFocus()) return;
    if (elapsed < 8000) {
      started = now();
      timer = setTimeout(schedule, Math.max(1, 8000 - elapsed));
    } else if (now() < retryAt) {
      timer = setTimeout(schedule, Math.max(1, retryAt - now()));
    } else void submit();
  }
  async function submit() {
    sending = true;
    attempts++;
    try {
      await send();
      finished = true;
      success();
    } catch (err) {
      if (attempts < 3 && (err.status == null || err.status >= 500))
        retryAt = now() + (attempts === 1 ? 2000 : 6000);
      else finished = true;
    } finally {
      sending = false;
      schedule();
    }
  }
  window.addEventListener('focus', schedule);
  window.addEventListener('blur', pause);
  document.addEventListener('visibilitychange', schedule);
  schedule();
  return () => {
    disposed = true;
    pause();
    window.removeEventListener('focus', schedule);
    window.removeEventListener('blur', pause);
    document.removeEventListener('visibilitychange', schedule);
  };
}
