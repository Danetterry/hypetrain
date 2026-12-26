// Template contents are inert, so parsing the article won't fetch the originals.
export function cacheMedia(html, base, feedId) {
  const template = document.createElement('template');
  template.innerHTML = html;
  function cached(raw) {
    const url = URL.parse(raw, base || undefined);
    if (!url || !['http:', 'https:'].includes(url.protocol)) return raw;
    const fragment = url.hash;
    url.hash = '';
    return location.origin + '/api/media?url=' + encodeURIComponent(url.href) +
      (feedId ? `&feed_id=${feedId}` : '') + fragment;
  }
  for (const el of template.content.querySelectorAll('img, video, audio, source')) {
    if (el.localName === 'img') el.decoding = 'async';
    if (el.localName === 'video' || el.localName === 'audio') el.preload = 'none';
    for (const attr of ['src', 'poster']) {
      const value = el.getAttribute(attr);
      if (value) el.setAttribute(attr, cached(value));
    }
    const set = el.getAttribute('srcset');
    if (set) {
      // Preserve width/density descriptors and commas inside data URLs.
      el.setAttribute('srcset', set.replace(/(^|,\s*)([^\s]+?)(?=,\s|\s|$)/g,
        (_, sep, src) => sep + cached(src)));
    }
  }
  return template.content;
}
