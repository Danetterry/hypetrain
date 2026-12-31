<script>
  import { onDestroy } from 'svelte';
  import Icon from './Icon.svelte';
  import { uiFontState, PREVIEW_FONT_FAMILY, VARIABLE_WEIGHT, readUiFontFile, prepareUiFont,
    replaceUiFontFaces, saveUiFont, resetUiFont } from './ui-fonts.js';

  let mode = $state('static'), draft = $state({}), previewReady = $state(false), initialized = $state(false);
  let busy = $state(false), error = $state(''), notice = $state(''), alive = true;
  let previewFaces = [];
  const staticSlots = [['400', 'Обычный · 400'], ['500', 'Средний · 500'], ['600', 'Полужирный · 600'], ['700', 'Жирный · 700']];
  let slots = $derived(mode === 'variable' ? [[VARIABLE_WEIGHT, 'Вариативный · 100–900']] : staticSlots);
  let canApply = $derived(!!draft[mode === 'variable' ? VARIABLE_WEIGHT : '400']);
  function clearPreview() {
    replaceUiFontFaces(previewFaces, []);
    previewFaces = [];
    previewReady = false;
  }
  function setDraft(record) {
    mode = record?.mode ?? 'static';
    draft = Object.fromEntries((record?.faces ?? []).map(f => [f.weight, f]));
    clearPreview();
  }
  $effect(() => {
    if ($uiFontState.ready && !initialized) {
      setDraft($uiFontState.record);
      initialized = true;
    }
  });
  onDestroy(() => { alive = false; replaceUiFontFaces(previewFaces, []); });
  function bundle(next = draft) {
    return { version: 1, mode, faces: Object.values(next).map(({ weight, name, bytes }) => ({ weight, name, bytes })) };
  }
  function changeMode(e) {
    mode = e.currentTarget.value;
    draft = {};
    clearPreview();error = notice = '';
  }
  async function updateDraft(next) {
    const record = bundle(next);
    const faces = record.faces.length ? await prepareUiFont(record, PREVIEW_FONT_FAMILY, true) : [];
    if (!alive) return;
    replaceUiFontFaces(previewFaces, faces);
    previewFaces = faces;
    draft = next;previewReady = !!faces.length;
  }
  async function choose(e, weight) {
    const file = e.currentTarget.files?.[0];
    e.currentTarget.value = '';
    if (!file || busy) return;
    busy = true;error = notice = '';
    try { const face = await readUiFontFile(file, weight); await updateDraft({ ...draft, [weight]: face }); }
    catch (err) { error = err.message; }
    finally { busy = false; }
  }
  async function remove(weight) {
    busy = true;error = notice = '';
    try { const next = { ...draft }; delete next[weight]; await updateDraft(next); }
    catch (err) { error = err.message; }
    finally { busy = false; }
  }
  async function apply() {
    if (busy || !canApply) return;
    busy = true;error = notice = '';
    try { await saveUiFont(bundle());clearPreview();notice = 'Шрифт применён в этом браузере.'; }
    catch (err) { error = err.message; }
    finally { busy = false; }
  }
  async function reset() {
    if (busy) return;
    busy = true;error = notice = '';
    try { await resetUiFont();setDraft(null);notice = 'Возвращён шрифт Inter.'; }
    catch (err) { error = err.message; }
    finally { busy = false; }
  }
</script>

<section class="card font-settings" aria-label="Шрифт интерфейса">
  <h2 class="card-h"><Icon name="tune" />Шрифт интерфейса</h2>
  <div class="panel-body grid gap-4 min-w-0">
    <div class="grid gap-1">
      <strong data-font-current class="wrap-anywhere">{$uiFontState.record ? 'Подключён свой шрифт' : 'Inter'}</strong>
      <span class="text-mute text-sm">Файлы остаются в этом браузере и не передаются на сервер. Используйте шрифты, которые вам разрешено применять. Gauge в статьях не меняется.</span>
    </div>
    {#if !$uiFontState.ready}<p role="status" class="text-mute text-sm">Проверяем сохранённый шрифт…</p>{:else}
      {#if $uiFontState.error}<p class="text-error text-sm" role="alert">{$uiFontState.error}</p>{/if}
      <div class="grid gap-2 min-w-0">
        <label for="ui-font-mode">Тип файла</label>
        <select id="ui-font-mode" class="field" value={mode} onchange={changeMode} disabled={busy}>
          <option value="static">Отдельные начертания</option>
          <option value="variable">Вариативный шрифт</option>
        </select>
        <p class="text-mute text-sm">{mode === 'static' ? 'Обычное начертание обязательно, дополнительные веса по желанию.' : 'Выберите именно вариативный файл с осью толщины.'} WOFF2, WOFF, TTF или OTF, до 5 МБ на файл.</p>
      </div>
      <div class="grid gap-2" aria-label="Начертания">
        {#each slots as [weight, label] (weight)}
          <div class="font-file-row grid gap-1 min-w-0">
            <span class="text-sm font-semibold">{label}</span>
            <div class="flex items-center gap-2 min-w-0">
              <span class="font-file-name text-sm flex-1 min-w-0 truncate" title={draft[weight]?.name ?? ''}>{draft[weight]?.name ?? 'Нет файла'}</span>
              <input id={'ui-font-file-' + weight.replace(' ', '-')} type="file" accept=".woff2,.woff,.ttf,.otf" aria-label={'Файл ' + label} onchange={e => choose(e, weight)} hidden disabled={busy} />
              <button type="button" class="btn" aria-label={'Выбрать ' + label} disabled={busy} onclick={() => document.getElementById('ui-font-file-' + weight.replace(' ', '-')).click()}>Выбрать</button>
              {#if draft[weight]}<button type="button" class="icon-btn" aria-label={'Удалить ' + label} title={'Удалить ' + label} disabled={busy} onclick={() => remove(weight)}><Icon name="close" /></button>{/if}
            </div>
          </div>
        {/each}
      </div>
      <div class="font-sample border border-line rounded-md panel-inset py-3 min-w-0" aria-label="Предпросмотр шрифта" class:preview-font={previewReady}>
        <span class="text-sm text-mute">Предпросмотр</span>
        <p class="text-2xl font-bold wrap-anywhere">Hypetrain · Все статьи</p>
        <p class="font-normal wrap-anywhere">Ёж, щука, юный учёный. 0123456789</p>
        <p class="font-semibold wrap-anywhere">Быстрая лента · 5.00</p>
      </div>
      {#if error}<p class="text-error text-sm" role="alert">{error}</p>{/if}
      {#if notice}<p class="text-ok text-sm" role="status">{notice}</p>{/if}
      <div class="flex flex-wrap gap-2">
        <button type="button" class="btn btn-primary flex-1" disabled={busy || !canApply} onclick={apply}>Применить шрифт</button>
        <button type="button" class="btn flex-1" disabled={busy || (!$uiFontState.hasStored && !$uiFontState.error && !Object.keys(draft).length)} onclick={reset}>Вернуть Inter</button>
      </div>
    {/if}
  </div>
</section>
<style>
  .font-file-row { border-bottom: 1px solid var(--rule); padding-bottom: var(--s2); }
  .font-file-name { color: var(--muted); }
  .font-sample { background: var(--color-base-200); }
  .font-sample.preview-font, .font-sample.preview-font * { font-family: 'Hypetrain UI Preview', Inter, sans-serif; }
</style>
