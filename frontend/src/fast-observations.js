// Only local, coarse states. No event stream, device fingerprint, or polling.
const stageNumber = { served: 1, seen: 2, reading: 3, done: 4 };
const active = () => !document.hidden && document.hasFocus();

export function observationQueue(send, enabled) {
  const done = new Map(), pending = new Map();
  let timer, sending = false, failures = 0, disposed = false, generation = 0;
  const schedule = (ms = 400) => {
    clearTimeout(timer); timer = undefined;
    if (!disposed && enabled() && active() && !sending && pending.size)
      timer = setTimeout(flush, ms);
  };
  function enqueue(id, stage) {
    if (disposed || !enabled() || !Number.isSafeInteger(id) || id <= 0) return;
    const prev = done.get(id), queued = pending.get(id);
    if ((prev && Date.now() - prev.time < (prev.ttl ?? 3600000) && stageNumber[prev.stage] >= stageNumber[stage]) ||
        (queued && stageNumber[queued.stage] >= stageNumber[stage])) return;
    if (pending.size >= 480 && !pending.has(id)) {
      const drop = [...pending].find(([, e]) => e.stage === 'served')?.[0] ?? pending.keys().next().value;
      pending.delete(drop);
    }
    pending.set(id, { id, stage });
    if (!timer && !sending) schedule();
  }
  async function flush() {
    timer = undefined;
    if (disposed || sending || !enabled() || !active() || !pending.size) return;
    const g = generation, events = [...pending.values()].slice(0, 50);
    sending = true;
    try {
      await send({ events });
      if (g !== generation) return;
      for (const event of events) {
        const queued = pending.get(event.id);
        if (queued && stageNumber[queued.stage] <= stageNumber[event.stage]) pending.delete(event.id);
        // Update insertion order for the bounded one-hour local cache.
        done.delete(event.id);
        done.set(event.id, { stage: event.stage, time: Date.now() });
      }
      while (done.size > 1200) done.delete(done.keys().next().value);
      failures = 0;
    } catch (error) {
      if (g !== generation) return;
      failures++;
      if (failures >= 3 || (error.status && error.status < 500)) {
        for (const event of events) {
          const queued = pending.get(event.id);
          if (queued && stageNumber[queued.stage] <= stageNumber[event.stage]) pending.delete(event.id);
          // Repeated list refreshes must not restart a failed batch forever.
          // A higher (real) observation may still be sent immediately.
          const previous = done.get(event.id);
          if (!previous || stageNumber[previous.stage] < stageNumber[event.stage] ||
              Date.now() - previous.time >= (previous.ttl ?? 3600000)) {
            done.delete(event.id);
            done.set(event.id, { stage: event.stage, time: Date.now(), ttl: 300000 });
          }
        }
        while (done.size > 1200) done.delete(done.keys().next().value);
        failures = 0;
      }
    } finally {
      sending = false;
      if (g === generation) schedule(failures === 1 ? 2000 : failures === 2 ? 6000 : 400);
      else schedule();
    }
  }
  function wake() { schedule(failures === 1 ? 2000 : failures === 2 ? 6000 : 400); }
  window.addEventListener('focus', wake);
  document.addEventListener('visibilitychange', wake);
  return {
    enqueue,
    reset() {
      generation++;
      clearTimeout(timer); timer = undefined;
      pending.clear(); done.clear(); failures = 0;
    },
    dispose() {
      disposed = true;
      this.reset();
      window.removeEventListener('focus', wake);
      document.removeEventListener('visibilitychange', wake);
    },
  };
}

// One observer and one set of focus listeners for hundreds of rendered rows.
export function visiblePosts(onSeen) {
  const nodes = new Map();
  function clear(entry) { clearTimeout(entry.timer); entry.timer = undefined; }
  function schedule(entry) {
    clear(entry);
    if (!entry.id || !entry.visible || !active()) return;
    entry.timer = setTimeout(() => {
      entry.timer = undefined;
      if (entry.id && entry.visible && active() && entry.node.getClientRects().length)
        onSeen(entry.id);
    }, 600);
  }
  const io = new IntersectionObserver(entries => {
    for (const hit of entries) {
      const entry = nodes.get(hit.target);
      if (!entry) continue;
      entry.visible = hit.isIntersecting && hit.intersectionRatio >= .5;
      schedule(entry);
    }
  }, { threshold: .5 });
  const change = () => nodes.forEach(schedule);
  window.addEventListener('focus', change);
  window.addEventListener('blur', change);
  document.addEventListener('visibilitychange', change);
  return {
    watch(node, id) {
      const entry = { node, id, visible: false };
      nodes.set(node, entry);
      if (id) io.observe(node);
      return {
        update(next) {
          if (entry.id === next) return;
          clear(entry); io.unobserve(node);
          entry.id = next; entry.visible = false;
          if (next) io.observe(node);
        },
        destroy() { clear(entry); io.unobserve(node); nodes.delete(node); },
      };
    },
    dispose() {
      io.disconnect(); nodes.forEach(clear); nodes.clear();
      window.removeEventListener('focus', change);
      window.removeEventListener('blur', change);
      document.removeEventListener('visibilitychange', change);
    },
  };
}
