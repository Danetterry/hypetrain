export const feedName = (f) => f.title || f.route;
export const desc = (k) => (a, b) => (b[k] ?? -Infinity) - (a[k] ?? -Infinity);

export const fmt = (v, d = 2) => (v == null ? '—' : v.toFixed(d));
export const date = (t) =>
  new Date(t).toLocaleString('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
export const ago = (t) => {
  const m = (Date.now() - new Date(t)) / 6e4;
  return m < 60
    ? `${Math.max(1, m | 0)} мин`
    : m < 1440
      ? `${(m / 60) | 0} ч`
      : new Date(t).toLocaleDateString('ru', { day: 'numeric', month: 'short' });
};
export const plural = (n, [one, few, many]) =>
  n % 10 === 1 && n % 100 !== 11 ? one : n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 10 || n % 100 >= 20) ? few : many;
