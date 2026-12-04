/* Flow Wrapped: shared by index.html and story.html.
   Logo paths, payload codec (base64url UTF-8 JSON) and payload validation.
   Nothing here touches the network or storage. */
'use strict';

/* ---- flow logo, from Facets-cloud/flow site/assets/flow-wordmark.svg (letters take currentColor) ---- */
const LETTER_PATHS = [
  'M5581 5724 c-163 -35 -286 -126 -351 -257 -45 -94 -60 -168 -60 -309 l0 -98 -210 0 -210 0 0 -115 0 -115 210 0 210 0 0 -660 0 -660 135 0 135 0 0 660 0 660 320 0 320 0 0 115 0 115 -321 0 -321 0 4 118 c4 94 9 128 28 170 51 116 149 159 347 149 65 -3 151 -11 191 -18 40 -6 74 -10 76 -8 3 2 7 54 11 116 l7 112 -23 6 c-154 35 -384 44 -498 19z',
  'M6470 5605 l0 -115 265 0 265 0 0 -875 0 -875 -265 0 -265 0 0 -115 0 -115 660 0 660 0 0 115 0 115 -260 0 -260 0 0 990 0 990 -400 0 -400 0 0 -115z',
  'M8562 5060 c-182 -48 -332 -170 -416 -341 -77 -156 -90 -222 -90 -444 0 -164 3 -201 22 -270 67 -242 218 -413 432 -489 80 -29 94 -31 235 -31 165 0 213 10 334 68 91 44 224 176 273 272 120 233 139 549 49 808 -36 103 -84 180 -161 258 -87 87 -178 139 -296 169 -104 27 -280 27 -382 0z m344 -241 c186 -70 284 -278 271 -578 -8 -201 -54 -328 -149 -417 -72 -67 -144 -97 -249 -102 -105 -5 -182 14 -257 65 -117 79 -173 197 -193 402 -23 245 44 478 166 574 105 83 277 106 411 56z'
];
const WAVE_PATH = 'M11380 5167 c-61 -17 -106 -46 -161 -104 -91 -96 -153 -228 -235 -501 -148 -497 -226 -697 -299 -760 -29 -26 -45 -32 -80 -32 -39 0 -50 5 -83 38 -56 56 -115 186 -193 430 -39 119 -93 287 -121 372 -52 160 -107 290 -151 355 -68 100 -165 173 -259 196 -43 10 -51 9 -68 -6 -18 -16 -20 -32 -20 -126 0 -108 0 -108 54 -134 89 -42 136 -132 226 -430 93 -309 190 -587 236 -676 58 -113 153 -217 232 -256 50 -24 69 -28 147 -28 116 0 177 28 262 119 108 115 180 281 299 686 140 475 202 600 298 600 90 0 150 -100 252 -420 162 -506 186 -576 235 -674 28 -57 72 -129 97 -161 152 -192 397 -207 557 -33 119 128 186 285 334 774 69 228 117 351 166 419 35 51 79 85 107 85 10 0 25 11 33 24 13 20 15 42 9 124 -6 91 -9 101 -30 112 -18 10 -33 10 -70 1 -111 -28 -201 -99 -269 -211 -74 -122 -109 -216 -270 -735 -47 -151 -125 -332 -165 -382 -55 -70 -127 -83 -182 -34 -76 67 -123 179 -268 636 -130 409 -183 526 -289 633 -30 30 -78 65 -106 78 -65 30 -163 39 -225 21z';
const LETTERS = LETTER_PATHS.map(d => `<path d="${d}"/>`).join('');
const WAVE = `<path fill="url(#flowWave)" d="${WAVE_PATH}"/>`;
/* The pages carry one hidden <svg><defs> with the #flowWave gradient. */
const G = inner => `<g transform="translate(0,901) scale(0.1,-0.1)" fill="currentColor">${inner}</g>`;
const logo = (kind, cls = 'logo-wm') => kind === 'wave'
  ? `<svg class="${cls}" viewBox="967 380 362 175" aria-hidden="true">${G(WAVE)}</svg>`
  : `<svg class="${cls}" viewBox="467 319 867 242" role="img" aria-label="flow">${G(LETTERS + WAVE)}</svg>`;
const paintLogos = root => root.querySelectorAll('[data-logo]').forEach(el => { el.innerHTML = logo(el.dataset.logo); el.style.display = 'inline-flex'; });

/* ---- HTML escaping: payload strings come from a link anyone can craft ---- */
const esc = s => String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

/* ---- base64url <-> UTF-8 JSON ---- */
function encodePayload(obj) {
  const bytes = new TextEncoder().encode(JSON.stringify(obj));
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}
function decodePayload(b64) {
  const bin = atob(b64.replace(/-/g, '+').replace(/_/g, '/'));
  const bytes = Uint8Array.from(bin, c => c.charCodeAt(0));
  return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes));
}

/* ---- validation: v must be 1 and tasks a count; everything else is optional and
   dropped when malformed, so the story never crashes on a partial payload. ---- */
const MAX_TEXT = 60;
const num = x => (typeof x === 'number' && Number.isFinite(x) && x >= 0) ? Math.round(x) : undefined;
const str = x => (typeof x === 'string' && x.trim()) ? x.trim().slice(0, MAX_TEXT) : undefined;
const pairs = (x, max) => Array.isArray(x)
  ? x.filter(p => Array.isArray(p) && str(p[0]) !== undefined && num(p[1]) !== undefined)
     .map(p => [str(p[0]), num(p[1])]).slice(0, max)
  : [];

/* Returns a clean payload, or null when the payload is not a v1 recap. */
function normalizePayload(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw) || raw.v !== 1) return null;
  const tasks = num(raw.tasks);
  if (tasks === undefined) return null;
  const D = {
    v: 1, tasks,
    year: num(raw.year) || new Date().getFullYear(),
    name: str(raw.name),
    done: num(raw.done), activeDays: num(raw.activeDays),
    projects: pairs(raw.projects, 5).filter(p => p[1] > 0),
    harness: pairs(raw.harness, 10).filter(p => p[1] > 0),
    peakHour: num(raw.peakHour) !== undefined && raw.peakHour <= 23 ? num(raw.peakHour) : undefined,
    peakDay: str(raw.peakDay),
    autoRuns: num(raw.autoRuns), delegated: num(raw.delegated), agentMessages: num(raw.agentMessages)
  };
  if (Array.isArray(raw.months) && raw.months.length === 12 && raw.months.every(m => num(m) !== undefined) && raw.months.some(m => m > 0))
    D.months = raw.months.map(num);
  const bd = raw.biggestDay;
  if (bd && str(bd.date) && num(bd.tasks) !== undefined) D.biggestDay = { date: str(bd.date), tasks: num(bd.tasks) };
  const nt = raw.night;
  if (nt && num(nt.tasks)) D.night = { tasks: num(nt.tasks), latest: str(nt.latest) };
  const ps = raw.persona;
  if (ps && str(ps.name)) D.persona = { name: str(ps.name), line: typeof ps.line === 'string' ? ps.line.trim().slice(0, 200) : '' };
  return D;
}

const MIN_TASKS = 10;
