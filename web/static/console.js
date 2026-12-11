// The Console in the browser: a terminal (xterm) or a Proxmox screen (noVNC)
// inside a pane that resizes with the page, pops out into its own window, or
// goes full screen. The session lives in Muster, so closing or reloading a
// window doesn't end it; another window joins and sees the same screen.

const css = (n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim();
const enc = new TextEncoder();

function toolbar(root, opts) {
  root.innerHTML = '';
  const ctl = document.createElement('div');
  ctl.className = 'ctl';
  ctl.innerHTML = `<span class="grow small" data-status>Connecting to ${opts.asset}</span>
<div class="seg" role="group" aria-label="Mode"><button type="button" data-mode="control">Control</button><button type="button" data-mode="view">View only</button></div>
${opts.popout ? '' : '<button class="btn" type="button" data-pop>Pop out</button>'}
<button class="btn" type="button" data-full>Full screen</button>
<button class="btn" type="button" data-end style="color: var(--bad)">End</button>`;
  const term = document.createElement('div');
  term.className = 'term';
  root.append(ctl, term);
  return { ctl, term, status: ctl.querySelector('[data-status]') };
}

function setMode(ctl, mode) {
  for (const b of ctl.querySelectorAll('[data-mode]')) {
    if (b.dataset.mode === mode) b.setAttribute('aria-current', 'true'); else b.removeAttribute('aria-current');
  }
}

async function endSession(id) {
  if (!id) return;
  await fetch(`/console/sessions/${encodeURIComponent(id)}/end`, { method: 'POST', headers: { Accept: 'application/json' } });
}

export async function openTerminal(root, opts) {
  const [{ Terminal }, { FitAddon }] = await Promise.all([
    import('/static/vendor/xterm/xterm.js'), import('/static/vendor/xterm/addon-fit.js'),
  ]);
  const ui = toolbar(root, opts);
  const term = new Terminal({
    cursorBlink: true, fontSize: 14, scrollback: 5000, allowProposedApi: false,
    fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, "Liberation Mono", monospace',
    theme: { background: css('--pane'), foreground: css('--ink'), cursor: css('--ink'), selectionBackground: css('--rule') },
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.open(ui.term);
  fit.fit();
  let session = opts.session || '';
  let role = 'view';
  let ws;
  let closed = false;
  const send = (o) => ws && ws.readyState === 1 && ws.send(JSON.stringify(o));
  const show = (r, viewers) => {
    role = r;
    term.options.disableStdin = r !== 'control';
    setMode(ui.ctl, r);
    const others = viewers > 1 ? `, ${viewers - 1} more watching` : '';
    ui.status.textContent = (r === 'control' ? `In control as ${opts.account || ''}` : 'Watching') + others;
  };
  const connect = (mode) => {
    const q = new URLSearchParams({ asset: opts.asset, session, mode, cols: term.cols, rows: term.rows });
    ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/console/ws?${q}`);
    ws.binaryType = 'arraybuffer';
    ws.onmessage = (e) => {
      if (typeof e.data !== 'string') { term.write(new Uint8Array(e.data)); return; }
      const m = JSON.parse(e.data);
      if (m.t === 'hello') { session = m.session; opts.account = m.account; root.dataset.session = session; term.reset(); }
      else if (m.t === 'role') { show(m.role, m.viewers); if (m.role === 'control') { fit.fit(); send({ t: 'resize', cols: term.cols, rows: term.rows }); } }
      else if (m.t === 'warn') ui.status.textContent = `Closing in ${Math.round(m.in / 60)} min without input. Press a key to keep it open.`;
      else if (m.t === 'closed') { closed = true; ui.status.textContent = m.why; term.options.disableStdin = true; }
    };
    ws.onclose = () => {
      if (closed) return;
      ui.status.textContent = 'Reconnecting';
      setTimeout(() => connect(role === 'control' ? 'control' : 'view'), 1500);
    };
  };
  term.onData((d) => { if (role === 'control' && ws && ws.readyState === 1) ws.send(enc.encode(d)); });
  term.onBinary((d) => { if (role === 'control' && ws && ws.readyState === 1) ws.send(Uint8Array.from(d, (c) => c.charCodeAt(0))); });
  new ResizeObserver(() => { fit.fit(); if (role === 'control') send({ t: 'resize', cols: term.cols, rows: term.rows }); }).observe(ui.term);
  ui.ctl.querySelector('[data-mode="control"]').onclick = () => send({ t: 'take' });
  ui.ctl.querySelector('[data-mode="view"]').onclick = () => send({ t: 'release' });
  wireCommon(root, ui, opts, () => session, () => { closed = true; ws && ws.close(); });
  connect(opts.mode || 'control');
  term.focus();
}

export async function openScreen(root, opts) {
  const { default: RFB } = await import('/static/vendor/novnc/core/rfb.js');
  const ui = toolbar(root, opts);
  let rfb;
  let ended = false;
  const start = async (viewOnly) => {
    ui.status.textContent = `Opening the screen of ${opts.asset}`;
    const r = await fetch(`/console/screen/${encodeURIComponent(opts.asset)}`, { method: 'POST', headers: { Accept: 'application/json' } });
    const j = await r.json();
    if (!r.ok) { ui.status.textContent = j.error || 'Proxmox refused the screen'; return; }
    rfb = new RFB(ui.term, `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${j.ws}`, { credentials: { password: j.password }, wsProtocols: ['binary'] });
    rfb.scaleViewport = true;
    rfb.resizeSession = true;
    rfb.viewOnly = viewOnly;
    rfb.background = css('--pane');
    setMode(ui.ctl, viewOnly ? 'view' : 'control');
    rfb.addEventListener('connect', () => { ui.status.textContent = viewOnly ? 'Watching' : 'In control'; rfb.focus(); });
    rfb.addEventListener('disconnect', (e) => { if (!ended) ui.status.textContent = e.detail.clean ? 'The screen closed.' : 'The connection dropped.'; });
  };
  ui.ctl.querySelector('[data-mode="control"]').onclick = () => { if (rfb) { rfb.viewOnly = false; setMode(ui.ctl, 'control'); ui.status.textContent = 'In control'; } };
  ui.ctl.querySelector('[data-mode="view"]').onclick = () => { if (rfb) { rfb.viewOnly = true; setMode(ui.ctl, 'view'); ui.status.textContent = 'Watching'; } };
  wireCommon(root, ui, opts, () => '', () => { ended = true; rfb && rfb.disconnect(); });
  await start(opts.mode === 'view');
}

function wireCommon(root, ui, opts, session, stop) {
  const pop = ui.ctl.querySelector('[data-pop]');
  if (pop) pop.onclick = () => {
    const s = session();
    window.open(`/console/${encodeURIComponent(opts.asset)}${s ? `?session=${encodeURIComponent(s)}` : ''}`, `muster-${opts.asset}`, 'width=1100,height=700');
    stop();
    root.dispatchEvent(new CustomEvent('console-closed'));
  };
  ui.ctl.querySelector('[data-full]').onclick = () => (document.fullscreenElement ? document.exitFullscreen() : root.requestFullscreen());
  ui.ctl.querySelector('[data-end]').onclick = async () => {
    await endSession(session());
    stop();
    if (opts.popout) window.close(); else root.dispatchEvent(new CustomEvent('console-closed'));
  };
}

export function mount(root) {
  const opts = { asset: root.dataset.asset, session: root.dataset.session || '', mode: root.dataset.mode || 'control', popout: root.hasAttribute('data-popout') };
  return root.dataset.kind === 'desktop' ? openScreen(root, opts) : openTerminal(root, opts);
}

// pop-out page: start at once; asset page: the Open console button toggles the pane
for (const el of document.querySelectorAll('[data-console][data-autostart]')) mount(el);
for (const b of document.querySelectorAll('[data-console-open]')) {
  b.addEventListener('click', () => {
    const pane = document.getElementById(b.dataset.consoleOpen);
    if (!pane.hidden) return;
    pane.hidden = false;
    b.hidden = true;
    pane.addEventListener('console-closed', () => { pane.hidden = true; b.hidden = false; pane.innerHTML = ''; }, { once: true });
    mount(pane);
    pane.scrollIntoView({ block: 'nearest' });
  });
}
