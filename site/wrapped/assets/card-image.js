/* Flow Wrapped share image: draws the LinkedIn card (1200×627) on a canvas.
   Mirrors the .li-card preview in story.html at 1cqi = 12px. Names arrive already masked. */
'use strict';

const IMG_W = 1200, IMG_H = 627;
const FONT = '"Avenir Next","Helvetica Neue",Helvetica,sans-serif';

/* Draws the flow logo paths (viewBox units, see wrapped.js) into box x,y,w,h. */
function drawLogo(ctx, kind, x, y, h, letterColor) {
  const vb = kind === 'wave' ? [967, 380, 362, 175] : [467, 319, 867, 242];
  const s = h / vb[3];
  ctx.save();
  ctx.translate(x, y); ctx.scale(s, s); ctx.translate(-vb[0], -vb[1]);
  ctx.translate(0, 901); ctx.scale(0.1, -0.1);
  if (kind !== 'wave') { ctx.fillStyle = letterColor; LETTER_PATHS.forEach(d => ctx.fill(new Path2D(d))); }
  const g = ctx.createLinearGradient(9710, 0, 13250, 0);
  g.addColorStop(0, '#0AEAA8'); g.addColorStop(0.55, '#0ADCCE'); g.addColorStop(1, '#198FFF');
  ctx.fillStyle = g; ctx.fill(new Path2D(WAVE_PATH));
  ctx.restore();
  return vb[2] * s;
}

function setFont(ctx, weight, size, tracking) {
  ctx.font = `${weight} ${size}px ${FONT}`;
  if ('letterSpacing' in ctx) ctx.letterSpacing = `${(tracking || 0) * size}px`;
}
/* Largest size in [min,max] at which text fits maxW; ellipsizes at min. */
function fitText(ctx, text, weight, max, min, maxW, tracking) {
  let size = max;
  for (; size > min; size -= 2) { setFont(ctx, weight, size, tracking); if (ctx.measureText(text).width <= maxW) return [text, size]; }
  setFont(ctx, weight, min, tracking);
  let t = text;
  while (t.length > 1 && ctx.measureText(t + '…').width > maxW) t = t.slice(0, -1);
  return [t === text ? t : t + '…', min];
}
function roundRect(ctx, x, y, w, h, r) {
  ctx.beginPath(); ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r); ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r); ctx.arcTo(x, y, x + w, y, r); ctx.closePath();
}

/* d: {name, year, persona, tasks, done, autoRuns, projects:[masked top 3], peak} */
function drawShareImage(d) {
  const c = document.createElement('canvas');
  c.width = IMG_W; c.height = IMG_H;
  const ctx = c.getContext('2d');
  ctx.textBaseline = 'alphabetic';
  const fmt = n => n.toLocaleString('en-US');

  ctx.fillStyle = '#121212'; ctx.fillRect(0, 0, IMG_W, IMG_H);
  /* faint wave, bottom-left (left -6%, bottom -32%, width 58%) */
  ctx.save(); ctx.globalAlpha = 0.18;
  const waveW = IMG_W * 0.58, waveH = waveW * 175 / 362;
  drawLogo(ctx, 'wave', -IMG_W * 0.06, IMG_H + IMG_H * 0.32 - waveH, waveH);
  ctx.restore();

  /* grid: padding 5% / 5.5%, columns 1.1fr .9fr, gap 4%; cq = 1cqi of the preview (content box / 100) */
  const padY = 60, padX = 66, gap = 48, innerW = IMG_W - 2 * padX, cq = innerW / 100;
  const leftW = (innerW - gap) * 1.1 / 2, rightX = padX + leftW + gap, rightW = innerW - gap - leftW;
  const top = padY, bottom = IMG_H - padY;

  /* left column */
  const logoH = 40;
  drawLogo(ctx, 'wordmark', padX, top, logoH, '#F1F1F1');
  ctx.fillStyle = '#A7A7A7';
  const who = d.name ? `${d.name}'s` : 'Your';
  const [sub, subSize] = fitText(ctx, `${who} ${d.year}, wrapped`, 700, Math.round(2.6 * cq), 20, leftW);
  let y = top + logoH + 2 * cq + subSize;
  ctx.fillText(sub, padX, y);
  ctx.fillStyle = '#F1F1F1';
  const [title, titleSize] = fitText(ctx, d.persona || 'Flow Wrapped', 900, Math.round(6.2 * cq), 36, leftW, -0.03);
  ctx.fillText(title, padX, y + 1.5 * cq + titleSize * 0.85);

  /* numbers row, bottom of the left column; shrinks together when it would overflow */
  const nums = [[d.tasks, 'tasks'], [d.done, 'shipped'], [d.autoRuns, 'headless']].filter(([n]) => n !== undefined).map(([n, l]) => [fmt(n), l]);
  const rowWidth = k => nums.reduce((a, [n, l], i) => {
    setFont(ctx, 900, 7 * cq * k, -0.04); const wn = ctx.measureText(n).width;
    setFont(ctx, 700, 2.3 * cq * k); const wl = ctx.measureText(l).width;
    return a + Math.max(wn, wl) + (i ? 5 * cq * k : 0);
  }, 0);
  const k = Math.min(1, leftW / rowWidth(1));
  let nx = padX;
  nums.forEach(([n, label]) => {
    ctx.fillStyle = '#1ED760'; setFont(ctx, 900, 7 * cq * k, -0.04);
    ctx.fillText(n, nx, bottom - 2.3 * cq * k * 1.7);
    const w = ctx.measureText(n).width;
    ctx.fillStyle = '#A7A7A7'; setFont(ctx, 700, 2.3 * cq * k);
    ctx.fillText(label, nx, bottom - 2.3 * cq * k * 0.25);
    nx += Math.max(w, ctx.measureText(label).width) + 5 * cq * k;
  });

  /* right column: green panel */
  ctx.fillStyle = '#1ED760'; roundRect(ctx, rightX, top, rightW, bottom - top, 2 * cq); ctx.fill();
  const pad = 4 * cq, px = rightX + pad, pw = rightW - 2 * pad;
  ctx.fillStyle = '#121212';
  y = top + pad;
  if (d.projects.length) {
    setFont(ctx, 800, 2.3 * cq, 0.06); y += 2.3 * cq; ctx.fillText('TOP PROJECTS', px, y);
    y += 1.5 * cq;
    d.projects.forEach((n, i) => {
      const [t, s] = fitText(ctx, `${i + 1}. ${n}`, 900, Math.round(3.3 * cq), 22, pw);
      y += (i ? 0.8 * cq : 0) + s * 1.1; ctx.fillText(t, px, y - s * 0.2);
    });
  }
  if (d.peak) {
    setFont(ctx, 900, 4.2 * cq, -0.02); ctx.fillText(d.peak, px, bottom - pad);
    setFont(ctx, 800, 2.4 * cq); ctx.fillText('Peak', px, bottom - pad - 4.2 * cq * 1.05);
  }
  return c;
}

const shareImageBlob = d => new Promise((resolve, reject) =>
  drawShareImage(d).toBlob(b => b ? resolve(b) : reject(new Error('canvas export failed')), 'image/png'));
