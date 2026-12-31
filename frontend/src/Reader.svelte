<script>
  import MarkdownIt from 'markdown-it';
  import { cacheMedia } from './media.js';
  import fonts from './gauge.css?inline';

  let { item, title, dark, url, feedId, onShortcut } = $props();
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
  const base = $derived(item?.url || url);
  const content = $derived(cacheMedia(item?.content_html || renderText(item?.content_text || '', base), base, feedId));
  let main = $state.raw();
  $effect(() => {
    if (main) main.firstElementChild.textContent = title;
  });
  $effect(() => {
    if (main) main.lastElementChild.replaceChildren(main.ownerDocument.importNode(content, true));
  });
  const doc = `<!doctype html><html lang="ru"><head><base target="_blank"><style>
    ${fonts}
    html{background:#f2f3f4;color:#111;color-scheme:light}
    html.dark{background:#151618;color:#eceeef;color-scheme:dark}
    body{margin:0;font:18px/1.62 "Gauge",Georgia,serif;overflow-wrap:anywhere}
    body *{font-family:"Gauge",Georgia,serif!important}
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
  </style></head><body><main><h1></h1><div></div></main></body></html>`;

  // Only the empty shell participates in iframe load. Insert inert, rewritten
  // nodes directly into the sandbox, then grow the frame as media arrives.
  function fit(frame) {
    let observer, source;
    // Keyboard events do not cross the sandboxed document. Forward only the
    // reader's own trusted shortcuts; keep typing and native media keys local.
    function shortcut(event) {
      if (!event.isTrusted || event.isComposing || event.defaultPrevented || source?.fullscreenElement ||
          typeof event.target?.closest !== 'function' || event.target.closest('input,textarea,select,button,audio,video,[contenteditable]:not([contenteditable="false"])')) return;
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.code === 'KeyK') onShortcut?.(event);
      else if (!event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey &&
          (event.key === 'Escape' || event.code === 'KeyJ' || event.code === 'KeyK' || /^[1-5]$/.test(event.key)))
        onShortcut?.(event);
    }
    frame.onload = () => {
      observer?.disconnect();
      source?.removeEventListener('keydown', shortcut);
      source = frame.contentDocument;
      main = source?.querySelector('main');
      if (!main) return;
      source.addEventListener('keydown', shortcut);
      syncTheme(frame, dark);
      observer = new ResizeObserver(([entry]) => {
        frame.style.height = Math.ceil(entry.target.getBoundingClientRect().height) + 'px';
      });
      observer.observe(main);
    };
    return {
      destroy() {
        observer?.disconnect();
        source?.removeEventListener('keydown', shortcut);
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
