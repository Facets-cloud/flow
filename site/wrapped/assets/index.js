/* Flow Wrapped landing page: copy buttons, drop zone, and the link states
   (#error=bad-link, #empty=<n>) that story.html sends people back with. */
'use strict';

paintLogos(document);

/* The privacy diagram shows this site's real address when served over http(s). */
if (/^https?:$/.test(location.protocol)) document.getElementById('siteUrl').textContent = location.origin + location.pathname.replace(/[^/]*$/, '') + 'story.html';

async function copy(btn, text) {
  const label = btn.dataset.label || (btn.dataset.label = btn.textContent);
  try { await navigator.clipboard.writeText(text); btn.textContent = 'Copied'; }
  catch { btn.textContent = 'Select and copy'; }
  setTimeout(() => { btn.textContent = label; }, 2000);
}
document.getElementById('copy').onclick = e => copy(e.currentTarget, 'flow wrapped');
document.querySelectorAll('[data-copy]').forEach(b => { b.onclick = () => copy(b, b.dataset.copy); });

/* ---- states ---- */
const $ = id => document.getElementById(id);
const ERRORS = {
  'bad-link': ['That link is incomplete', 'The part after <code>#d=</code> was cut off, often by a chat app that shortened it. Run <code>flow wrapped</code> again, or drop the JSON file instead.'],
  'bad-file': ["That file isn't a wrapped.json", 'Make a fresh one with <code>flow wrapped --out wrapped.json</code> and drop it here.']
};
function setState(which, opts = {}) {
  $('stateLoading').hidden = which !== 'loading';
  $('stateError').hidden = which !== 'error';
  $('stateEmpty').hidden = which !== 'empty';
  if (which === 'error') { const [t, b] = ERRORS[opts.kind] || ERRORS['bad-link']; $('errTitle').textContent = t; $('errBody').innerHTML = b; }
  if (which === 'empty') { $('emptyCount').textContent = opts.n.toLocaleString('en-US'); $('emptyYear').textContent = opts.year; }
  if (which === 'error' || which === 'empty') {
    const el = which === 'error' ? $('stateError') : $('stateEmpty');
    document.getElementById('drop').scrollIntoView({ behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    el.focus({ preventScroll: true });
  }
}
function fromHash() {
  const h = new URLSearchParams(location.hash.slice(1));
  if (h.has('error')) setState('error', { kind: h.get('error') });
  else if (h.has('empty')) setState('empty', { n: Math.max(0, parseInt(h.get('empty'), 10) || 0), year: parseInt(h.get('year'), 10) || new Date().getFullYear() });
  else return;
  history.replaceState(null, '', location.pathname + location.search); // a reload starts clean
}
fromHash();

/* ---- drop zone: the file is read in this tab and handed to the story in the URL fragment ---- */
const MAX_BYTES = 64 * 1024;
async function openFile(f) {
  if (!f) return;
  setState('loading');
  let D = null;
  try { if (f.size <= MAX_BYTES) D = normalizePayload(JSON.parse(await f.text())); } catch { D = null; }
  if (!D) return setState('error', { kind: 'bad-file' });
  if (D.tasks < MIN_TASKS) return setState('empty', { n: D.tasks, year: D.year });
  location.href = 'story.html#d=' + encodePayload(D);
}
const dz = $('dropzone');
['dragenter', 'dragover'].forEach(t => dz.addEventListener(t, e => { e.preventDefault(); dz.classList.add('over'); }));
['dragleave', 'drop'].forEach(t => dz.addEventListener(t, () => dz.classList.remove('over')));
dz.addEventListener('drop', e => { e.preventDefault(); openFile(e.dataTransfer.files[0]); });
$('file').onchange = e => { openFile(e.target.files[0]); e.target.value = ''; };
/* Keep the browser from navigating to a file dropped outside the zone. */
addEventListener('dragover', e => e.preventDefault());
addEventListener('drop', e => e.preventDefault());
