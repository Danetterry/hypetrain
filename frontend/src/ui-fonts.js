import { writable } from 'svelte/store';

export const UI_FONT_FAMILY = 'Hypetrain UI';
export const PREVIEW_FONT_FAMILY = 'Hypetrain UI Preview';
export const VARIABLE_WEIGHT = '100 900';
export const MAX_FONT_BYTES = 5 * 1024 * 1024;
const STATIC_WEIGHTS = ['400', '500', '600', '700'];
const DB = 'hypetrain-ui-font';
const STORE = 'fonts';
const KEY = 'interface';
const empty = { ready: false, record: null, error: '', hasStored: false };
export const uiFontState = writable(empty);
let initialization, activeFaces = [];

// Validate size and container bounds before the browser's own font sanitizer.
// Only recognized single-font containers are accepted; nothing is executable,
// installed in the OS, sent to the server or fetched from a font provider.
export function validateFontBytes(bytes) {
  if (!(bytes instanceof ArrayBuffer) || bytes.byteLength < 12 || bytes.byteLength > MAX_FONT_BYTES)
    throw new Error('Допустимый размер каждого шрифта — от 12 байт до 5 МБ.');
  const v = new DataView(bytes);
  const signature = v.getUint32(0);
  const woff = signature === 0x774f4646, woff2 = signature === 0x774f4632;
  if (woff || woff2) {
    if (bytes.byteLength < (woff ? 44 : 48) || v.getUint32(8) !== bytes.byteLength || v.getUint16(12) === 0)
      throw new Error('Повреждённый файл WOFF или WOFF2.');
    return;
  }
  if (![0x00010000, 0x4f54544f, 0x74727565].includes(signature))
    throw new Error('Выберите файл WOFF2, WOFF, TTF или OTF.');
  const n = v.getUint16(4);
  if (!n || 12 + 16 * n > bytes.byteLength) throw new Error('Повреждённый файл TTF или OTF.');
  for (let i = 0; i < n; i++) {
    const offset = v.getUint32(12 + 16 * i + 8), size = v.getUint32(12 + 16 * i + 12);
    if (offset + size > bytes.byteLength) throw new Error('Повреждённый файл TTF или OTF.');
  }
}

export async function readUiFontFile(file, weight) {
  if (!file || file.size > MAX_FONT_BYTES || file.size < 12) throw new Error('Допустимый размер каждого шрифта — до 5 МБ.');
  const bytes = await file.arrayBuffer();
  validateFontBytes(bytes);
  return { weight, name: String(file.name).slice(0, 200), bytes };
}

function validateRecord(record, partial = false) {
  if (record?.version !== 1 || !['static', 'variable'].includes(record.mode) || !Array.isArray(record.faces)
      || !record.faces.length || record.faces.length > 4) throw new Error('Некорректный набор шрифтов.');
  const allowed = record.mode === 'variable' ? [VARIABLE_WEIGHT] : STATIC_WEIGHTS;
  const weights = new Set();
  for (const face of record.faces) {
    if (!face || !allowed.includes(face.weight) || weights.has(face.weight) || typeof face.name !== 'string')
      throw new Error('Некорректное начертание.');
    validateFontBytes(face.bytes);
    weights.add(face.weight);
  }
  if (!partial && record.mode === 'static' && !weights.has('400')) throw new Error('Выберите обычное начертание 400.');
}

export async function prepareUiFont(record, family = UI_FONT_FAMILY, partial = false) {
  validateRecord(record, partial);
  try {
    return await Promise.all(record.faces.map(({ bytes, weight }) => new FontFace(family, bytes, { weight, style: 'normal' }).load()));
  } catch {
    throw new Error('Браузер не смог прочитать этот шрифт. Попробуйте другой файл.');
  }
}

export function replaceUiFontFaces(previous, next) {
  for (const face of next) document.fonts.add(face);
  for (const face of previous) document.fonts.delete(face);
}

function openDatabase() {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(DB, 1);
    let failed = false;
    request.onupgradeneeded = () => request.result.createObjectStore(STORE);
    request.onerror = () => { failed = true; reject(request.error); };
    request.onblocked = () => { failed = true; reject(new Error('Хранилище заблокировано.')); };
    request.onsuccess = () => {
      const db = request.result;
      if (failed) db.close();
      else { db.onversionchange = () => db.close(); resolve(db); }
    };
  });
}

async function storedFont(action, value) {
  let db;
  try {
    db = await openDatabase();
    return await new Promise((resolve, reject) => {
      const tx = db.transaction(STORE, action === 'get' ? 'readonly' : 'readwrite');
      const store = tx.objectStore(STORE);
      const req = action === 'get' ? store.get(KEY) : action === 'put' ? store.put(value, KEY) : store.delete(KEY);
      tx.oncomplete = () => resolve(req.result);
      tx.onabort = () => reject(tx.error ?? new Error('Хранилище недоступно.'));
      tx.onerror = () => reject(tx.error ?? req.error);
    });
  } catch {
    throw new Error('Не удалось обратиться к хранилищу шрифтов этого браузера.');
  } finally { db?.close(); }
}

export function initializeUiFont() {
  if (!initialization) initialization = (async () => {
    let record;
    try {
      record = await storedFont('get');
      if (record) {
        const faces = await prepareUiFont(record);
        replaceUiFontFaces(activeFaces, faces);
        activeFaces = faces;
      }
      uiFontState.set({ ready: true, record: record ?? null, error: '', hasStored: !!record });
    } catch (error) {
      uiFontState.set({ ready: true, record: null, error: error.message, hasStored: !!record });
    }
  })();
  return initialization;
}

export async function saveUiFont(record) {
  await initializeUiFont();
  const faces = await prepareUiFont(record);
  // Save atomically before changing the active font; on quota/error the old UI stays intact.
  await storedFont('put', record);
  replaceUiFontFaces(activeFaces, faces);
  activeFaces = faces;
  uiFontState.set({ ready: true, record, error: '', hasStored: true });
}

export async function resetUiFont() {
  await initializeUiFont();
  await storedFont('delete');
  replaceUiFontFaces(activeFaces, []);
  activeFaces = [];
  uiFontState.set({ ready: true, record: null, error: '', hasStored: false });
}
