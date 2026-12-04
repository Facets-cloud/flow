/* Flow Wrapped story player.
   Data arrives in the URL fragment (#d=<base64url JSON>) from `flow wrapped` or the
   landing page's drop zone; it is read once and wiped from the address bar. */
'use strict';

/* Sample = the author's real ~/.flow numbers for 2026 (computed 2026-12-04); shown at story.html?sample=1. */
const SAMPLE = {
  v: 1, year: 2026, name: 'Vishnu',
  tasks: 2008, done: 1550, activeDays: 184, biggestDay: { date: 'Nov 12', tasks: 94 },
  projects: [['praxis-harness', 948], ['flowwyyy', 192], ['crypto-gcp-migration', 112], ['pi42', 70], ['facets', 63]],
  months: [0, 0, 0, 0, 90, 166, 54, 59, 290, 195, 1045, 109],
  peakHour: 11, peakDay: 'Thursday',
  harness: [['Claude Code', 1207], ['Praxis', 711], ['Codex', 90]],
  autoRuns: 694, delegated: 655, agentMessages: 1064,
  night: { tasks: 278, latest: '4:33 AM' },
  persona: { name: 'The Conductor', line: "You don't do the work. You run the orchestra that does." }
};

function loadPayload() {
  const h = location.hash;
  if (!h || h === '#') {
    if (new URLSearchParams(location.search).has('sample')) return normalizePayload(SAMPLE);
    location.replace('index.html');
    return null;
  }
  const m = h.match(/^#d=([A-Za-z0-9_-]+)$/);
  let D = null;
  if (m) { try { D = normalizePayload(decodePayload(m[1])); } catch { D = null; } }
  history.replaceState(null, '', location.pathname + location.search); // drop the data from the address bar + history
  if (!D) { location.replace('index.html#error=bad-link'); return null; }
  if (D.tasks < MIN_TASKS) { location.replace(`index.html#empty=${D.tasks}&year=${D.year}`); return null; }
  return D;
}

const D = loadPayload();
if (D) start(D);
/* A new #d= link opened in this tab is a same-document navigation: re-read it from scratch. */
addEventListener('hashchange', () => location.reload());

function start(D) {
  if (D.peakHour !== undefined && (D.peakHour >= 22 || D.peakHour < 4)) D.persona = { name: 'Night Shift', line: 'Your best ideas show up after everyone logs off.' };
  document.title = `Your ${D.year} in Flow — Flow Wrapped`;
  document.getElementById('chromeTitle').textContent = `Your ${D.year} in Flow`;

  /* ---- masking: off | initials | hidden — applies to cards, LinkedIn image and post text ---- */
  let maskMode = 'off';
  const mask = (name, i) => maskMode === 'hidden' ? `Project ${String.fromCharCode(65 + i)}`
    : maskMode === 'initials' ? name.split(/([-_ .])/).map(w => !w || /^[-_ .]$/.test(w) ? w : w[0] + '•'.repeat(Math.min(Math.max(w.length - 1, 1), 4))).join('')
    : name;
  const P = () => D.projects.map(([n, c], i) => [mask(n, i), c]);

  const fmt = n => n.toLocaleString('en-US');
  const pct = (a, b) => Math.round(a / b * 100);
  const MONTHS = ['J', 'F', 'M', 'A', 'M', 'J', 'J', 'A', 'S', 'O', 'N', 'D'];
  const MONTHS_LONG = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  const peakM = D.months ? D.months.indexOf(Math.max(...D.months)) : -1;
  const hr = h => `${h % 12 || 12} ${h < 12 ? 'AM' : 'PM'}`;
  const harnessTotal = D.harness.reduce((a, [, n]) => a + n, 0);
  const who = D.name ? esc(D.name) : '';
  const ring = (r, c) => `<svg class="shape" style="right:-110px;bottom:-110px;width:300px;height:300px;opacity:.35" viewBox="0 0 100 100" aria-hidden="true"><circle cx="50" cy="50" r="${r}" fill="none" stroke="${c}" stroke-width="10" stroke-dasharray="6 6"/></svg>`;
  const count = n => `<span data-count="${n}">${fmt(n)}</span>`;
  const found = new Set();
  /* Only secrets this payload can show count. */
  const EGG_IDS = ['logo', D.months && 'peak', D.night && 'konami'].filter(Boolean);
  const EGGS = EGG_IDS.length;
  const IN_ICON = '<svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M4.98 3.5a2.5 2.5 0 1 1 0 5 2.5 2.5 0 0 1 0-5zM3 9.75h4V21H3zM9.5 9.75h3.8v1.6h.06c.53-1 1.83-2.05 3.77-2.05 4.03 0 4.77 2.65 4.77 6.1V21h-4v-5.03c0-1.2-.02-2.75-1.67-2.75-1.68 0-1.94 1.31-1.94 2.66V21h-4z"/></svg>';

  function buildCards() {
    const p = P();
    const tasksSub = D.done !== undefined && D.activeDays ? `That's ${pct(D.done, D.tasks)}% done, across ${fmt(D.activeDays)} active days.`
      : D.done !== undefined ? `That's ${pct(D.done, D.tasks)}% done.`
      : D.activeDays ? `Across ${fmt(D.activeDays)} active days.` : '';
    const list = [
      { id: 'intro', bg: 'var(--color-green)', ink: 'var(--color-ink)', light: true, label: '1 · Intro', html: `
   <svg class="shape" style="left:-30%;bottom:-18%;width:160%" viewBox="0 0 200 120" aria-hidden="true"><path d="M0 120 C40 40 80 100 120 40 S180 0 200 20 V120Z" fill="#121212" opacity=".9"/></svg>
   <p class="kicker brand in"><span data-logo="wordmark" style="--h:24px"></span><span>wrapped</span></p>
   <h2 class="in" style="font-size:clamp(44px,14cqi,64px)">${who ? `${who}, your` : 'Your'} ${D.year} is ready.</h2>
   <p class="sub in">Built on your laptop. Seen only by you.</p>
   <p class="foot pill in">Psst. ${EGGS} ${EGGS === 1 ? 'secret is' : 'secrets are'} hiding in here.</p>` },
      { id: 'tasks', bg: 'var(--color-coral)', ink: 'var(--color-ink)', light: true, label: '2 · Total tasks', html: `
   ${ring(40, '#121212')}
   <p class="kicker in">This year you opened</p>
   <div class="huge in">${count(D.tasks)}</div>
   <h2 class="in">tasks.${D.done !== undefined ? ` And you shipped ${fmt(D.done)} of them.` : ''}</h2>
   ${tasksSub ? `<p class="sub in">${tasksSub}</p>` : ''}
   ${D.activeDays ? `<p class="foot in">About ${Math.round(D.tasks / D.activeDays)} tasks on every day you showed up.</p>` : ''}` },
      p.length && { id: 'projects', bg: 'var(--color-ink)', ink: 'var(--color-on-shell)', accent: 'var(--color-lime)', label: '3 · Top projects', html: `
   <p class="kicker in" style="color:var(--color-lime)">Your top projects</p>
   <h2 class="in">You couldn't stay away from ${esc(p[0][0])}.</h2>
   <ol class="rank in">${p.map(([n, c], i) => `<li data-pid="rank-${i + 1}"><b>${i + 1}</b><span>${esc(n)}</span><em>${fmt(c)}</em></li>`).join('')}</ol>
   <p class="foot in">${pct(p[0][1], D.tasks)}% of everything you did lived in one project.</p>` },
      D.months && { id: 'months', bg: 'var(--color-pink)', ink: 'var(--color-ink)', light: true, label: '4 · Biggest month', html: `
   <p class="kicker in">Your biggest month</p>
   <h2 class="in" style="font-size:clamp(40px,13cqi,58px)">${MONTHS_LONG[peakM]} went off.</h2>
   <p class="sub in">${fmt(D.months[peakM])} tasks in ${MONTHS_LONG[peakM]}.${D.biggestDay ? ` Your record day was ${esc(D.biggestDay.date)}, with ${fmt(D.biggestDay.tasks)} tasks.` : ''}</p>
   <div class="months in" aria-label="Tasks per month">${D.months.map((v, i) => i === peakM
        ? `<button class="peak" data-egg="peak" data-pid="egg-peak-bar" aria-label="${MONTHS_LONG[i]}: ${v} tasks" style="height:${Math.max(2, v / D.months[peakM] * 100)}%;animation-delay:${i * 40}ms"></button>`
        : `<div style="height:${Math.max(2, v / D.months[peakM] * 100)}%;animation-delay:${i * 40}ms" title="${MONTHS_LONG[i]}: ${v}"></div>`).join('')}</div>
   <div class="mlabels" aria-hidden="true">${MONTHS.map(m => `<span>${m}</span>`).join('')}</div>` },
      D.peakHour !== undefined && { id: 'clock', bg: 'var(--color-cobalt)', ink: 'var(--color-on-shell)', label: '5 · Your hour', html: `
   <p class="kicker in">When you're in the zone</p>
   <h2 class="in">${D.peakDay ? `${esc(D.peakDay)}s, ` : ''}${hr(D.peakHour)}.</h2>
   <div class="dial in" aria-hidden="true"><svg viewBox="0 0 100 100">
     <circle cx="50" cy="50" r="46" fill="none" stroke="rgba(255,255,255,.2)" stroke-width="4"/>
     ${Array.from({ length: 12 }, (_, i) => `<line x1="50" y1="8" x2="50" y2="13" stroke="#F1F1F1" stroke-width="2" transform="rotate(${i * 30} 50 50)"/>`).join('')}
     <path d="M50 50 L50 6 A44 44 0 0 1 ${50 + 44 * Math.sin(Math.PI / 6)} ${50 - 44 * Math.cos(Math.PI / 6)} Z" fill="#CDF564" transform="rotate(${(D.peakHour % 12) * 30} 50 50)"/>
     <circle cx="50" cy="50" r="4" fill="#F1F1F1"/></svg></div>
   <p class="sub in">That's when you start the most work. Your peak hour, every week.</p>` },
      D.harness.length && { id: 'harness', bg: 'var(--color-lime)', ink: 'var(--color-ink)', light: true, label: '6 · Agents you ran', html: `
   <p class="kicker in">Your agent line-up</p>
   <h2 class="in">${esc(D.harness[0][0])} was your ride-or-die.</h2>
   <div class="split in">${D.harness.map(([n, c], i) => `<div class="row" data-pid="harness-${i + 1}"><header><span>${esc(n)}</span><span>${pct(c, harnessTotal)}%</span></header><div class="track"><i style="width:${c / harnessTotal * 100}%"></i></div></div>`).join('')}</div>
   <p class="foot in">${fmt(harnessTotal)} sessions in total.</p>` },
      D.autoRuns !== undefined && { id: 'autopilot', bg: 'var(--color-red)', ink: '#FFFFFF', label: '7 · Autopilot', html: `
   ${ring(36, '#FFFFFF')}
   <p class="kicker in">On autopilot</p>
   <div class="huge in">${count(D.autoRuns)}</div>
   <h2 class="in">tasks ran headless while you were elsewhere.</h2>
   ${D.delegated !== undefined || D.agentMessages !== undefined ? `<div class="stats2 in">${D.delegated !== undefined ? `<div><strong>${fmt(D.delegated)}</strong><span>tasks handed to child agents</span></div>` : ''}${D.agentMessages !== undefined ? `<div><strong>${fmt(D.agentMessages)}</strong><span>messages between your agents</span></div>` : ''}</div>` : ''}` },
      D.persona && { id: 'persona', bg: 'var(--color-maroon)', ink: 'var(--color-blush)', label: '8 · Your flow type', html: `
   <svg class="shape" style="left:50%;top:44%;width:120%;margin-left:-60%" viewBox="0 0 100 100" aria-hidden="true">${[44, 34, 24, 14].map((r, i) => `<circle cx="50" cy="50" r="${r}" fill="none" stroke="#FFC4D8" stroke-opacity="${.15 + i * .12}" stroke-width="3"/>`).join('')}</svg>
   <p class="kicker in">Your flow type is</p>
   <h2 class="in" style="font-size:clamp(46px,15cqi,70px)">${esc(D.persona.name)}</h2>
   ${D.persona.line ? `<p class="sub in">${esc(D.persona.line)}</p>` : ''}
   <p class="foot in">Based on how much you delegate, run headless and juggle projects.</p>` },
      { id: 'share', bg: 'var(--color-green)', ink: 'var(--color-ink)', light: true, label: '9 · Share card', html: `
   <p class="kicker brand in"><span data-logo="wordmark" style="--h:20px"></span><span>wrapped · ${D.year}</span></p>
   <h2 class="in">${who ? `${who}'s` : 'Your'} Flow Wrapped</h2>
   <div class="share-sheet in" data-pid="share-sheet">
     ${p.length ? `<div><small>Top projects</small><ol>${p.slice(0, 3).map(([n], i) => `<li>${i + 1} ${esc(n)}</li>`).join('')}</ol></div>` : ''}
     ${D.persona ? `<div><small>Flow type</small><strong>${esc(D.persona.name)}</strong></div>` : ''}
     <div><small>Tasks</small><span class="big">${fmt(D.tasks)}</span></div>
     ${D.done !== undefined ? `<div><small>Shipped</small><span class="big">${fmt(D.done)}</span></div>` : ''}
   </div>
   <div class="actions in"><button class="btn li" data-pid="btn-linkedin" data-act="linkedin">${IN_ICON} Share on LinkedIn</button><button class="btn ghost" data-pid="btn-replay" data-act="replay">Replay</button></div>
   <p class="foot pill in" data-pid="secrets-count">Secrets found: <span data-found>${found.size}</span>/${EGGS}</p>` }
    ].filter(Boolean);
    if (found.has('konami') && D.night) list.splice(list.length - 1, 0, {
      id: 'secret', bg: 'var(--color-night)', ink: 'var(--color-on-shell)', label: 'Secret · Night owl', html: `
   <div class="stars" aria-hidden="true">${Array.from({ length: 28 }, (_, i) => `<i style="left:${(i * 37) % 100}%;top:${(i * 53) % 60}%;opacity:${.25 + (i % 5) / 8}"></i>`).join('')}</div>
   <span class="secret-badge in">Secret card unlocked</span>
   <p class="kicker in" style="margin-top:18px">After midnight, you started</p>
   <div class="huge in" style="color:var(--color-lime)">${count(D.night.tasks)}</div>
   <h2 class="in">tasks between 12 and 4 AM.</h2>
   <p class="sub in">${D.night.latest ? `Your latest start was ${esc(D.night.latest)}. ` : ''}The agents didn't mind. Your sleep might have.</p>` });
    return list;
  }

  const cardsEl = document.getElementById('cards'), barsEl = document.getElementById('bars'), player = document.getElementById('player');
  const mk = c => `<article class="card" data-pid="card-${c.id}" data-card="${c.id}" style="--bg:${c.bg};--ink:${c.ink};--accent:${c.accent || c.ink}" aria-label="${c.label}">${c.html}</article>`;
  let CARDS = [], cardEls = [], fills = [];
  const DUR = 6000; let idx = 0, start = performance.now(), paused = false, pausedAt = 0;

  function render(keep) {
    const curId = CARDS[idx] && CARDS[idx].id;
    CARDS = buildCards();
    cardsEl.innerHTML = CARDS.map(mk).join('');
    barsEl.innerHTML = CARDS.map(() => '<div class="bar"><i></i></div>').join('');
    cardEls = [...cardsEl.children]; fills = [...barsEl.querySelectorAll('i')];
    paintLogos(cardsEl);
    show(keep ? Math.max(0, CARDS.findIndex(c => c.id === curId)) : 0, true);
  }
  function countUp(el) {
    el.querySelectorAll('[data-count]').forEach(s => {
      const to = +s.dataset.count; if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
      const t0 = performance.now(), d = 1100;
      const step = t => { const p = Math.min(1, (t - t0) / d), e = 1 - Math.pow(1 - p, 3); s.textContent = fmt(Math.round(to * e)); if (p < 1) requestAnimationFrame(step); };
      requestAnimationFrame(step);
    });
  }
  function show(i, silent) {
    idx = Math.max(0, Math.min(CARDS.length - 1, i));
    cardEls.forEach((el, k) => { el.classList.toggle('on', k === idx); el.setAttribute('aria-hidden', k !== idx); el.inert = k !== idx; });
    fills.forEach((f, k) => f.style.transform = `scaleX(${k < idx ? 1 : 0})`);
    player.classList.toggle('on-light', !!CARDS[idx].light);
    document.getElementById('glow').style.setProperty('--glow', CARDS[idx].bg);
    start = performance.now(); pausedAt = 0;
    if (!silent) countUp(cardEls[idx]);
  }
  function tick(t) {
    if (!paused) {
      const p = Math.min(1, (t - start) / DUR);
      fills[idx].style.transform = `scaleX(${p})`;
      if (p >= 1 && idx < CARDS.length - 1) show(idx + 1);
    }
    requestAnimationFrame(tick);
  }
  function setPaused(v) {
    if (v === paused) return;
    paused = v;
    if (v) pausedAt = performance.now(); else start += performance.now() - pausedAt;
    document.getElementById('pauseBtn').setAttribute('aria-label', v ? 'Play' : 'Pause');
  }

  /* ---- easter eggs ---- */
  const toastEl = document.getElementById('toast'); let toastT;
  function toast(msg) { toastEl.textContent = msg; toastEl.classList.add('show'); clearTimeout(toastT); toastT = setTimeout(() => toastEl.classList.remove('show'), 2600); }
  function rain() {
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    const box = document.getElementById('confetti');
    for (let i = 0; i < 36; i++) {
      const s = document.createElement('div'); s.innerHTML = logo('wave', ''); const svg = s.firstChild;
      svg.style.left = (Math.random() * 100) + '%';
      box.appendChild(svg);
      const h = player.clientHeight + 40, rot = (Math.random() * 720 - 360);
      svg.animate([{ transform: 'translateY(0) rotate(0)', opacity: 1 }, { transform: `translateY(${h}px) rotate(${rot}deg)`, opacity: .9 }],
        { duration: 1400 + Math.random() * 1200, delay: Math.random() * 500, easing: 'cubic-bezier(.3,.6,.4,1)', fill: 'forwards' }).onfinish = () => svg.remove();
    }
  }
  function findEgg(id, msg, fresh = !found.has(id)) {
    found.add(id);
    document.querySelectorAll('[data-found]').forEach(s => s.textContent = found.size);
    toast(fresh ? `${msg}  ·  ${found.size}/${EGGS} secrets` : msg);
  }
  let logoTaps = 0, logoT;
  document.getElementById('logoBtn').onclick = () => {
    logoTaps++; clearTimeout(logoT); logoT = setTimeout(() => logoTaps = 0, 1200);
    if (logoTaps >= 5) { logoTaps = 0; rain(); findEgg('logo', 'You found the wave. Stay in flow.'); }
  };
  cardsEl.addEventListener('click', e => {
    const b = e.target.closest('[data-egg="peak"],[data-act]'); if (!b) return;
    e.stopPropagation();
    if (b.dataset.egg === 'peak') {
      b.animate([{ transform: 'scaleY(1)' }, { transform: 'scaleY(1.08)' }, { transform: 'scaleY(1)' }], { duration: 400 }); setPaused(true);
      findEgg('peak', D.biggestDay ? `${D.biggestDay.date}: ${fmt(D.biggestDay.tasks)} tasks. Did you sleep?` : `${MONTHS_LONG[peakM]}: ${fmt(D.months[peakM])} tasks. Did you sleep?`);
    }
    if (b.dataset.act === 'replay') show(0);
    if (b.dataset.act === 'linkedin') openLinkedIn();
  });
  const SEQS = [['ArrowUp', 'ArrowUp', 'ArrowDown', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'ArrowLeft', 'ArrowRight', 'b', 'a'], ['f', 'l', 'o', 'w']];
  const pos = [0, 0];
  addEventListener('keydown', e => {
    if (dlg.open) return;
    SEQS.forEach((s, j) => {
      pos[j] = (e.key.toLowerCase() === s[pos[j]].toLowerCase()) ? pos[j] + 1 : (e.key.toLowerCase() === s[0].toLowerCase() ? 1 : 0);
      if (pos[j] === s.length) {
        pos[j] = 0;
        if (D.night && !found.has('konami')) { found.add('konami'); render(); show(CARDS.findIndex(c => c.id === 'secret')); rain(); findEgg('konami', 'Secret card unlocked: Night owl', true); }
      }
    });
    if (e.key === 'ArrowRight') show(idx + 1); if (e.key === 'ArrowLeft') show(idx - 1);
    if (e.key === ' ') { e.preventDefault(); setPaused(!paused); }
  });

  /* ---- LinkedIn share: image + prefilled post, masking applies everywhere ---- */
  const postText = () => {
    const p = P();
    return [`My ${D.year} in flow, wrapped:`, '',
      `${fmt(D.tasks)} tasks opened${D.done !== undefined ? `, ${fmt(D.done)} shipped` : ''}.`,
      D.autoRuns !== undefined && `${fmt(D.autoRuns)} ran headless while I was elsewhere.`,
      p.length && `Top project: ${p[0][0]}.`,
      D.persona && `Flow type: ${D.persona.name}.`,
      '', '#FlowWrapped'].filter(l => l !== false && l !== 0 && l !== undefined).join('\n');
  };
  const imageData = () => ({
    name: D.name, year: D.year, persona: D.persona && D.persona.name, tasks: D.tasks, done: D.done, autoRuns: D.autoRuns,
    projects: P().slice(0, 3).map(([n]) => n), peak: peakM >= 0 ? MONTHS_LONG[peakM] : undefined
  });
  function sheetHTML() {
    const p = P();
    const nums = [[D.tasks, 'tasks'], [D.done, 'shipped'], [D.autoRuns, 'headless']].filter(([n]) => n !== undefined);
    return `<div class="li-body">
    <div class="li-head"><h3 id="liTitle">${IN_ICON.replace('width="18" height="18"', 'width="22" height="22" style="color:#0A66C2"')}Share on LinkedIn</h3><button data-act="close" aria-label="Close" data-pid="li-close"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg></button></div>
    <div class="li-card" data-pid="li-image" role="img" aria-label="Share image preview">
      <svg class="wave-bg" viewBox="967 380 362 175" aria-hidden="true">${G(WAVE)}</svg>
      <div class="l"><span style="color:var(--color-on-shell)">${logo('wordmark')}</span><small style="margin-top:2cqi">${who ? `${who}'s` : 'Your'} ${D.year}, wrapped</small><h4>${D.persona ? esc(D.persona.name) : 'Flow Wrapped'}</h4>
        <div class="n">${nums.map(([n, l]) => `<div><b>${fmt(n)}</b><span>${l}</span></div>`).join('')}</div></div>
      <div class="tops">${p.length ? `<small>Top projects</small><ol>${p.slice(0, 3).map(([n], i) => `<li>${i + 1}. ${esc(n)}</li>`).join('')}</ol>` : ''}${peakM >= 0 ? `<p>Peak<strong>${MONTHS_LONG[peakM]}</strong></p>` : ''}</div>
    </div>
    <fieldset class="seg" data-pid="li-mask"><legend>Project names</legend><div class="opts">
      ${[['off', 'Show', 'praxis-harness'], ['initials', 'Mask', 'p•••• h••••'], ['hidden', 'Hide', 'Project A']].map(([v, l, ex]) => `<input type="radio" name="mask" id="m-${v}" value="${v}" ${maskMode === v ? 'checked' : ''}><label for="m-${v}">${l}<small>${ex}</small></label>`).join('')}
    </div></fieldset>
    <div class="li-text"><label for="liText">Post text</label><textarea id="liText" data-pid="li-text">${esc(postText())}</textarea></div>
    <p class="li-note" data-pid="li-note">LinkedIn can't take a picture from a link, so this saves the image and copies the text, then opens LinkedIn for you to paste and attach. On a phone, it opens your share sheet straight into the LinkedIn app. Your recap link is never shared.</p>
    <div class="li-actions"><button class="btn li" data-act="post" data-pid="li-post">${IN_ICON} Save image & open LinkedIn</button><button class="btn line" data-act="download" data-pid="li-download">Only save image</button></div>
  </div>`;
  }
  const dlg = document.getElementById('liDialog');
  const fileName = () => `flow-wrapped-${D.year}.png`;
  function saveBlob(blob) {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob); a.download = fileName();
    document.body.appendChild(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
  }
  function openLinkedIn() { setPaused(true); dlg.innerHTML = sheetHTML(); dlg.showModal(); }
  dlg.addEventListener('change', e => { if (e.target.name === 'mask') { maskMode = e.target.value; render(true); dlg.innerHTML = sheetHTML(); dlg.querySelector(`#m-${maskMode}`).focus(); } });
  dlg.addEventListener('click', async e => {
    if (e.target === dlg) return dlg.close();
    const a = e.target.closest('[data-act]'); if (!a) return;
    if (a.dataset.act === 'close') return dlg.close();
    if (a.dataset.act !== 'download' && a.dataset.act !== 'post') return;
    const blob = await shareImageBlob(imageData());
    if (a.dataset.act === 'download') { saveBlob(blob); return toast(`Image saved: ${fileName()}`); }
    const text = dlg.querySelector('textarea').value;
    const file = new File([blob], fileName(), { type: 'image/png' });
    if (matchMedia('(pointer: coarse)').matches && navigator.canShare && navigator.canShare({ files: [file] })) {
      try { await navigator.share({ files: [file], text }); dlg.close(); } catch (err) { if (err.name !== 'AbortError') toast("Couldn't open the share sheet. Try Only save image."); }
      return;
    }
    try { await navigator.clipboard.writeText(text); } catch { }
    saveBlob(blob);
    window.open('https://www.linkedin.com/feed/?shareActive=true&text=' + encodeURIComponent(text), '_blank', 'noopener');
    toast('Text copied, image saved. Paste and attach it in LinkedIn.');
    dlg.close();
  });
  dlg.addEventListener('close', () => setPaused(false));

  document.getElementById('tapL').onclick = document.getElementById('prevBtn').onclick = () => show(idx - 1);
  document.getElementById('tapR').onclick = document.getElementById('nextBtn').onclick = () => show(idx + 1);
  document.getElementById('pauseBtn').onclick = () => setPaused(!paused);
  document.getElementById('closeBtn').onclick = () => location.href = 'index.html';
  ['tapL', 'tapR'].forEach(id => {
    const b = document.getElementById(id);
    b.addEventListener('pointerdown', () => { b._t = setTimeout(() => setPaused(true), 250); });
    b.addEventListener('pointerup', () => { clearTimeout(b._t); if (paused && b._t) setPaused(false); });
  });

  paintLogos(document);
  render(); countUp(cardEls[0]); requestAnimationFrame(tick);
  /* Test hook: lets a headless check drive the share image without the dialog. */
  window.__wrapped = { setMask: m => { maskMode = m; render(true); }, imageData, postText, cards: () => CARDS.map(c => c.id) };
}
