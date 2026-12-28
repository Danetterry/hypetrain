// Coarse evidence of visible reading, not a preference label. Content length
// is estimated from displayed words, not bytes. No scroll offsets/text are sent.
export function expectedReadingMs(words) {
  return Math.min(1800000, Math.max(8000, words * 60000 / 220));
}
function countWords(text) {
  // Segmenter handles languages without spaces and Unicode text.
  if (typeof Intl.Segmenter === 'function') {
    let n = 0;
    for (const s of new Intl.Segmenter(undefined, { granularity: 'word' }).segment(text)) {
      if (s.isWordLike) n++;
      if (n >= 6600) break; // 30-minute normalization cap
    }
    return n;
  }
  return Math.min(6600, (text.match(/[\p{L}\p{N}]+/gu) || []).length);
}

export function trackReading(root, send, success, initial = {}, now = () => performance.now()) {
  let elapsed = 0, started = null, timer, activityUntil = now() + 30000;
  let disposed = false, sending = false, sent = initial.stage ?? '', lastFraction = initial.fraction ?? 0,
    attempts = 0, retryAt = 0, attempted = '';
  let frame, frameDoc, contentNode, cachedText = null, expected = 8000;
  let moved = false, reachedTop = false, reachedBottom = false;
  const active = () => !document.hidden && document.hasFocus();
  const inputEvents = ['pointerdown', 'wheel', 'touchmove', 'keydown'];
  const resize = new ResizeObserver(schedule);
  const mutation = new MutationObserver(schedule);
  resize.observe(root);
  mutation.observe(root, { childList: true, subtree: true });

  function pause() {
    clearTimeout(timer);
    if (started != null) {
      elapsed += Math.max(0, Math.min(now(), activityUntil) - started);
      started = null;
    }
  }
  function geometry() {
    const next = root.querySelector('iframe');
    if (next !== frame) {
      if (frame) { resize.unobserve(frame); frame.removeEventListener('load', schedule); }
      frame = next;
      if (frame) { resize.observe(frame); frame.addEventListener('load', schedule); }
    }
    const doc = frame?.contentDocument;
    if (doc !== frameDoc) {
      for (const e of inputEvents) frameDoc?.removeEventListener(e, input);
      frameDoc = doc;
      for (const e of inputEvents) frameDoc?.addEventListener(e, input, { passive: true });
      contentNode = null;
    }
    const main = doc?.querySelector('main');
    if (!main || !frame.getClientRects().length) return null;
    const fr = frame.getBoundingClientRect(), rr = root.getBoundingClientRect();
    const top = Math.max(0, rr.top), bottom = Math.min(innerHeight, rr.bottom);
    const visible = Math.max(0, Math.min(fr.bottom, bottom) - Math.max(fr.top, top));
    if (fr.height <= 1 || fr.width <= 1 || visible < Math.min(fr.height * .5, 80)) return null;
    // Do not repeatedly segment an unchanged long article on every scroll.
    if (contentNode !== main.lastElementChild || cachedText == null) {
      contentNode = main.lastElementChild;
      cachedText = main.innerText;
      expected = expectedReadingMs(countWords(cachedText));
    } else if (cachedText === '' || (elapsed < 1000 && cachedText !== main.innerText)) {
      cachedText = main.innerText;
      expected = expectedReadingMs(countWords(cachedText));
    }
    const atTop = fr.top >= top - 3;
    const atEnd = fr.bottom <= bottom + 3;
    if (atTop) reachedTop = true;
    // A short post can be fully visible without scrolling. Long posts require
    // deliberate input and top and end to actually be seen.
    if (atEnd && (atTop || (reachedTop && moved))) reachedBottom = true;
    return { expected, complete: reachedBottom };
  }

  function schedule() {
    pause();
    if (disposed || sent === 'done' || !active()) return;
    const g = geometry();
    if (!g || now() >= activityUntil) return;
    started = now();
    const doneAt = Math.max(8000, g.expected * .5);
    const target = elapsed >= doneAt && g.complete ? 'done' : elapsed >= 8000 && !sent ? 'reading' : '';
    if (target && !sending && (target !== attempted || now() >= retryAt)) {
      if (target !== attempted) { attempts = 0; attempted = target; }
      if (attempts < 3) void submit(target, g.expected);
    }
    // Only threshold, retry or idle deadlines; never an interval or DB poll.
    let delay = activityUntil - now();
    if (elapsed < 8000) delay = Math.min(delay, 8000 - elapsed);
    if (g.complete && elapsed < doneAt) delay = Math.min(delay, doneAt - elapsed);
    if (target && !sending && attempts < 3 && retryAt > now())
      delay = Math.min(delay, retryAt - now());
    timer = setTimeout(schedule, Math.max(1, delay));
  }
  async function submit(stage, expectedMs) {
    sending = true; attempts++;
    try {
      const fraction = Math.min(100, Math.max(stage === 'done' ? 50 : 1, Math.floor(elapsed / expectedMs * 100)));
      await send({ stage, fraction });
      sent = stage;
      lastFraction = Math.max(lastFraction, fraction);
      success(stage, lastFraction);
      retryAt = 0;
    } catch (err) {
      if (attempts < 3 && (err.status == null || err.status >= 500))
        retryAt = now() + (attempts === 1 ? 2000 : 6000);
      else attempts = 3;
    } finally {
      sending = false;
      schedule();
    }
  }
  function input(event) {
    if (!event.isTrusted) return;
    if (event.type === 'keydown' && !['ArrowDown','ArrowUp','PageDown','PageUp','Home','End',' '].includes(event.key)) return;
    if (['wheel','touchmove','keydown'].includes(event.type)) moved = true;
    pause();
    activityUntil = now() + 30000;
    schedule();
  }
  window.addEventListener('focus', schedule);
  window.addEventListener('blur', pause);
  window.addEventListener('resize', schedule);
  document.addEventListener('visibilitychange', schedule);
  root.addEventListener('scroll', schedule, { passive: true });
  for (const e of inputEvents) root.addEventListener(e, input, { passive: true });
  schedule();
  return () => {
    disposed = true; pause(); resize.disconnect(); mutation.disconnect();
    // Record a materially longer partial read when leaving the article.
    // One final aggregate update, never a progress/scroll event stream.
    const fraction = Math.min(100, Math.floor(elapsed / expected * 100));
    if (sent === 'reading' && !sending && fraction >= lastFraction + 10) {
      void send({ stage: 'reading', fraction })
        .then(() => success('reading', fraction)).catch(() => {});
    }
    window.removeEventListener('focus', schedule);
    window.removeEventListener('blur', pause);
    window.removeEventListener('resize', schedule);
    document.removeEventListener('visibilitychange', schedule);
    root.removeEventListener('scroll', schedule);
    for (const e of inputEvents) {
      root.removeEventListener(e, input);
      frameDoc?.removeEventListener(e, input);
    }
    frame?.removeEventListener('load', schedule);
  };
}
