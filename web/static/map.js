// The map: Muster's assets as a graph, drawn as SVG. The top level shows the
// Internet and every top-level system (hosts, Proxmox nodes, the NAS), with what
// faces the internet and what depends on what. Clicking a system focuses it: what
// it depends on to the left, what runs on it below, what depends on it to the
// right, and the ports it serves. Used by the web page and by the app (in a WebView).
//
// renderMap(el, graph, opts): graph is the `map` tool's answer plus a `sockets`
// list from `network`; opts.onOpen(name) opens an asset; opts.colors overrides
// the CSS variables when there is no stylesheet (the app).

const NS = 'http://www.w3.org/2000/svg';

function svgEl(tag, attrs, parent) {
  const e = document.createElementNS(NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
  if (parent) parent.appendChild(e);
  return e;
}

const kindWord = { proxmox: 'Proxmox node', truenas: 'NAS', linux: 'Linux host', windows: 'Windows', vm: 'VM', ct: 'Container', app: 'App', stack: 'Stack', portainer: 'Portainer', internet: '' };

export function renderMap(root, graph, opts = {}) {
  const css = (n, f) => (opts.colors && opts.colors[n]) || getComputedStyle(document.documentElement).getPropertyValue(n).trim() || f;
  const C = {
    pane: css('--pane', '#1c1c1e'), fill: css('--fill', '#2c2c2e'), ink: css('--ink', '#fff'), ink2: css('--ink-2', '#aeaeb2'),
    ink3: css('--ink-3', '#8e8e93'), rule: css('--rule', '#38383a'), accent: css('--accent', '#0071e3'), bad: css('--bad', '#ff453a'), unk: css('--unk', '#8e8e93'),
  };
  const nodes = new Map(graph.nodes.map((n) => [n.id, n]));
  const kids = new Map();
  for (const n of graph.nodes) if (n.parent && nodes.has(n.parent)) (kids.get(n.parent) || kids.set(n.parent, []).get(n.parent)).push(n);
  const deps = graph.edges.filter((e) => e.why !== 'runs on' && e.why !== 'faces the internet');
  const sockets = graph.sockets || [];
  let focus = null;
  let W = 1000; // the drawing's width: the space it has, so text stays readable on a phone

  root.innerHTML = '';
  const bar = document.createElement('div');
  bar.className = 'map-bar';
  const svg = svgEl('svg', { class: 'map', role: 'img' });
  const side = document.createElement('div');
  side.className = 'map-side';
  root.append(bar, svg, side);

  const descendants = (id) => { const k = kids.get(id) || []; return k.length + k.reduce((s, c) => s + descendants(c.id), 0); };

  function box(n, x, y, w, h, onClick) {
    const g = svgEl('g', { class: 'mnode', transform: `translate(${x},${y})`, tabindex: 0, role: 'button', 'aria-label': n.id }, svg);
    const ring = n.state === 'out' ? C.bad : n.state === 'silent' ? C.unk : C.rule;
    svgEl('rect', { width: w, height: h, rx: 12, fill: n.kind === 'internet' ? C.pane : C.fill, stroke: ring, 'stroke-width': n.state === 'out' || n.state === 'silent' ? 2 : 1, 'stroke-dasharray': n.state === 'silent' ? '5 4' : '' }, g);
    const t1 = svgEl('text', { x: 14, y: 26, fill: C.ink, 'font-size': 15, 'font-weight': 600 }, g);
    t1.textContent = n.id === 'internet' ? 'Internet' : n.id;
    const inside = descendants(n.id);
    const sub = [kindWord[n.kind] ?? n.kind, inside ? `${inside} inside` : '', n.findings ? `${n.findings} open` : ''].filter(Boolean).join(', ');
    if (sub) { const t2 = svgEl('text', { x: 14, y: 46, fill: n.findings ? C.bad : C.ink2, 'font-size': 12 }, g); t2.textContent = sub; }
    if (onClick) {
      g.style.cursor = 'pointer';
      g.addEventListener('click', onClick);
      g.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onClick(); } });
    }
    return { x, y, w, h, cx: x + w / 2, cy: y + h / 2 };
  }

  function link(a, b, label, dashed) {
    // a soft curve from the bottom or side of a to the top or side of b; two boxes
    // in the same row are joined by an arc under the row, so it passes no box
    const vertical = Math.abs(a.cy - b.cy) > Math.abs(a.cx - b.cx) / 2;
    let x1, y1, x2, y2, d;
    let lx, ly;
    if (Math.abs(a.cy - b.cy) < 4 && Math.abs(a.cx - b.cx) > a.w + 40) {
      x1 = a.cx; y1 = a.y + a.h; x2 = b.cx; y2 = b.y + b.h;
      const dip = 30 + Math.abs(x2 - x1) * 0.12;
      d = `M${x1},${y1} C${x1},${y1 + dip} ${x2},${y2 + dip} ${x2},${y2}`;
      lx = (x1 + x2) / 2; ly = y1 + dip * 0.75 + 14;
    } else if (vertical) {
      const down = b.cy > a.cy;
      x1 = a.cx; y1 = down ? a.y + a.h : a.y; x2 = b.cx; y2 = down ? b.y : b.y + b.h;
      const my = (y1 + y2) / 2;
      d = `M${x1},${y1} C${x1},${my} ${x2},${my} ${x2},${y2}`;
    } else {
      const right = b.cx > a.cx;
      x1 = right ? a.x + a.w : a.x; y1 = a.cy; x2 = right ? b.x : b.x + b.w; y2 = b.cy;
      const mx = (x1 + x2) / 2;
      d = `M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`;
    }
    const p = svgEl('path', { d, fill: 'none', stroke: C.ink3, 'stroke-width': 1.5, 'stroke-dasharray': dashed ? '5 5' : '' });
    svg.insertBefore(p, svg.firstChild);
    if (label) {
      const t = svgEl('text', { x: lx ?? (x1 + x2) / 2, y: ly ?? (y1 + y2) / 2 - 6, fill: C.ink3, 'font-size': 11, 'text-anchor': 'middle' });
      t.textContent = label;
      svg.insertBefore(t, p.nextSibling);
    }
  }

  function crumbs() {
    bar.innerHTML = '';
    const path = [];
    for (let n = focus && nodes.get(focus); n; n = n.parent && nodes.get(n.parent)) path.unshift(n.id);
    const add = (label, id) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'crumb';
      b.textContent = label;
      if (id === focus || (id === null && focus === null)) b.setAttribute('aria-current', 'true');
      b.onclick = () => show(id);
      bar.appendChild(b);
    };
    add('All', null);
    for (const id of path) add(id, id);
    if (focus && opts.onOpen) {
      const o = document.createElement('button');
      o.type = 'button';
      o.className = 'btn';
      o.textContent = 'Open ' + focus;
      o.style.marginLeft = 'auto';
      o.onclick = () => opts.onOpen(focus);
      bar.appendChild(o);
    }
  }

  function row(list, y, bw, bh, gap, onClick) {
    const per = Math.max(1, Math.floor((W + gap) / (bw + gap)));
    const out = new Map();
    list.forEach((n, i) => {
      const r = Math.floor(i / per), inRow = Math.min(per, list.length - r * per);
      const x0 = (W - (inRow * bw + (inRow - 1) * gap)) / 2;
      out.set(n.id, box(n, x0 + (i % per) * (bw + gap), y + r * (bh + gap), bw, bh, onClick && (() => onClick(n))));
    });
    return { boxes: out, bottom: y + Math.ceil(list.length / per) * (bh + gap) - gap };
  }

  function show(id) {
    focus = id;
    W = Math.max(320, Math.min(1000, Math.floor(root.clientWidth || 1000)));
    const narrow = W < 600;
    svg.innerHTML = '';
    side.innerHTML = '';
    crumbs();
    const G = narrow ? 12 : 28, BW = narrow ? Math.floor((W - G) / 2) : 200, BH = 60;
    let height;
    if (!focus) {
      const internet = nodes.get('internet');
      const top = graph.nodes.filter((n) => !n.parent && n.id !== 'internet');
      const tierRank = { internet: 0, core: 1, internal: 2 };
      top.sort((a, b) => (tierRank[a.tier] ?? 3) - (tierRank[b.tier] ?? 3) || a.id.localeCompare(b.id));
      const ib = box(internet, (W - 160) / 2, 10, 160, 50);
      const r = row(top, 120, BW, BH, G, (n) => show(n.id));
      const where = (id) => { for (let n = nodes.get(id); n; n = nodes.get(n.parent)) if (r.boxes.has(n.id)) return n.id; return null; };
      // the internet links to whatever faces it, drawn to the system it runs on
      const faces = new Set(graph.edges.filter((e) => e.why === 'faces the internet').map((e) => where(e.to)).filter(Boolean));
      for (const id of faces) link(ib, r.boxes.get(id), '', false);
      const seen = new Set();
      for (const e of deps) {
        const a = where(e.from), b = where(e.to);
        if (!a || !b || a === b || seen.has(a + '>' + b)) continue;
        seen.add(a + '>' + b);
        link(r.boxes.get(a), r.boxes.get(b), e.why, true);
      }
      height = r.bottom + (seen.size ? 90 : 20); // room for the arcs under the row
    } else {
      const n = nodes.get(focus);
      const inner = (kids.get(focus) || []).slice().sort((a, b) => a.id.localeCompare(b.id));
      const uses = deps.filter((e) => e.from === focus).map((e) => ({ n: nodes.get(e.to), why: e.why })).filter((x) => x.n);
      const usedBy = deps.filter((e) => e.to === focus).map((e) => ({ n: nodes.get(e.from), why: e.why })).filter((x) => x.n);
      const faces = graph.edges.some((e) => e.why === 'faces the internet' && e.to === focus);
      let y = 10;
      let ib = null;
      if (faces) { ib = box(nodes.get('internet'), (W - 160) / 2, y, 160, 46); y += 90; }
      let fb, bottom;
      if (narrow) {
        // a phone: what it uses above it, what uses it below, one column of rows
        let r = null;
        if (uses.length) { r = row(uses.map((u) => u.n), y, BW, 54, G, (m) => show(m.id)); y = r.bottom + 60; }
        fb = box(n, (W - Math.min(W, 260)) / 2, y, Math.min(W, 260), 64);
        if (r) uses.forEach((u) => link(fb, r.boxes.get(u.n.id), u.why, true));
        bottom = y + 64;
        if (usedBy.length) {
          const r2 = row(usedBy.map((u) => u.n), bottom + 60, BW, 54, G, (m) => show(m.id));
          usedBy.forEach((u) => link(r2.boxes.get(u.n.id), fb, u.why, true));
          bottom = r2.bottom;
        }
      } else {
        fb = box(n, (W - 240) / 2, y, 240, 64);
        uses.forEach((u, i) => link(fb, box(u.n, 20, y - 20 + i * (BH + 16), 180, 54, () => show(u.n.id)), u.why, true));
        usedBy.forEach((u, i) => link(box(u.n, W - 200, y - 20 + i * (BH + 16), 180, 54, () => show(u.n.id)), fb, u.why, true));
        bottom = Math.max(y + 64, y - 20 + Math.max(uses.length, usedBy.length) * (BH + 16));
      }
      if (ib) link(ib, fb, 'faces the internet', false);
      if (inner.length) {
        const r = row(inner, bottom + 60, narrow ? BW : 180, 54, narrow ? G : 18, (c) => (kids.get(c.id) ? show(c.id) : opts.onOpen ? opts.onOpen(c.id) : show(c.id)));
        for (const b of r.boxes.values()) link(fb, b, '', false);
        bottom = r.bottom;
      }
      height = bottom + 20;
      // what it serves, beside the picture
      const mine = sockets.filter((s) => s.asset === focus && s.reach !== 'this host only');
      if (mine.length) {
        const h = document.createElement('div');
        h.className = 'small faint';
        h.textContent = `Serves ${mine.length} ${mine.length === 1 ? 'port' : 'ports'}`;
        side.appendChild(h);
        const list = document.createElement('div');
        list.className = 'map-ports';
        for (const s of mine) {
          const r = document.createElement('div');
          r.innerHTML = `<b>${s.port}/${s.proto}</b><span></span>`;
          r.querySelector('span').textContent = `${s.service}${s.container && s.service !== s.container ? ' (' + s.container + ')' : ''}, ${s.reach}`;
          list.appendChild(r);
        }
        side.appendChild(list);
      }
    }
    svg.setAttribute('viewBox', `0 0 ${W} ${height}`);
    svg.setAttribute('aria-label', focus ? `Map focused on ${focus}` : 'Map of all systems');
  }

  show(opts.focus || null);
  // folding or unfolding the phone, or a resized window, redraws at the new width
  let lastW = W;
  if (root._mapResize) removeEventListener('resize', root._mapResize);
  root._mapResize = () => { if (Math.abs(Math.floor(root.clientWidth) - lastW) > 40) { show(focus); lastW = W; } };
  addEventListener('resize', root._mapResize);
  return { show };
}
