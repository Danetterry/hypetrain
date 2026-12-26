<script>
  import MarkdownIt from 'markdown-it';
  import cyr from '@fontsource/pt-serif/files/pt-serif-cyrillic-400-normal.woff2?url';
  import latin from '@fontsource/pt-serif/files/pt-serif-latin-400-normal.woff2?url';
  import cyrBold from '@fontsource/pt-serif/files/pt-serif-cyrillic-700-normal.woff2?url';
  import latinBold from '@fontsource/pt-serif/files/pt-serif-latin-700-normal.woff2?url';

  let { item, title, dark } = $props();
  const fonts = [latin, cyr, latinBold, cyrBold]
    .map(
      (url, i) =>
        `@font-face{font-family:"PT Serif";src:url("${url}");font-weight:${i < 2 ? 400 : 700};unicode-range:${i % 2 ? 'U+0400-052F' : 'U+0000-03FF,U+2000-206F'}}`,
    )
    .join('');
  const esc = (text = '') => text.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[c]);
  function renderText(text, url) {
    const md = new MarkdownIt({ html: false, breaks: true, linkify: true });
    // Resolve relative links against the article, never the local app.
    md.normalizeLink = (href) => URL.parse(href, url || undefined)?.href ?? '';
    md.validateLink = (href) => /^(https?:|mailto:)/i.test(href);
    return md.render(text);
  }
  // Switch the existing document in place so media and scroll position survive a theme change.
  let frame = $state();
  function syncTheme(node, isDark) {
    node?.contentDocument?.documentElement?.classList.toggle('dark', isDark);
  }
  $effect(() => syncTheme(frame, dark));
  const doc = $derived(`<!doctype html><html lang="ru"><head><base target="_blank"><style>
    ${fonts}
    html{background:#f2f3f4;color:#111;color-scheme:light}
    html.dark{background:#151618;color:#eceeef;color-scheme:dark}
    body{margin:0;font:18px/1.62 "PT Serif",Georgia,serif;overflow-wrap:anywhere}
    body *{font-family:"PT Serif",Georgia,serif!important}
    main{display:flow-root;padding:2px}
    h1{margin:0 0 24px;font-size:clamp(26px,5vw,36px);line-height:1.16;letter-spacing:-.027em}
    p,blockquote{margin:0 0 1em}
    a{color:inherit;text-underline-offset:3px}
    img,video,iframe,table,svg{max-width:100%}img,video{height:auto}
    table{border-collapse:collapse;margin-bottom:1em}th,td{border:1px solid #8887;padding:5px 10px}
    body code,body pre,body pre *{font:0.9em/1.5 ui-monospace,monospace!important}
    body pre code{font-size:inherit!important} :not(pre)>code{background:#8882;padding:.1em .25em}
    pre,table{display:block;overflow:auto}pre{font-size:14px;padding:12px;background:#8882}
    blockquote{border-left:2px solid #888;padding-left:16px}
    @media(max-width:450px){body{font-size:17px}}
  </style></head><body><main><h1>${esc(title)}</h1>${item?.content_html || renderText(item?.content_text || '', item?.url)}</main></body></html>`);
  function fit(frame) {
    let observer;
    frame.onload = () => {
      observer?.disconnect();
      syncTheme(frame, dark);
      const body = frame.contentDocument.body;
      observer = new ResizeObserver(() => (frame.style.height = Math.ceil(body.getBoundingClientRect().height) + 'px'));
      observer.observe(body);
    };
    return {
      destroy() {
        observer?.disconnect();
        frame.onload = null;
      },
    };
  }
</script>

<iframe
  title="Текст статьи"
  sandbox="allow-popups allow-popups-to-escape-sandbox allow-same-origin"
  srcdoc={doc}
  bind:this={frame}
  use:fit
  scrolling="no"
  class="block w-full h-0"
></iframe>
