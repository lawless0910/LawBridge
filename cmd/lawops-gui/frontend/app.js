// LawOps desktop UI. Talks to Go through window.go.main.App (bound
// methods returning Promises) and window.runtime events. No build step.
(() => {
  'use strict';

  const api = () => window.go.main.App;
  const rt = () => window.runtime;
  // Tool windows popped out into windows of their own (see popOut), by
  // dialog id: { w, doc }. Their elements live in those documents, so $
  // looks there too.
  const POP = new Map();
  const $ = (id) => document.getElementById(id) || popGet(id);
  function popGet(id) {
    for (const p of POP.values()) {
      const el = p.doc.getElementById(id);
      if (el) return el;
    }
    return null;
  }

  // ---------------------------------------------------------------- helpers
  function h(tag, props, ...children) {
    const el = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v == null || v === false) continue;
        if (k === 'class') el.className = v;
        else if (k === 'text') el.textContent = v;
        else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
        else el.setAttribute(k, v === true ? '' : String(v));
      }
    }
    for (const c of children.flat()) {
      if (c == null || c === false) continue;
      el.append(c instanceof Node ? c : String(c));
    }
    return el;
  }

  function icon(name) {
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('class', 'ico');
    svg.setAttribute('aria-hidden', 'true');
    const use = document.createElementNS(ns, 'use');
    use.setAttribute('href', '#' + name);
    svg.append(use);
    return svg;
  }

  const clamp = (n, lo, hi) => Math.max(lo, Math.min(hi, n));
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  // Wails rejects a call with the Go error's text.
  function errText(e) {
    const s = e && e.message ? e.message : String(e);
    return s.charAt(0).toUpperCase() + s.slice(1);
  }

  // localStorage only holds viewing conveniences; it may be unavailable.
  function pref(key, value) {
    try {
      if (value === undefined) return localStorage.getItem(key);
      localStorage.setItem(key, value);
    } catch (_) { /* ignore */ }
    return null;
  }

  function prefJSON(key, isValid, fallback) {
    try {
      const v = JSON.parse(pref(key) || 'null');
      return isValid(v) ? v : fallback;
    } catch (_) {
      return fallback;
    }
  }

  const isPlainObject = (v) => v != null && typeof v === 'object' && !Array.isArray(v);

  // hereDoc is the document of the window the user is in: a popped-out
  // tool window with the focus, or else the main one. Toasts and the
  // shared confirm and input dialogs show there.
  function hereDoc() {
    for (const p of POP.values()) if (p.doc.hasFocus()) return p.doc;
    return document;
  }
  function bringHere(el) {
    const doc = hereDoc();
    if (el.ownerDocument !== doc) doc.body.append(el);
  }
  const bringHome = (el) => { if (el.ownerDocument !== document) document.body.append(el); };

  let toastTimer = 0;
  function toast(msg, isError) {
    const t = $('toast');
    bringHere(t);
    t.textContent = msg;
    t.className = 'toast' + (isError ? ' error' : '');
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, isError ? 6000 : 1800);
  }

  const b64ToBytes = typeof Uint8Array.fromBase64 === 'function'
    ? (s) => Uint8Array.fromBase64(s)
    : (s) => {
      const bin = atob(s);
      const out = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
      return out;
    };

  // splitTarget parses what sshx.Target.String produces: user@host[:port]
  // with IPv6 hosts in brackets.
  function splitTarget(t) {
    const m = /^(?:(.*)@)?(\[[^\]]+\]|[^:@]+)(?::(\d+))?$/.exec(t || '');
    if (!m) return { user: '', host: t || '', port: 22 };
    return { user: m[1] || '', host: m[2].replace(/^\[|\]$/g, ''), port: Number(m[3] || 22) };
  }

  // ------------------------------------------------------------------ state
  const S = {
    sessions: [],
    selected: null,
    filter: '',
    lastUsed: prefJSON('lb.lastUsed', isPlainObject, {}), // session id -> ms
    tabs: new Map(), // id -> tab
    order: [],
    active: null,
    closed: new Set(), // tabs closed in the UI; late events are dropped
    early: new Map(), // events that arrived before Connect returned the tab
    prompts: [],
    prompt: null,
    withdrawn: new Set(), // prompt:done that arrived before its prompt
    fontSize: clamp(parseInt(pref('lb.fontSize') || '14', 10) || 14, 9, 28),
    windowTitle: '',
    quickKey: pref('lb.quickKey') || '', // key file for quick connect, kept until cleared
    multi: false, // typing goes to every tab ticked for it (tab.multi)
  };

  const FONT = '"Cascadia Mono", "Cascadia Code", Consolas, "DejaVu Sans Mono", monospace';
  const THEME = {
    background: '#0b0d12',
    foreground: '#d8dde6',
    cursor: '#2fd3be',
    cursorAccent: '#0b0d12',
    selectionBackground: 'rgba(47, 211, 190, 0.30)',
    selectionInactiveBackground: 'rgba(47, 211, 190, 0.16)',
    scrollbarSliderBackground: 'rgba(255, 255, 255, 0.12)',
    scrollbarSliderHoverBackground: 'rgba(255, 255, 255, 0.22)',
    scrollbarSliderActiveBackground: 'rgba(255, 255, 255, 0.30)',
    black: '#1b1f27', red: '#f2555a', green: '#3ecf8e', yellow: '#f0b429',
    blue: '#5aa7ff', magenta: '#c792ea', cyan: '#2fd3be', white: '#d8dde6',
    brightBlack: '#5c6577', brightRed: '#ff7b7f', brightGreen: '#6ee7b0', brightYellow: '#ffd166',
    brightBlue: '#8cc4ff', brightMagenta: '#ddb3ff', brightCyan: '#6ef0dd', brightWhite: '#ffffff',
  };

  // --------------------------------------------------------------- sessions
  async function loadSessions() {
    try {
      S.sessions = (await api().ListSessions()) || [];
    } catch (e) {
      S.sessions = [];
      toast('Không đọc được danh sách server: ' + errText(e), true);
    }
    if (S.selected && !S.sessions.some((s) => s.id === S.selected)) S.selected = null;
    renderSessions();
  }

  function addr(s) {
    const host = s.host.includes(':') ? '[' + s.host + ']' : s.host;
    return `${s.user}@${host}${s.port && s.port !== 22 ? ':' + s.port : ''}`;
  }

  function visibleSessions() {
    const q = S.filter.trim().toLowerCase();
    if (!q) return S.sessions;
    return S.sessions.filter((s) => (s.name + ' ' + addr(s)).toLowerCase().includes(q));
  }

  function renderSessions() {
    const items = visibleSessions();
    $('session-list').replaceChildren(...items.map((s) => h('li', {
      class: 'session' + (s.id === S.selected ? ' selected' : ''),
      role: 'option',
      'aria-selected': String(s.id === S.selected),
      'data-id': s.id,
      title: addr(s),
      onclick: () => selectSession(s.id),
      ondblclick: () => connectSession(s),
      oncontextmenu: (e) => {
        e.preventDefault();
        selectSession(s.id);
        sessionMenu(s, e.clientX, e.clientY);
      },
    },
    icon('i-server'),
    h('span', { class: 'session-name', text: s.name }),
    h('span', { class: 'session-addr', text: addr(s) }),
    h('span', { class: 'session-open' },
      h('button', {
        class: 'btn btn-primary', type: 'button', text: 'Mở', tabindex: '-1',
        onclick: (e) => { e.stopPropagation(); connectSession(s); },
      })))));
    $('session-count').textContent = S.sessions.length ? `(${S.sessions.length})` : '';
    $('session-empty').hidden = S.sessions.length > 0;
    renderRecent();
  }

  // The welcome screen offers the most recently used servers first.
  function renderRecent() {
    const used = (s) => S.lastUsed[s.id] || 0;
    const items = [...S.sessions].sort((a, b) => used(b) - used(a)).slice(0, 6);
    $('recent').replaceChildren(...items.map((s) => h('button', {
      class: 'recent-card', type: 'button', title: addr(s),
      onclick: () => connectSession(s),
    }, h('b', { text: s.name }), h('span', { text: addr(s) }))));
  }

  function selectSession(id) {
    S.selected = id;
    for (const li of $('session-list').children) {
      const on = li.dataset.id === id;
      li.classList.toggle('selected', on);
      li.setAttribute('aria-selected', String(on));
      if (on) li.scrollIntoView({ block: 'nearest' });
    }
  }

  function connectSession(s) {
    S.lastUsed[s.id] = Date.now();
    for (const id of Object.keys(S.lastUsed)) {
      if (!S.sessions.some((x) => x.id === id)) delete S.lastUsed[id];
    }
    pref('lb.lastUsed', JSON.stringify(S.lastUsed));
    renderRecent();
    openTab({ session_id: s.id }).catch((e) => toast(errText(e), true));
  }

  function sessionMenu(s, x, y) {
    showMenu(x, y, [
      { label: 'Kết nối', run: () => connectSession(s) },
      { label: 'Sửa…', run: () => openSessionDialog(s) },
      { label: 'Nhân bản…', run: () => openSessionDialog(null, { ...s, name: s.name + ' (bản sao)' }) },
      '-',
      { label: 'Xoá', danger: true, run: () => deleteSession(s) },
    ]);
  }

  async function deleteSession(s) {
    const ok = await confirmDialog('Xoá server?',
      `Xoá "${s.name}" (${addr(s)}) khỏi danh sách. Các tab đang mở không bị ảnh hưởng.`, 'Xoá', true);
    if (!ok) return;
    try {
      await api().DeleteSession(s.id);
      await loadSessions();
    } catch (e) {
      toast(errText(e), true);
    }
  }

  // --------------------------------------------------------- session dialog
  let editing = null;
  let editTab = null; // the tab whose connection the dialog changes

  // openSessionDialog adds or edits a saved server; given a tab, it
  // changes where that tab connects to (and the saved server it came
  // from, if ticked) and connects it again.
  function openSessionDialog(sess, prefill, tab) {
    editing = sess || null;
    editTab = tab || null;
    const f = $('session-form');
    const fld = (n) => f.elements.namedItem(n);
    const v = sess || prefill || {};
    $('session-title').textContent = tab ? 'Sửa thông tin kết nối' : sess ? 'Sửa server' : 'Thêm server';
    $('session-sub').hidden = !tab;
    $('session-sub').textContent = tab ? 'Tab: ' + tab.state.title : '';
    fld('name').value = v.name || '';
    fld('host').value = v.host || '';
    fld('port').value = v.port && v.port !== 22 ? String(v.port) : '';
    fld('user').value = v.user || '';
    fld('key_path').value = v.key_path || '';
    fld('jump').value = v.jump || '';
    fld('save_too').checked = true;
    $('session-save-row').hidden = !(tab && sess);
    $('session-save-text').textContent = sess ? `Lưu luôn vào server "${sess.name}"` : '';
    const live = tab && ['connecting', 'connected'].includes(tab.state.state);
    $('session-live').hidden = !live;
    $('session-live').textContent = live
      ? 'Tab đang kết nối: kết nối này sẽ đóng rồi mở lại với thông tin mới.' +
        (netState(tab) ? ' Internet đang bật cho server sẽ tắt.' : '')
      : '';
    $('session-save').hidden = !!tab;
    $('session-go').textContent = tab ? 'Kết nối lại' : 'Lưu và kết nối';
    showNameRow();
    $('session-error').hidden = true;
    $('session-dialog').showModal();
    (v.host && !tab ? fld('name') : fld('host')).focus();
  }

  // A tab not saved as a server has no name to edit.
  function showNameRow() {
    $('session-name-row').hidden = !!editTab && !(editing && $('session-form').elements.namedItem('save_too').checked);
  }

  function editTabConnection(tab) {
    const s = tab.state;
    const sess = s.session_id && S.sessions.find((x) => x.id === s.session_id);
    if (sess) openSessionDialog(sess, null, tab);
    else openSessionDialog(null, { ...splitTarget(s.target), key_path: tab.req.key_path || '', jump: tab.req.jump || '' }, tab);
  }

  // retargetTab points a tab at req and connects it again; the tab's
  // state events show the new name and the connection as it goes.
  async function retargetTab(tab, req) {
    await api().Retarget(tab.id, req);
    tunCount(tab, []); // Go stopped them: they went to the other server
    tab.tunAuto = ''; // the saved ones start again on the new connection
    tab.req = req;
    tab.files = null; // another server, perhaps: start at its home folder
    if (S.active === tab.id) tab.term.focus();
  }

  async function submitSession(e) {
    e.preventDefault();
    const f = $('session-form');
    const fld = (n) => f.elements.namedItem(n);
    const action = e.submitter ? e.submitter.value : 'save';
    const err = $('session-error');
    const host = fld('host').value.trim();
    const user = fld('user').value.trim();
    const portText = fld('port').value.trim();
    const port = portText ? Number(portText) : 22;
    let problem = '';
    if (!host) problem = 'Hãy nhập host.';
    else if (!user) problem = 'Hãy nhập user.';
    else if (!Number.isInteger(port) || port < 1 || port > 65535) problem = 'Port phải từ 1 đến 65535.';
    if (problem) {
      err.textContent = problem;
      err.hidden = false;
      return;
    }
    const keyPath = fld('key_path').value.trim();
    const jump = fld('jump').value.trim();
    try {
      if (editTab) {
        const tab = editTab;
        let req;
        if (editing && fld('save_too').checked) {
          const saved = await api().SaveSession({ id: editing.id, name: fld('name').value.trim(), host, port, user, key_path: keyPath, jump });
          await loadSessions();
          req = { session_id: saved.id };
        } else {
          req = { target: addr({ user, host, port }) };
          if (keyPath) req.key_path = keyPath;
          if (jump) req.jump = jump;
        }
        await retargetTab(tab, req);
        $('session-dialog').close();
        return;
      }
      const saved = await api().SaveSession({
        id: editing ? editing.id : '',
        name: fld('name').value.trim(),
        host,
        port,
        user,
        key_path: keyPath,
        jump,
      });
      $('session-dialog').close();
      await loadSessions();
      selectSession(saved.id);
      if (action === 'connect') connectSession(saved);
    } catch (e2) {
      err.textContent = errText(e2);
      err.hidden = false;
    }
  }

  // ------------------------------------------------------------------- tabs
  function early(id, fn) {
    if (S.closed.has(id)) return;
    let q = S.early.get(id);
    if (!q) S.early.set(id, (q = []));
    q.push(fn);
  }

  // showTerm makes el the only visible terminal, including one whose tab
  // is still being created.
  function showTerm(el) {
    for (const t of $('stage').querySelectorAll('.term')) {
      t.classList.toggle('active', t === el);
      t.parentElement.classList.toggle('active', t === el);
    }
  }

  async function openTab(req) {
    // A pane holds the terminal and, when panes are tiled (multi mode),
    // a title bar with the tab's state and its multi checkbox.
    const el = h('div', { class: 'term' });
    const pane = h('div', { class: 'pane' }, el);
    $('stage').append(pane);
    showStage(true);
    showTerm(el);

    const term = new window.Terminal({
      fontFamily: FONT,
      fontSize: S.fontSize,
      lineHeight: 1.12,
      cursorBlink: true,
      scrollback: 10000,
      theme: THEME,
      drawBoldTextInBrightColors: true,
      rightClickSelectsWord: false,
      smoothScrollDuration: 0,
    });
    const fit = new window.FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(el);
    try { fit.fit(); } catch (_) { /* not measurable yet */ }

    let st;
    try {
      st = await api().Connect({ ...req, cols: term.cols, rows: term.rows });
    } catch (e) {
      term.dispose();
      pane.remove();
      if (S.tabs.has(S.active)) activate(S.active);
      else showStage(S.tabs.size > 0);
      throw e;
    }
    const tab = {
      id: st.id, req, state: st, el, pane, term, fit,
      btn: null, dot: null, label: null,
      queue: [], sending: false,
      multi: false,
      unacked: 0, ackTimer: 0, resizeTimer: 0, copyTimer: 0,
    };
    S.tabs.set(tab.id, tab);
    S.order.push(tab.id);
    wireTerminal(tab);
    activate(tab.id);
    const q = S.early.get(tab.id);
    if (q) {
      S.early.delete(tab.id);
      q.forEach((fn) => fn());
    }
    return tab;
  }

  function wireTerminal(tab) {
    const { term, el } = tab;
    tab.paneDot = h('span', { class: 'dot' });
    tab.paneTitle = h('span', { class: 'pane-title' });
    tab.paneCheck = h('input', {
      type: 'checkbox', class: 'tab-multi', title: 'Gửi phím gõ tới máy này', 'aria-label': 'Gửi phím gõ tới máy này',
      onchange: (e) => { tab.multi = e.target.checked; renderTabs(); },
    });
    tab.pane.prepend(h('div', { class: 'pane-head', onclick: () => activate(tab.id) },
      tab.paneDot, tab.paneTitle, h('label', { class: 'pane-multi', onclick: (e) => e.stopPropagation() }, tab.paneCheck, 'Gõ chung')));
    // With panes tiled, clicking into one makes its tab the active one.
    el.addEventListener('focusin', () => { if (S.active !== tab.id) activate(tab.id); });
    term.onData((d) => sendInput(tab, d, false));
    term.onBinary((d) => sendInput(tab, d, true));
    term.onResize(({ cols, rows }) => {
      clearTimeout(tab.resizeTimer);
      tab.resizeTimer = setTimeout(() => api().Resize(tab.id, cols, rows).catch(() => {}), 60);
      if (tab.id === S.active) updateStatus();
    });
    term.attachCustomKeyEventHandler((e) => termKey(tab, e));
    // As in PuTTY: selecting copies, right click pastes.
    term.onSelectionChange(() => {
      clearTimeout(tab.copyTimer);
      tab.copyTimer = setTimeout(() => {
        if (S.tabs.has(tab.id) && term.hasSelection()) copySelection(tab, false);
      }, 150);
    });
    el.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      // With mouse reporting on, right click belongs to the remote program;
      // Shift+right click still pastes.
      if (term.modes.mouseTrackingMode !== 'none' && !e.shiftKey) return;
      paste(tab);
    });
  }

  // Input is sent one call at a time: Wails runs bound calls concurrently,
  // so separate calls could reach the shell out of order.
  function sendInput(tab, data, binary) {
    // In multi mode, what is typed in a ticked tab goes to every ticked
    // tab that is connected (not to closed ones: Enter would reconnect them).
    if (S.multi && tab.multi) {
      for (const t of S.tabs.values()) {
        if (t === tab || (t.multi && t.state.state === 'connected')) enqueue(t, data, binary);
      }
      return;
    }
    enqueue(tab, data, binary);
  }

  function enqueue(tab, data, binary) {
    const last = tab.queue[tab.queue.length - 1];
    if (last && last.binary === binary) last.data += data;
    else tab.queue.push({ binary, data });
    if (!tab.sending) pumpInput(tab);
  }

  async function pumpInput(tab) {
    tab.sending = true;
    while (tab.queue.length) {
      const item = tab.queue.shift();
      try {
        if (item.binary) await api().WriteBinary(tab.id, btoa(item.data));
        else await api().Write(tab.id, item.data);
      } catch (_) {
        tab.queue.length = 0; // the tab is gone
      }
    }
    tab.sending = false;
  }

  function onData(id, b64) {
    const tab = S.tabs.get(id);
    if (!tab) {
      early(id, () => onData(id, b64));
      return;
    }
    const bytes = b64ToBytes(b64);
    tab.term.write(bytes, () => ack(tab, bytes.length));
  }

  // Rendered output is acknowledged in batches; the Go side pauses reading
  // when too much is outstanding.
  function ack(tab, n) {
    tab.unacked += n;
    if (tab.unacked >= 65536) flushAck(tab);
    else if (!tab.ackTimer) tab.ackTimer = setTimeout(() => flushAck(tab), 20);
  }

  function flushAck(tab) {
    clearTimeout(tab.ackTimer);
    tab.ackTimer = 0;
    const n = tab.unacked;
    tab.unacked = 0;
    if (n > 0 && S.tabs.has(tab.id)) api().Ack(tab.id, n).catch(() => {});
  }

  function onTabState(s) {
    const tab = S.tabs.get(s.id);
    if (!tab) {
      early(s.id, () => onTabState(s));
      return;
    }
    tab.state = s;
    if (s.state === 'connected' && s.session_id && tab.tunAuto !== s.session_id) {
      tab.tunAuto = s.session_id; // once per server: running tunnels outlive a reconnect
      autoTunnels(tab);
    }
    renderTabs();
    if (S.active === s.id) updateStatus();
  }

  function activate(id) {
    const tab = S.tabs.get(id);
    if (!tab) return;
    S.active = id;
    showTerm(tab.el);
    useGL(tab);
    showStage(true);
    renderTabs();
    tab.btn.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    updateStatus();
    requestAnimationFrame(() => {
      fitTab(tab);
      if (S.active === id && !modalOpen()) tab.term.focus();
    });
  }

  function fitTab(tab) {
    try { tab.fit.fit(); } catch (_) { /* not measurable */ }
  }

  // Terminals on screen draw with the GPU (xterm's WebGL renderer), far
  // faster than the DOM renderer when output scrolls fast. A page gets only
  // a few WebGL contexts (Chromium drops the oldest past 16), so only the
  // terminals shown last keep one; the others go back to the DOM renderer,
  // which does not draw them while they are hidden anyway. Software WebGL
  // (no usable GPU) is slower than the DOM renderer and is not used.
  const GL_MAX = 6;
  const glTabs = []; // tabs drawing with WebGL, the one shown last at the end
  let glOK = null; // not known until first needed

  function glAvailable() {
    if (glOK !== null) return glOK;
    glOK = false;
    try {
      const g = document.createElement('canvas').getContext('webgl2', { failIfMajorPerformanceCaveat: !window.__lbSoftwareGL });
      glOK = !!g && !!window.WebglAddon;
      if (g) g.getExtension('WEBGL_lose_context')?.loseContext();
    } catch (_) { /* no WebGL */ }
    return glOK;
  }

  function onScreen(tab) {
    return tab.pane.classList.contains('active') || $('stage').classList.contains('grid');
  }

  function useGL(tab) {
    if (!S.tabs.has(tab.id) || !glAvailable() || tab.glLost >= 3) return;
    const i = glTabs.indexOf(tab);
    if (i >= 0) {
      glTabs.push(...glTabs.splice(i, 1));
      return;
    }
    while (glTabs.length >= GL_MAX) {
      const old = glTabs.find((t) => !onScreen(t));
      if (!old) return; // every context is on screen (many tiled panes)
      dropGL(old);
    }
    try {
      const gl = new window.WebglAddon.WebglAddon();
      // A lost context (GPU reset, driver update, too many contexts) leaves
      // the terminal with the DOM renderer; it is tried again when shown.
      gl.onContextLoss(() => {
        tab.glLost = (tab.glLost || 0) + 1;
        dropGL(tab);
      });
      tab.term.loadAddon(gl);
      tab.gl = gl;
      glTabs.push(tab);
    } catch (_) {
      glOK = false; // WebGL refused after all: keep the DOM renderer
    }
  }

  function dropGL(tab) {
    const i = glTabs.indexOf(tab);
    if (i >= 0) glTabs.splice(i, 1);
    const gl = tab.gl;
    if (!gl) return;
    tab.gl = null;
    // The addon leaves its context to the garbage collector; until then it
    // counts against the page's limit, and Chromium would take the oldest
    // live one, from a terminal on screen. So it is let go of here.
    const ctxs = [...tab.term.element.querySelectorAll('.xterm-screen canvas')]
      .map((c) => c.getContext('webgl2')).filter(Boolean);
    try { gl.dispose(); } catch (_) { /* already gone */ }
    ctxs.forEach((c) => c.getExtension('WEBGL_lose_context')?.loseContext());
  }

  function closeTab(id) {
    const tab = S.tabs.get(id);
    if (!tab) return;
    const idx = S.order.indexOf(id);
    S.tabs.delete(id);
    S.order.splice(idx, 1);
    S.closed.add(id);
    closeTabWins(id);
    S.early.delete(id);
    S.prompts = S.prompts.filter((p) => p.tab_id !== id);
    clearTimeout(tab.ackTimer);
    clearTimeout(tab.resizeTimer);
    clearTimeout(tab.copyTimer);
    tab.queue.length = 0;
    api().CloseTab(id).catch(() => {});
    dropGL(tab);
    tab.term.dispose();
    tab.pane.remove();
    if (tab.btn) tab.btn.remove();
    if (S.active === id) {
      S.active = null;
      const next = S.order[Math.min(idx, S.order.length - 1)];
      if (next) activate(next);
      else {
        showStage(false);
        updateStatus();
      }
    }
    renderTabs();
  }

  function cycleTab(dir) {
    if (S.order.length < 2) return;
    const i = S.order.indexOf(S.active);
    activate(S.order[(i + dir + S.order.length) % S.order.length]);
  }

  function duplicateTab(tab) {
    const s = tab.state;
    const req = s.session_id ? { session_id: s.session_id } : { target: s.target };
    if (!s.session_id && tab.req.key_path) req.key_path = tab.req.key_path;
    if (!s.session_id && tab.req.jump) req.jump = tab.req.jump;
    openTab(req).catch((e) => toast(errText(e), true));
  }

  function reconnectTab(tab) {
    api().Reconnect(tab.id, tab.term.cols, tab.term.rows).catch((e) => toast(errText(e), true));
    tab.term.focus();
  }

  function tabMenu(tab, x, y) {
    const s = tab.state;
    const items = [];
    if (s.state === 'closed' || s.state === 'failed') {
      items.push({ label: 'Kết nối lại', run: () => reconnectTab(tab) });
    }
    items.push({ label: 'Nhân bản tab', run: () => duplicateTab(tab) });
    items.push({ label: 'Sửa thông tin kết nối…', run: () => editTabConnection(tab) });
    if (!s.session_id) {
      items.push({
        label: 'Lưu thành server…',
        run: () => openSessionDialog(null, { ...splitTarget(s.target), name: '', key_path: tab.req.key_path || '', jump: tab.req.jump || '' }),
      });
    }
    const ns = netState(tab);
    if (s.state === 'connected' || ns) {
      items.push('-');
      if (ns === '') items.push({ label: 'Bật Internet cho server', run: () => toggleInternet(tab) });
      else if (ns === 'on') items.push({ label: 'Tắt Internet', run: () => toggleInternet(tab) });
      else if (ns === 'starting') items.push({ label: 'Huỷ bật Internet', run: () => toggleInternet(tab) });
      if (s.state === 'connected' && ns === '') {
        items.push({ label: 'Gỡ proxy-guard khỏi server…', danger: true, run: () => uninstallGuard(tab) });
      }
    }
    items.push('-', { label: 'Đóng tab', run: () => closeTab(tab.id) });
    if (S.order.length > 1) {
      items.push({
        label: 'Đóng các tab khác',
        run: () => S.order.filter((x2) => x2 !== tab.id).forEach(closeTab),
      });
    }
    showMenu(x, y, items);
  }

  // Tab elements are created once and updated in place, so a click is not
  // lost when a state change re-renders the strip.
  function tabButton(tab) {
    if (tab.btn) return tab.btn;
    const id = tab.id;
    tab.dot = h('span', { class: 'dot' });
    tab.label = h('span', { class: 'tab-title' });
    tab.mcheck = h('input', {
      type: 'checkbox', class: 'tab-multi', hidden: true,
      title: 'Gửi phím gõ tới tab này', 'aria-label': 'Gửi phím gõ tới tab này',
      onclick: (e) => e.stopPropagation(),
      onchange: (e) => { tab.multi = e.target.checked; renderTabs(); },
    });
    tab.netIco = h('span', { class: 'tab-net', title: 'Server này đang dùng Internet qua máy này', hidden: true }, icon('i-globe'));
    tab.btn = h('div', {
      class: 'tab',
      role: 'tab',
      onmousedown: (e) => { if (e.button === 1) e.preventDefault(); },
      onauxclick: (e) => { if (e.button === 1) closeTab(id); },
      onclick: () => activate(id),
      oncontextmenu: (e) => {
        e.preventDefault();
        tabMenu(tab, e.clientX, e.clientY);
      },
    },
    tab.mcheck,
    tab.dot,
    tab.label,
    tab.netIco,
    h('span', {
      class: 'tab-close', role: 'button', title: 'Đóng tab (Ctrl+Shift+W)', 'aria-label': 'Đóng tab',
      onclick: (e) => { e.stopPropagation(); closeTab(id); },
    }, icon('i-x')));
    return tab.btn;
  }

  function renderTabs() {
    renderRunTargets();
    const box = $('tabs');
    const want = S.order.map((id) => tabButton(S.tabs.get(id)));
    const have = box.children;
    if (want.length !== have.length || want.some((el, i) => have[i] !== el)) box.replaceChildren(...want);
    for (const id of S.order) {
      const tab = S.tabs.get(id);
      const s = tab.state;
      const on = id === S.active;
      tab.btn.classList.toggle('active', on);
      tab.btn.setAttribute('aria-selected', String(on));
      tab.btn.title = [...new Set([s.title, s.target, s.message].filter(Boolean))].join('\n');
      tab.dot.className = 'dot ' + (s.state || '');
      tab.label.textContent = s.title;
      const ns = netState(tab);
      tab.netIco.hidden = ns === '';
      tab.netIco.classList.toggle('busy', ns === 'starting' || ns === 'stopping');
      tab.mcheck.hidden = !S.multi;
      tab.mcheck.checked = tab.multi;
      tab.btn.classList.toggle('in-multi', S.multi && tab.multi);
      tab.paneDot.className = 'dot ' + (s.state || '');
      tab.paneTitle.textContent = s.title;
      tab.paneCheck.checked = tab.multi;
      tab.pane.classList.toggle('ticked', S.multi && tab.multi);
      tab.pane.style.order = String(S.order.indexOf(id));
    }
    renderMulti();
    layoutPanes();
  }

  // ------------------------------------------------------------ multi mode
  // Like MobaXterm's MultiExec: while on, keys typed in a ticked tab go to
  // every ticked, connected tab.
  function toggleMulti(on = !S.multi) {
    S.multi = on;
    if (on) {
      // Start with every connected tab ticked; untick the ones to leave out.
      for (const t of S.tabs.values()) t.multi = t.state.state === 'connected';
    }
    renderTabs();
    const tab = S.tabs.get(S.active);
    if (tab) tab.term.focus();
  }

  // In multi mode the open tabs are tiled, so every server can be seen
  // while typing once for all of them.
  let paneLayout = '';
  function layoutPanes() {
    const n = S.order.length;
    const grid = S.multi && n > 1;
    const cols = grid ? Math.ceil(Math.sqrt(n)) : 1;
    const rows = grid ? Math.ceil(n / cols) : 1;
    const key = grid ? `${cols}x${rows}:${S.order.join()}` : '';
    if (key === paneLayout) return;
    paneLayout = key;
    const st = $('stage');
    st.classList.toggle('grid', grid);
    st.style.gridTemplateColumns = grid ? `repeat(${cols}, minmax(0, 1fr))` : '';
    st.style.gridTemplateRows = grid ? `repeat(${rows}, minmax(0, 1fr))` : '';
    if (grid) S.order.forEach((id) => useGL(S.tabs.get(id)));
    requestAnimationFrame(() => S.tabs.forEach(fitTab));
  }

  function renderMulti() {
    const ticked = S.order.map((id) => S.tabs.get(id)).filter((t) => t.multi && t.state.state === 'connected');
    $('multi-bar').hidden = !S.multi;
    $('app').classList.toggle('multi-on', S.multi);
    $('multi-toggle').classList.toggle('on', S.multi);
    $('multi-toggle').setAttribute('aria-pressed', String(S.multi));
    if (!S.multi) return;
    $('multi-text').textContent = ticked.length
      ? `Gõ một lần cho ${ticked.length} máy: ${ticked.map((t) => t.state.title).join(', ')}`
      : 'Gõ một lần cho nhiều máy: tick ô ở các tab muốn điều khiển cùng lúc';
  }

  function showStage(hasTabs) {
    $('welcome').hidden = hasTabs;
    if (!hasTabs) requestAnimationFrame(() => $('welcome-input').focus());
  }

  // -------------------------------------------------------------- clipboard
  async function copySelection(tab, clear) {
    const text = tab.term.getSelection();
    if (!text) return;
    try {
      if ((await rt().ClipboardSetText(text)) === false) throw new Error('clipboard');
      if (clear) {
        tab.term.clearSelection();
        toast('Đã copy');
      }
    } catch (_) {
      toast('Không copy được vào clipboard', true);
    }
  }

  async function paste(tab) {
    let text = '';
    try {
      text = (await rt().ClipboardGetText()) || '';
    } catch (_) {
      toast('Không đọc được clipboard', true);
    }
    if (!text || !S.tabs.has(tab.id)) return;
    // Without bracketed paste the shell runs each line as soon as it
    // arrives, so confirm first.
    if (/[\r\n]/.test(text) && !tab.term.modes.bracketedPasteMode) {
      const lines = text.split(/\r\n|\r|\n/).filter((l) => l.trim()).length;
      const ok = await confirmDialog('Dán nội dung có xuống dòng?',
        `Clipboard có ${Math.max(lines, 1)} dòng kèm ký tự xuống dòng: shell sẽ chạy ngay từng dòng như một lệnh.`,
        'Vẫn dán', false);
      if (!ok || !S.tabs.has(tab.id)) return;
    }
    tab.term.paste(text);
    tab.term.focus();
  }

  // --------------------------------------------------------------- keyboard
  function termKey(tab, e) {
    if (e.type !== 'keydown') return true;
    const ctrl = e.ctrlKey && !e.altKey && !e.metaKey;
    const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    // Ctrl+C copies only when there is a selection; otherwise it is ^C.
    if (ctrl && key === 'c' && (e.shiftKey || tab.term.hasSelection())) {
      e.preventDefault();
      copySelection(tab, true);
      return false;
    }
    if (ctrl && !e.shiftKey && key === 'Insert') {
      e.preventDefault();
      copySelection(tab, true);
      return false;
    }
    if ((ctrl && key === 'v') || (e.shiftKey && !e.ctrlKey && !e.altKey && key === 'Insert')) {
      e.preventDefault();
      paste(tab);
      return false;
    }
    return !appShortcut(e);
  }

  // appShortcut handles app-wide shortcuts and reports whether it did.
  // Plain Ctrl+letter stays with the terminal (Ctrl+B is tmux's prefix).
  function appShortcut(e) {
    if (e.type !== 'keydown' || !e.ctrlKey || e.altKey || e.metaKey) return false;
    const k = e.key.length === 1 ? e.key.toUpperCase() : e.key;
    if (e.shiftKey) {
      switch (k) {
        case 'T': focusQuick(); break;
        case 'N': openSessionDialog(); break;
        case 'W': if (S.active) closeTab(S.active); break;
        case 'B': toggleSidebar(); break;
        case 'M': toggleMulti(); break;
        case 'E': toggleFiles(); break;
        case 'Tab': cycleTab(-1); break;
        case '+': zoom(1); break;
        default: return false;
      }
    } else {
      switch (k) {
        case 'Tab': case 'PageDown': cycleTab(1); break;
        case 'PageUp': cycleTab(-1); break;
        case '=': case '+': zoom(1); break;
        case '-': zoom(-1); break;
        case '0': zoom(0); break;
        default: return false;
      }
    }
    e.preventDefault();
    return true;
  }

  function zoom(dir) {
    S.fontSize = dir === 0 ? 14 : clamp(S.fontSize + dir, 9, 28);
    pref('lb.fontSize', String(S.fontSize));
    for (const t of S.tabs.values()) {
      t.term.options.fontSize = S.fontSize;
      fitTab(t);
    }
    toast(`Cỡ chữ ${S.fontSize}px`);
  }

  function focusQuick() {
    if ($('app').classList.contains('sidebar-hidden')) toggleSidebar(false);
    const input = S.tabs.size ? $('quick-input') : $('welcome-input');
    input.focus();
    input.select();
  }

  function toggleSidebar(hide) {
    const hidden = hide !== undefined ? hide : !$('app').classList.contains('sidebar-hidden');
    $('app').classList.toggle('sidebar-hidden', hidden);
    pref('lb.sidebarHidden', hidden ? '1' : '0');
    requestAnimationFrame(() => S.tabs.forEach(fitTab));
  }

  // ---------------------------------------------------------- quick connect
  function recentTargets() {
    return prefJSON('lb.recentTargets', Array.isArray, []).filter((x) => typeof x === 'string');
  }

  function renderTargetHistory() {
    let dl = $('recent-targets');
    if (!dl) {
      dl = h('datalist', { id: 'recent-targets' });
      document.body.append(dl);
    }
    dl.replaceChildren(...recentTargets().map((t) => h('option', { value: t })));
  }

  function rememberTarget(t) {
    const list = [t, ...recentTargets().filter((x) => x !== t)].slice(0, 12);
    pref('lb.recentTargets', JSON.stringify(list));
    renderTargetHistory();
  }

  const baseName = (p) => p.split(/[\\/]/).pop() || p;

  // The key chosen for quick connect shows under both quick-connect boxes
  // and stays chosen, across restarts, until cleared. Without one, Go tries
  // ssh-agent and the default keys in ~/.ssh.
  function setQuickKey(path) {
    S.quickKey = (path || '').trim();
    pref('lb.quickKey', S.quickKey);
    renderQuickKey();
  }

  function renderQuickKey() {
    const k = S.quickKey;
    for (const chip of document.querySelectorAll('.key-chip')) {
      chip.hidden = !k;
      chip.title = k ? 'Kết nối nhanh dùng key ' + k : '';
      chip.querySelector('.key-chip-name').textContent = k ? baseName(k) : '';
    }
    for (const b of document.querySelectorAll('.key-pick')) {
      b.classList.toggle('on', !!k);
      b.title = k ? `Đổi SSH key (đang dùng ${baseName(k)})` : 'Chọn SSH key cho kết nối nhanh';
    }
  }

  async function pickQuickKey(input) {
    try {
      const p = await api().PickKeyFile();
      if (p) setQuickKey(p);
    } catch (e) {
      toast(errText(e), true);
    }
    input.focus();
  }

  async function quickConnect(input, errEl) {
    const target = input.value.trim();
    errEl.hidden = true;
    if (!target) {
      input.focus();
      return;
    }
    const req = { target };
    if (S.quickKey) req.key_path = S.quickKey;
    try {
      await openTab(req);
      rememberTarget(target);
      input.value = '';
    } catch (e) {
      errEl.textContent = errText(e);
      errEl.hidden = false;
      input.focus();
    }
  }

  // ---------------------------------------------------------------- prompts
  function onPrompt(req) {
    if (S.withdrawn.delete(req.id)) return;
    if (S.closed.has(req.tab_id)) {
      api().AnswerPrompt(req.id, false, []).catch(() => {});
      return;
    }
    if (!S.tabs.has(req.tab_id)) {
      early(req.tab_id, () => onPrompt(req));
      return;
    }
    S.prompts.push(req);
    if (!S.prompt) nextPrompt();
  }

  function withdrawPrompt(id) {
    if (S.prompt && S.prompt.id === id) {
      closePrompt();
      nextPrompt();
      return;
    }
    const n = S.prompts.length;
    S.prompts = S.prompts.filter((p) => p.id !== id);
    if (S.prompts.length === n) S.withdrawn.add(id); // its prompt is still buffered
  }

  function nextPrompt() {
    const req = S.prompts.shift();
    S.prompt = req || null;
    if (!req) return;
    if (S.active !== req.tab_id) activate(req.tab_id);
    const tab = S.tabs.get(req.tab_id);
    const isHostKey = req.kind === 'hostkey';

    const ico = $('prompt-ico');
    ico.replaceChildren(icon(isHostKey ? 'i-shield' : req.kind === 'confirm' ? 'i-globe' : 'i-key').firstChild);
    ico.classList.toggle('warn', isHostKey);
    $('prompt-title').textContent = req.title;
    $('prompt-tab').textContent = tab ? [...new Set([tab.state.title, tab.state.target])].join(' · ') : '';
    $('prompt-message').textContent = req.message;

    $('prompt-fingerprint').hidden = !isHostKey;
    $('fp-host').textContent = isHostKey ? req.host : '';
    $('fp-type').textContent = isHostKey ? req.key_type : '';
    $('fp-value').textContent = isHostKey ? req.fingerprint : '';
    $('prompt-error').textContent = req.error || '';
    $('prompt-error').hidden = !req.error;
    $('prompt-note').textContent = req.note || '';
    $('prompt-note').hidden = !req.note;

    $('prompt-fields').replaceChildren(...(req.fields || []).map((f, i) => h('label', { class: 'field' },
      h('span', { text: f.label }),
      h('input', {
        class: 'input' + (f.secret ? '' : ' mono'),
        type: f.secret ? 'password' : 'text',
        name: 'f' + i,
        autocomplete: 'off',
        spellcheck: 'false',
      }))));
    $('prompt-ok').textContent = req.confirm || 'OK';

    $('prompt-dialog').showModal();
    // For a host key, Cancel has focus so a stray Enter never trusts it.
    const first = $('prompt-fields').querySelector('input');
    if (isHostKey || !first) $('prompt-cancel').focus();
    else first.focus();
  }

  function closePrompt() {
    $('prompt-fields').replaceChildren(); // drop typed secrets from the DOM
    if ($('prompt-dialog').open) $('prompt-dialog').close();
    S.prompt = null;
  }

  function answerPrompt(ok) {
    const req = S.prompt;
    if (!req) return;
    const values = ok ? [...$('prompt-fields').querySelectorAll('input')].map((i) => i.value) : [];
    closePrompt();
    api().AnswerPrompt(req.id, ok, values).catch(() => {});
    setTimeout(() => {
      nextPrompt();
      const tab = S.tabs.get(S.active);
      if (!S.prompt && tab) tab.term.focus();
    }, 0);
  }

  // -------------------------------------------------------- menus & dialogs
  function showMenu(x, y, items) {
    const m = $('menu');
    m.replaceChildren(...items.map((it) => (it === '-' ? h('hr') : h('button', {
      type: 'button',
      role: 'menuitem',
      class: it.danger ? 'danger' : null,
      text: it.label,
      onclick: () => {
        hideMenu();
        it.run();
      },
    }))));
    m.hidden = false;
    const r = m.getBoundingClientRect();
    m.style.left = clamp(x, 4, window.innerWidth - r.width - 4) + 'px';
    m.style.top = clamp(y, 4, window.innerHeight - r.height - 4) + 'px';
    const first = m.querySelector('button');
    if (first) first.focus();
  }

  function hideMenu() {
    $('menu').hidden = true;
  }

  function menuKey(e) {
    const buttons = [...$('menu').querySelectorAll('button')];
    const i = buttons.indexOf(document.activeElement);
    if (e.key === 'ArrowDown') buttons[(i + 1) % buttons.length].focus();
    else if (e.key === 'ArrowUp') buttons[(i - 1 + buttons.length) % buttons.length].focus();
    else if (e.key === 'Escape' || e.key === 'Tab') {
      hideMenu();
      const tab = S.tabs.get(S.active);
      if (tab) tab.term.focus();
    } else return;
    e.preventDefault();
  }

  // closed resolves with the returnValue of dialog d, just shown, once it
  // closes. It watches the open attribute rather than waiting for the
  // close event, which comes later as a task and so can reach a dialog
  // already shown again (and, in headless Edge, sometimes not at all).
  function closed(d) {
    return new Promise((resolve) => {
      const mo = new MutationObserver(() => {
        if (d.open) return;
        mo.disconnect();
        resolve(d.returnValue);
      });
      mo.observe(d, { attributes: true, attributeFilter: ['open'] });
    });
  }

  function confirmDialog(title, message, okLabel, danger) {
    const d = $('confirm-dialog');
    $('confirm-title').textContent = title;
    $('confirm-message').textContent = message;
    $('confirm-ok').textContent = okLabel;
    $('confirm-ok').className = 'btn ' + (danger ? 'btn-danger' : 'btn-primary');
    d.returnValue = 'cancel';
    bringHere(d);
    d.showModal();
    return closed(d).then((rv) => {
      bringHome(d);
      return rv === 'ok';
    });
  }

  // ----------------------------------------------------------- tool windows
  // Tools open as floating windows (non-modal dialogs), several at once,
  // with the terminals still usable behind them: drag one by its title
  // bar, resize it from its corner, click it to bring it to the front,
  // minimise it to the dock in the status bar. Each tool has one window,
  // opened for one tab's server (data-tab; the run tool for none).
  const TOOL_WINS = {
    'health-dialog': 'Tổng quan', 'svc-dialog': 'Service & log', 'net-dialog': 'Cấu hình mạng',
    'nc-dialog': 'Kiểm tra mạng', 'run-dialog': 'Chạy lệnh', 'disk-dialog': 'Ổ đĩa & LVM',
    'time-dialog': 'Tên máy & giờ', 'tun-dialog': 'SSH tunnel', 'fw-dialog': 'Tường lửa',
    'users-dialog': 'User & SSH key',
  };
  // Tools whose cancel handler asks about unsaved work itself: switching
  // them to another server is confirmed here instead.
  const WIN_ASKS = new Set(['net-dialog', 'run-dialog']);
  // Dialogs a tool shows over its window: they go with it when it pops out.
  const WIN_SUBS = {
    'net-dialog': ['net-review'], 'disk-dialog': ['disk-grow'], 'fw-dialog': ['fw-review'],
    'users-dialog': ['users-create', 'users-pw', 'users-del'],
  };
  // Shared elements shown in whichever window the user is in (bringHere).
  const POP_SHARED = ['toast', 'confirm-dialog', 'input-dialog'];
  const WIN = { z: 20, placed: 0 };
  const popped = (d) => POP.has(d.id);
  const isToolWin = (d) => Object.prototype.hasOwnProperty.call(TOOL_WINS, d.id);
  const openWins = () => Object.keys(TOOL_WINS).map($).filter((d) => d.open);
  const modalOpen = () => !!document.querySelector('dialog:modal');

  // showToolWin shows tool window d (in place of showModal), for the
  // active tab, and brings it to the front.
  function showToolWin(d) {
    d.dataset.tab = d.id === 'run-dialog' ? '' : (S.active || '');
    if (!d.open) {
      d.show();
      placeWin(d);
    }
    raiseWin(d);
  }

  // placeWin puts a window where it was last time, or else in the middle,
  // a little lower and to the right of the previous one; always on screen.
  function placeWin(d) {
    const r = d.getBoundingClientRect();
    let x = Number(d.dataset.x);
    let y = Number(d.dataset.y);
    if (!d.dataset.x) {
      const step = (WIN.placed++ % 6) * 28;
      x = Math.max(8, (innerWidth - r.width) / 2) + step;
      y = Math.max(8, (innerHeight - r.height) / 2) + step;
    }
    // Wholly inside the app where it fits: sticking out pops it out (offFrame).
    x = clamp(x, 0, Math.max(0, innerWidth - d.offsetWidth));
    y = clamp(y, 0, Math.max(0, innerHeight - d.offsetHeight));
    moveWin(d, x, y);
  }

  function moveWin(d, x, y) {
    const r = d.getBoundingClientRect();
    x = clamp(x, 120 - r.width, innerWidth - 120);
    y = clamp(y, 0, innerHeight - 48);
    d.style.left = x + 'px';
    d.style.top = y + 'px';
    d.dataset.x = String(x);
    d.dataset.y = String(y);
  }

  function raiseWin(d) {
    d.classList.remove('min');
    const p = POP.get(d.id);
    if (p) p.w.focus();
    else if (d.style.zIndex !== String(WIN.z)) d.style.zIndex = String(++WIN.z);
    renderDock();
  }

  const topWin = () => openWins().filter((d) => !d.classList.contains('min') && !popped(d))
    .sort((a, b) => Number(b.style.zIndex) - Number(a.style.zIndex))[0];

  function minimiseWin(d) {
    d.classList.add('min');
    if (d.contains(document.activeElement)) {
      const tab = S.tabs.get(S.active);
      if (tab) tab.term.focus();
    }
    renderDock();
  }

  // closeWin closes a tool window the way Esc would: its cancel handler
  // may keep it open (work in progress) or ask first.
  function closeWin(d) {
    const ev = new Event('cancel', { cancelable: true });
    d.dispatchEvent(ev);
    if (!ev.defaultPrevented) d.close('close');
  }

  function renderDock() {
    const wins = openWins();
    const top = topWin();
    $('tool-dock').replaceChildren(...wins.map((d) => {
      const tab = d.dataset.tab ? S.tabs.get(d.dataset.tab) : null;
      const min = d.classList.contains('min');
      const out = popped(d);
      return h('button', {
        class: 'dock-item' + (min ? ' min' : '') + (out ? ' out' : '') + (d === top ? ' top' : ''), type: 'button', 'data-win': d.id,
        title: (out ? 'Chuyển tới ' : min ? 'Mở lại ' : 'Thu nhỏ ') + TOOL_WINS[d.id] + (tab ? ' (' + tab.state.target + ')' : '')
          + (out ? ' — cửa sổ riêng' : ''),
        onclick: () => (!out && d === topWin() ? minimiseWin(d) : raiseWin(d)),
      }, h('span', { text: TOOL_WINS[d.id] }), tab ? h('span', { class: 'dock-tab', text: tab.state.title || tab.state.target }) : null);
    }));
  }

  // openTool runs a tool's open function, unless its window is already
  // open for this tab (then it comes to the front) or for another tab
  // (then, once confirmed, it moves to this one). With again, an open
  // window of this tab is opened afresh (to show something else).
  async function openTool(id, open, again) {
    const d = $(id);
    if (d.open) {
      const want = id === 'run-dialog' ? '' : (S.active || '');
      if (d.dataset.tab === want && again) {
        raiseWin(d);
        await open();
        return;
      }
      if (d.dataset.tab === want) {
        raiseWin(d);
        return;
      }
      const from = S.tabs.get(d.dataset.tab);
      const to = S.tabs.get(want);
      if (!isConnected(to)) return;
      raiseWin(d);
      const ok = await confirmDialog(TOOL_WINS[id] + ' đang mở',
        `Cửa sổ ${TOOL_WINS[id]} đang mở cho ${from ? from.state.target : 'một server khác'}. Chuyển nó sang ${to.state.target}? Việc đang làm dở trong cửa sổ đó sẽ bị bỏ.`,
        'Chuyển');
      if (!ok || !d.open) {
        if (!ok) return;
      } else if (WIN_ASKS.has(id)) {
        d.close('close');
      } else {
        closeWin(d);
        if (d.open) {
          toast(TOOL_WINS[id] + ' đang chạy dở, chưa chuyển được.', true);
          return;
        }
      }
      await sleep(0); // its close handlers (closed()) run first
      if (S.active !== want) return;
    }
    await open();
  }

  // closeTabWins closes the tool windows of a tab that is going away.
  function closeTabWins(id) {
    for (const d of openWins()) if (d.dataset.tab === id) d.close('close');
  }

  // offFrame: moving tool window d to x, y makes it stick out of the
  // app's window, past an edge by more than a few pixels and further than
  // it does now (a window already out, as after the app got smaller, can
  // still be moved back in).
  function offFrame(d, x, y) {
    const w = d.offsetWidth;
    const h = d.offsetHeight;
    const x0 = Number(d.dataset.x);
    const y0 = Number(d.dataset.y);
    const out = (now, before) => now > POP_SLACK && now > before;
    return out(-x, -x0) || out(-y, -y0) || out(x + w - innerWidth, x0 + w - innerWidth) || out(y + h - innerHeight, y0 + h - innerHeight);
  }
  const POP_SLACK = 6;

  // popOut moves tool window d into a window of its own that can go
  // anywhere on the screen, outside the app's: where it is now, or with
  // at ({left, top} on the screen) there. It is a popup of this page
  // (about:blank, so same origin): the styles and icons are copied in and
  // the dialog itself moved there, its code still running on this page.
  function popOut(d, at, dragging) {
    if (!d.open || popped(d)) return false;
    const r = d.getBoundingClientRect();
    const tab = d.dataset.tab ? S.tabs.get(d.dataset.tab) : null;
    const bar = Math.max(0, outerHeight - innerHeight); // the app's title bar
    const left = at ? at.left : screenX + r.left;
    const top = at ? at.top : screenY + bar + r.top;
    const w = window.open('', 'lo-' + d.id, `popup,width=${Math.round(r.width)},height=${Math.round(r.height)},`
      + `left=${Math.round(left)},top=${Math.round(top)}`);
    if (!w) {
      toast('Không tách được cửa sổ ra ngoài. Thử nút "Tách ra" trên thanh tiêu đề của nó.', true);
      return false;
    }
    const doc = w.document;
    doc.open();
    doc.write('<!doctype html><html lang="vi"><head><meta charset="utf-8"><title></title></head><body class="pop-body"></body></html>');
    doc.close();
    for (const s of document.styleSheets) {
      let css = null;
      try {
        css = [...s.cssRules].map((x) => x.cssText).join('\n');
      } catch (_) { /* not readable from here (file:// pages) */ }
      if (css != null) doc.head.append(Object.assign(doc.createElement('style'), { textContent: css }));
      else if (s.href) doc.head.append(Object.assign(doc.createElement('link'), { rel: 'stylesheet', href: s.href }));
    }
    const sprite = document.querySelector('body > svg');
    if (sprite) doc.body.append(sprite.cloneNode(true));
    doc.title = TOOL_WINS[d.id] + (tab ? ' — ' + tab.state.target : '') + ' · LawOps';
    const subs = (WIN_SUBS[d.id] || []).map($);
    POP.set(d.id, { w, doc });
    d.classList.remove('min');
    d.classList.add('popped');
    doc.body.append(d, ...subs);
    doc.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape' || e.defaultPrevented || doc.querySelector('dialog:modal')) return;
      e.preventDefault();
      closeWin(d);
    });
    doc.addEventListener('contextmenu', (e) => {
      if (!e.target.closest || !e.target.closest('input, textarea')) e.preventDefault();
    });
    w.addEventListener('pagehide', () => popGone(d, w));
    // pagehide is not always sent when such a window closes; check too.
    const check = setInterval(() => {
      if (POP.get(d.id)?.w !== w) clearInterval(check);
      else if (w.closed) {
        clearInterval(check);
        popGone(d, w);
      }
    }, 500);
    renderDock();
    if (!dragging) w.focus(); // while dragging, once the button is let go
    return true;
  }

  // POP_GRAB: how far below the pointer the top of a window popped out by
  // dragging goes, so the pointer is on its title bar.
  const POP_GRAB = 16;

  // followPop moves a window just popped out by dragging with the pointer
  // until the button is let go. The pointer stays captured by this page
  // while the button is down, so its moves still come here.
  function followPop(d, dx) {
    const p = POP.get(d.id);
    if (!p) return;
    const move = (ev) => {
      if (!ev.buttons || p.w.closed) {
        end();
        return;
      }
      try {
        p.w.moveTo(Math.round(ev.screenX - dx), Math.round(ev.screenY - POP_GRAB));
      } catch (_) { /* not movable: it stays where it opened */ }
    };
    const end = () => {
      removeEventListener('pointermove', move, true);
      removeEventListener('pointerup', end, true);
      removeEventListener('pointercancel', end, true);
      if (!p.w.closed) p.w.focus();
    };
    addEventListener('pointermove', move, true);
    addEventListener('pointerup', end, true);
    addEventListener('pointercancel', end, true);
  }

  // popHome brings popped-out window d, its dialogs and any shared ones
  // shown there back into the app's window, still open. The caller
  // closes the popup (or it is closing already).
  function popHome(d) {
    const p = POP.get(d.id);
    if (!p) return null;
    POP.delete(d.id);
    for (const id of [...(WIN_SUBS[d.id] || []), ...POP_SHARED]) {
      const el = p.doc.getElementById(id);
      if (!el) continue;
      if (el.open) el.close();
      document.body.append(el);
    }
    d.classList.remove('popped');
    document.body.append(d);
    return p;
  }

  // dockBack puts a popped-out window back inside the app's window.
  function dockBack(d) {
    const p = popHome(d);
    if (!p) return;
    p.w.close();
    placeWin(d);
    raiseWin(d);
    window.focus();
  }

  // popGone: a popped-out window was closed from its own title bar. The
  // tool closes as with Esc, unless it is busy or asks first: then it
  // comes back into the app's window.
  function popGone(d, w) {
    const p = POP.get(d.id);
    if (!p || p.w !== w) return;
    popHome(d);
    if (!d.open) return;
    closeWin(d);
    if (!d.open) return;
    placeWin(d);
    raiseWin(d);
    if (!modalOpen()) toast(TOOL_WINS[d.id] + ' đang chạy dở nên đã quay về trong app.', true);
  }

  function bindToolWins() {
    for (const id of Object.keys(TOOL_WINS)) {
      const d = $(id);
      d.classList.add('tool-win');
      const head = d.querySelector('.dialog-head');
      const close = head.querySelector('button[value="close"]');
      const btn = (cls, label, ico, fn) => h('button', { class: 'btn btn-ghost btn-square ' + cls, type: 'button', title: label, 'aria-label': label, onclick: fn },
        icon(ico));
      head.insertBefore(btn('win-out', 'Tách ra cửa sổ riêng', 'i-popout', () => popOut(d)), close);
      head.insertBefore(btn('win-in', 'Đưa về trong app', 'i-popin', () => dockBack(d)), close);
      head.insertBefore(btn('win-min', 'Thu nhỏ', 'i-minimise', () => minimiseWin(d)), close);
      d.addEventListener('pointerdown', () => { if (!popped(d)) raiseWin(d); }, true);
      d.addEventListener('focusin', () => { if (!popped(d) && d.style.zIndex !== String(WIN.z)) raiseWin(d); });
      head.addEventListener('pointerdown', (e) => {
        if (e.button !== 0 || popped(d) || e.target.closest('button, input, select, textarea, a')) return;
        // From the position set, not the box drawn: the opening animation
        // may still scale the box.
        const dx = e.clientX - Number(d.dataset.x);
        const dy = e.clientY - Number(d.dataset.y);
        try { head.setPointerCapture(e.pointerId); } catch (_) { /* not a live pointer */ }
        d.classList.add('dragging');
        const end = () => {
          d.classList.remove('dragging');
          head.removeEventListener('pointermove', move);
          head.removeEventListener('pointerup', end);
          head.removeEventListener('pointercancel', end);
        };
        const move = (ev) => {
          const x = ev.clientX - dx;
          const y = ev.clientY - dy;
          if (!offFrame(d, x, y)) {
            moveWin(d, x, y);
            return;
          }
          // Dragged out of the app's window: it pops out at once, under the
          // pointer, and follows it until the button is let go.
          end();
          if (popOut(d, { left: ev.screenX - dx, top: ev.screenY - POP_GRAB }, true)) followPop(d, dx);
        };
        head.addEventListener('pointermove', move);
        head.addEventListener('pointerup', end);
        head.addEventListener('pointercancel', end);
        e.preventDefault();
      });
      new MutationObserver(() => {
        if (!d.open) {
          d.classList.remove('min');
          delete d.dataset.tab;
          const p = popHome(d); // closed while popped out: so is its window
          if (p) p.w.close();
        }
        renderDock();
      }).observe(d, { attributes: true, attributeFilter: ['open'] });
    }
    // Popped-out windows go with the app.
    addEventListener('pagehide', () => { for (const p of POP.values()) p.w.close(); });
    // Esc closes the tool window it was pressed in (not a terminal's key).
    document.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape' || e.defaultPrevented || modalOpen() || !(e.target instanceof Element)) return;
      const d = e.target.closest('dialog');
      if (!d || !isToolWin(d) || !d.open) return;
      e.preventDefault();
      closeWin(d);
    });
    addEventListener('resize', () => {
      for (const d of openWins()) if (!popped(d)) moveWin(d, Number(d.dataset.x), Number(d.dataset.y));
    });
  }

  // ----------------------------------------------------------- file browser
  // SFTP on the active tab's own connection (desktop/files.go). Each tab
  // keeps its folder and selection; transfers are listed for all tabs.
  const F = {
    open: pref('lb.files') === '1',
    xfers: new Map(), // id -> transfer, newest last
    retry: new Map(), // transfer id -> how to start it again (as root)
    lastDownload: pref('lb.downloadDir') || '',
    synced: '', // active tab and state the panel last showed
  };

  const isConnected = (t) => !!t && t.state.state === 'connected';
  const joinPath = (dir, name) => (dir === '/' ? '/' : dir + '/') + name;
  const parentPath = (p) => p.replace(/\/[^/]*\/?$/, '') || '/';

  function fstate(tab) {
    if (!tab.files) tab.files = { path: '', entries: [], sel: new Set(), anchor: -1, loaded: false, loading: false, error: '', root: false };
    return tab.files;
  }

  function fmtSize(n) {
    if (n < 1024) return n + ' B';
    const u = ['KB', 'MB', 'GB', 'TB'];
    let i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
    return (n < 10 ? n.toFixed(1) : Math.round(n)) + ' ' + u[i];
  }

  function fmtTime(ms) {
    const d = new Date(ms);
    const p = (x) => String(x).padStart(2, '0');
    const sameYear = d.getFullYear() === new Date().getFullYear();
    return `${p(d.getDate())}/${p(d.getMonth() + 1)}${sameYear ? '' : '/' + String(d.getFullYear()).slice(2)} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }

  // The file browser takes the sidebar's place (Server / File tabs at
  // its top), so it costs no extra column.
  function showFilesMode() {
    const on = F.open;
    const mode = on ? 'files' : TL.open ? 'tools' : 'servers';
    $('files').hidden = !on;
    $('tools').hidden = mode !== 'tools';
    $('side-servers').hidden = mode !== 'servers';
    $('app').classList.toggle('files-mode', on);
    for (const [id, active] of [['side-tab-servers', mode === 'servers'], ['side-tab-files', on], ['side-tab-tools', mode === 'tools']]) {
      $(id).classList.toggle('active', active);
      $(id).setAttribute('aria-selected', String(active));
    }
    $('files-toggle').classList.toggle('on', on);
    $('files-toggle').setAttribute('aria-pressed', String(on));
  }

  function toggleFiles(on = !F.open) {
    F.open = on;
    if (on) TL.open = false;
    pref('lb.files', on ? '1' : '0');
    if (on && $('app').classList.contains('sidebar-hidden')) toggleSidebar(false);
    showFilesMode();
    requestAnimationFrame(() => S.tabs.forEach(fitTab));
    F.synced = '';
    syncFiles();
    if (on && isConnected(S.tabs.get(S.active))) $('files-list').focus();
    else if (!on) {
      const t = S.tabs.get(S.active);
      if (t) t.term.focus();
    }
  }

  // syncFiles shows the active tab's folder, loading it the first time
  // (and again after a reconnect).
  function syncFiles() {
    const t = S.tabs.get(S.active);
    const key = t ? t.id + '|' + t.state.state : '';
    if (key === F.synced) return;
    F.synced = key;
    if (t && !isConnected(t) && t.files) t.files.loaded = false;
    renderFiles();
    if (F.open && isConnected(t)) {
      const f = fstate(t);
      if (!f.loaded && !f.loading) loadDir(t, f.path);
    }
  }

  // loadDir lists p. Refused for lack of permission, it offers root
  // unless asUser is set; then it falls back to the home folder.
  async function loadDir(tab, p, keepSel, asUser) {
    const f = fstate(tab);
    f.loading = true;
    renderFiles();
    try {
      const l = asUser
        ? await api().ListDir(tab.id, p).catch((e) => (denied(e) ? api().ListDir(tab.id, '') : Promise.reject(e)))
        : await asRoot(tab, () => api().ListDir(tab.id, p));
      f.root = !!l.root;
      const same = l.path === f.path;
      f.path = l.path;
      f.entries = l.entries || [];
      const names = new Set(f.entries.map((e) => e.name));
      f.sel = keepSel && same ? new Set([...f.sel].filter((n) => names.has(n))) : new Set();
      f.anchor = -1;
      f.error = '';
    } catch (e) {
      f.error = errText(e);
      if (!f.path) f.entries = [];
    }
    f.loaded = true;
    f.loading = false;
    if (tab === S.tabs.get(S.active)) renderFiles();
  }

  const denied = (e) => /không có quyền/i.test(errText(e));

  // elevate switches the tab's file browser to root through sudo; Go asks
  // for the sudo password only if sudo wants one.
  async function elevate(tab) {
    try {
      await api().FilesSudo(tab.id);
      fstate(tab).root = true;
      return true;
    } catch (e) {
      if (!/^đã huỷ$/i.test(errText(e))) toast(errText(e), true);
      return false;
    }
  }

  // asRoot runs fn; refused for lack of permission, it switches to root
  // (asking for the sudo password if needed) and runs fn again.
  async function asRoot(tab, fn) {
    try {
      return await fn();
    } catch (e) {
      if (!denied(e) || fstate(tab).root || !(await elevate(tab))) throw e;
      return fn();
    }
  }

  async function toggleRoot() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    const f = fstate(tab);
    if (f.root) {
      await api().FilesUser(tab.id).catch((e) => toast(errText(e), true));
      f.root = false;
    } else if (!(await elevate(tab))) return;
    await loadDir(tab, f.path, true, !f.root);
  }

  function renderFiles() {
    if (!F.open) return;
    const t = S.tabs.get(S.active);
    const ok = isConnected(t);
    const f = t ? fstate(t) : null;
    $('files-host').textContent = t ? t.state.target : '';
    $('files-dot').className = 'dot ' + (t ? t.state.state : '');
    const root = ok && f.root;
    $('files-root').classList.toggle('on', root);
    $('files-root').disabled = !ok;
    $('files-root').setAttribute('aria-pressed', String(root));
    $('files-root').title = root
      ? 'Đang dùng quyền root (sudo): file tạo mới thuộc root. Bấm để về user ' + t.state.target.split('@')[0]
      : 'Dùng quyền root (sudo) để xem và sửa mọi file';
    let text = '';
    if (!t) text = 'Mở một tab SSH để duyệt file trên server.';
    else if (!ok) text = 'Tab này chưa kết nối.';
    else if (f.error) text = f.error;
    else if (f.loading && !f.loaded) text = 'Đang tải…';
    else if (!f.entries.length) text = 'Thư mục trống. Kéo thả file từ máy vào đây để tải lên.';
    const msg = $('files-msg');
    msg.hidden = !text;
    msg.textContent = text;
    msg.classList.toggle('err', ok && !!f.error);
    if (document.activeElement !== $('files-path')) $('files-path').value = ok ? f.path : '';
    $('files-path').disabled = !ok;
    const show = ok && f.loaded;
    $('files-list').replaceChildren(...(show ? f.entries.map((e, i) => fileRow(t, f, e, i)) : []));
    const n = ok ? f.sel.size : 0;
    for (const b of $('files-tools').querySelectorAll('button')) {
      const a = b.dataset.act;
      b.disabled = !ok || ((a === 'download' || a === 'delete') && n === 0) || (a === 'rename' && n !== 1)
        || (a === 'up' && f.path === '/');
    }
  }

  function fileRow(tab, f, e, i) {
    const sel = f.sel.has(e.name);
    return h('div', {
      class: 'file-row' + (e.dir ? ' dir' : '') + (e.link ? ' link' : '') + (sel ? ' sel' : ''),
      role: 'option',
      'aria-selected': String(sel),
      title: `${e.name}\n${e.mode}${e.dir ? '' : ' · ' + fmtSize(e.size)}${e.link ? ' · liên kết' : ''}`,
      onclick: (ev) => selectFile(tab, i, ev),
      ondblclick: () => openEntry(tab, e),
      oncontextmenu: (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        if (!f.sel.has(e.name)) selectFile(tab, i, {});
        fileMenu(tab, ev.clientX, ev.clientY);
      },
    },
    h('span', { class: 'file-name' }, icon(e.dir ? 'i-dir' : 'i-file'), h('span', { text: e.name })),
    h('span', { text: e.dir ? '' : fmtSize(e.size) }),
    h('span', { text: e.mtime ? fmtTime(e.mtime) : '' }));
  }

  function selectFile(tab, i, ev) {
    const f = fstate(tab);
    const name = f.entries[i].name;
    if (ev.shiftKey && f.anchor >= 0) {
      const [a, b] = [Math.min(f.anchor, i), Math.max(f.anchor, i)];
      f.sel = new Set(f.entries.slice(a, b + 1).map((e) => e.name));
    } else if (ev.ctrlKey) {
      if (f.sel.has(name)) f.sel.delete(name);
      else f.sel.add(name);
      f.anchor = i;
    } else {
      f.sel = new Set([name]);
      f.anchor = i;
    }
    renderFiles();
    $('files-list').focus();
    const row = $('files-list').children[i];
    if (row) row.scrollIntoView({ block: 'nearest' });
  }

  const selected = (tab) => {
    const f = fstate(tab);
    return f.entries.filter((e) => f.sel.has(e.name));
  };

  function openEntry(tab, e) {
    const f = fstate(tab);
    if (e.dir) loadDir(tab, joinPath(f.path, e.name));
    else downloadFiles(tab, [joinPath(f.path, e.name)]);
  }

  async function fileAction(act) {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    const f = fstate(tab);
    const sel = selected(tab);
    try {
      switch (act) {
        case 'up': if (f.path !== '/') await loadDir(tab, parentPath(f.path)); break;
        case 'home': await loadDir(tab, ''); break;
        case 'refresh': await loadDir(tab, f.path, true); break;
        case 'open': if (sel.length === 1) openEntry(tab, sel[0]); break;
        case 'mkdir': {
          const name = await inputDialog('Tạo thư mục', `Tên thư mục mới trong ${f.path}`, '', 'Tạo');
          if (!name) return;
          await asRoot(tab, () => api().MakeDir(tab.id, joinPath(f.path, name)));
          await afterChange(tab, name);
          break;
        }
        case 'touch': {
          const name = await inputDialog('Tạo file trống', `Tên file mới trong ${f.path}`, '', 'Tạo');
          if (!name) return;
          await asRoot(tab, () => api().NewFile(tab.id, joinPath(f.path, name)));
          await afterChange(tab, name);
          break;
        }
        case 'rename': {
          if (sel.length !== 1) return;
          const old = sel[0].name;
          const name = await inputDialog('Đổi tên', `Tên mới cho ${old}`, old, 'Đổi tên');
          if (!name || name === old) return;
          await asRoot(tab, () => api().RenameFile(tab.id, joinPath(f.path, old), name.startsWith('/') ? name : joinPath(f.path, name)));
          await afterChange(tab, name);
          break;
        }
        case 'delete': {
          if (!sel.length) return;
          const what = sel.length === 1 ? sel[0].name : `${sel.length} mục`;
          const dirs = sel.some((e) => e.dir && !e.link);
          const ok = await confirmDialog(`Xoá ${what}?`,
            `Xoá vĩnh viễn trên ${tab.state.target}: ${sel.map((e) => e.name).join(', ')}.`
            + (dirs ? ' Thư mục bị xoá cùng mọi thứ bên trong.' : '') + ' Không hoàn tác được.', 'Xoá', true);
          if (!ok) return;
          await asRoot(tab, () => api().DeleteFiles(tab.id, sel.map((e) => joinPath(f.path, e.name))));
          await loadDir(tab, f.path);
          break;
        }
        case 'upload': {
          const paths = await api().PickUploadFiles();
          if (paths && paths.length) await uploadPaths(tab, paths);
          break;
        }
        case 'upload-dir': {
          const p = await api().PickUploadFolder();
          if (p) await uploadPaths(tab, [p]);
          break;
        }
        case 'download': if (sel.length) await downloadFiles(tab, sel.map((e) => joinPath(f.path, e.name))); break;
        case 'copy-path': {
          const p = sel.length ? sel.map((e) => joinPath(f.path, e.name)).join('\n') : f.path;
          await rt().ClipboardSetText(p);
          toast('Đã copy đường dẫn');
          break;
        }
        case 'cd': {
          // Takes the terminal there too: the shell does not follow SFTP.
          const p = sel.length === 1 && sel[0].dir ? joinPath(f.path, sel[0].name) : f.path;
          sendInput(tab, ` cd '${p.replace(/'/g, `'\\''`)}'\r`, false);
          tab.term.focus();
          break;
        }
        default:
      }
    } catch (e) {
      toast(errText(e), true);
    }
  }

  // afterChange reloads the folder and selects the item just made.
  async function afterChange(tab, name) {
    const f = fstate(tab);
    await loadDir(tab, f.path);
    const i = f.entries.findIndex((e) => e.name === name);
    if (i >= 0 && tab === S.tabs.get(S.active)) selectFile(tab, i, {});
  }

  function fileMenu(tab, x, y) {
    const sel = selected(tab);
    const items = [];
    if (sel.length === 1) items.push({ label: sel[0].dir ? 'Mở thư mục' : 'Tải về máy…', run: () => fileAction('open') });
    if (sel.length > 1 || (sel.length === 1 && sel[0].dir)) items.push({ label: 'Tải về máy…', run: () => fileAction('download') });
    if (sel.length === 1) items.push({ label: 'Đổi tên… (F2)', run: () => fileAction('rename') });
    items.push({ label: sel.length ? 'Copy đường dẫn' : 'Copy đường dẫn thư mục', run: () => fileAction('copy-path') });
    items.push({ label: 'Mở thư mục này trong terminal', run: () => fileAction('cd') });
    items.push('-');
    items.push({ label: 'Tải file lên đây…', run: () => fileAction('upload') });
    items.push({ label: 'Tải cả thư mục lên đây…', run: () => fileAction('upload-dir') });
    items.push({ label: 'Tạo thư mục…', run: () => fileAction('mkdir') });
    items.push({ label: 'Tạo file trống…', run: () => fileAction('touch') });
    items.push({ label: 'Làm mới (F5)', run: () => fileAction('refresh') });
    if (sel.length) items.push('-', { label: `Xoá${sel.length > 1 ? ` ${sel.length} mục` : ''}… (Delete)`, danger: true, run: () => fileAction('delete') });
    showMenu(x, y, items);
  }

  function filesKey(e) {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab) || e.altKey || e.metaKey) return;
    const f = fstate(tab);
    const n = f.entries.length;
    const cur = f.anchor >= 0 ? f.anchor : -1;
    let act = '';
    if (e.ctrlKey && !e.shiftKey && e.key.toLowerCase() === 'a') {
      f.sel = new Set(f.entries.map((x) => x.name));
      renderFiles();
    } else if (e.ctrlKey) return;
    else if (e.key === 'ArrowDown' && n) selectFile(tab, Math.min(cur + 1, n - 1), { shiftKey: e.shiftKey });
    else if (e.key === 'ArrowUp' && n) selectFile(tab, Math.max(cur - 1, 0), { shiftKey: e.shiftKey });
    else if (e.key === 'Home' && n) selectFile(tab, 0, {});
    else if (e.key === 'End' && n) selectFile(tab, n - 1, {});
    else if (e.key === 'Enter') act = 'open';
    else if (e.key === 'Backspace') act = 'up';
    else if (e.key === 'Delete') act = 'delete';
    else if (e.key === 'F2') act = 'rename';
    else if (e.key === 'F5') act = 'refresh';
    else return;
    e.preventDefault();
    e.stopPropagation();
    if (act) fileAction(act);
  }

  async function uploadPaths(tab, paths, dir = fstate(tab).path) {
    try {
      const have = (await api().UploadConflicts(tab.id, paths, dir)) || [];
      if (have.length && !(await confirmDialog('Ghi đè trên server?',
        `${dir} đã có: ${have.join(', ')}. Tải lên sẽ ghi đè các file trùng tên.`, 'Ghi đè', true))) return;
      const x = await api().Upload(tab.id, paths, dir);
      F.retry.set(x.id, { tab, run: () => uploadPaths(tab, paths, dir) });
      onTransfer(x);
      retryAsRoot(F.xfers.get(x.id));
    } catch (e) {
      toast(errText(e), true);
    }
  }

  async function downloadFiles(tab, paths) {
    try {
      const dir = await api().PickDownloadDir(F.lastDownload);
      if (!dir) return;
      F.lastDownload = dir;
      pref('lb.downloadDir', dir);
      const x = await api().Download(tab.id, paths, dir);
      F.retry.set(x.id, { tab, run: () => startDownload(tab, paths, dir) });
      onTransfer(x);
      retryAsRoot(F.xfers.get(x.id));
    } catch (e) {
      toast(errText(e), true);
    }
  }

  async function startDownload(tab, paths, dir) {
    try {
      const x = await api().Download(tab.id, paths, dir);
      onTransfer(x);
    } catch (e) {
      toast(errText(e), true);
    }
  }

  // retryAsRoot starts a transfer refused for lack of permission again,
  // as root, once the person gives the sudo password. The failure can be
  // reported before the call that started it returns, so both call this.
  async function retryAsRoot(x) {
    const r = x && F.retry.get(x.id);
    if (!r || x.state === 'running') return;
    F.retry.delete(x.id);
    if (x.state !== 'failed' || !/không có quyền/i.test(x.message || '')) return;
    if (!S.tabs.has(r.tab.id) || fstate(r.tab).root || !(await elevate(r.tab))) return;
    F.xfers.delete(x.id);
    renderXfers();
    if (r.tab === S.tabs.get(S.active)) loadDir(r.tab, fstate(r.tab).path, true);
    r.run();
  }

  function onTransfer(x) {
    const old = F.xfers.get(x.id);
    // The call's own result can arrive after the first events.
    if (old && (old.state !== 'running' || old.done > x.done)) return;
    const now = Date.now();
    F.xfers.set(x.id, { ...x, t0: old ? old.t0 : now, t: now });
    if (x.state !== 'running') retryAsRoot(F.xfers.get(x.id));
    if (x.state === 'done' && x.kind === 'upload') {
      const tab = S.tabs.get(x.tab_id);
      if (tab && tab.files && tab.files.path === x.dest && isConnected(tab)) loadDir(tab, x.dest, true);
    }
    if (x.state !== 'running' && !F.open && x.state !== 'cancelled') {
      toast(x.state === 'done' ? `${x.kind === 'upload' ? 'Đã tải lên' : 'Đã tải về'}: ${x.name}` : `Lỗi: ${x.message}`, x.state === 'failed');
    }
    renderXfers();
  }

  function renderXfers() {
    const rows = [...F.xfers.values()].reverse().map((x) => {
      const pct = x.total ? Math.min(100, (x.done / x.total) * 100) : (x.state === 'done' ? 100 : 0);
      let info;
      if (x.state === 'running') {
        const secs = (x.t - x.t0) / 1000;
        const speed = secs > 0.5 ? ` · ${fmtSize(x.done / secs)}/s` : '';
        info = `${fmtSize(x.done)} / ${x.total ? fmtSize(x.total) : '…'}${speed}`;
      } else if (x.state === 'done') {
        info = `Xong · ${x.files} file · ${fmtSize(x.total)} → ${x.dest}`;
      } else {
        info = x.message || x.state;
      }
      const btns = [];
      if (x.state === 'running') {
        btns.push(h('button', { class: 'btn btn-ghost xfer-btn', type: 'button', text: 'Huỷ', onclick: () => api().CancelTransfer(x.id) }));
      } else {
        if (x.state === 'done' && x.kind === 'download') {
          btns.push(h('button', {
            class: 'btn btn-ghost xfer-btn', type: 'button', text: 'Mở thư mục',
            onclick: () => api().OpenLocalFolder(x.dest).catch((e) => toast(errText(e), true)),
          }));
        }
        btns.push(h('button', {
          class: 'btn btn-ghost btn-square btn-xs', type: 'button', title: 'Bỏ khỏi danh sách', 'aria-label': 'Bỏ khỏi danh sách',
          onclick: () => { F.xfers.delete(x.id); renderXfers(); },
        }, icon('i-x')));
      }
      return h('div', { class: 'xfer ' + x.state, title: `${x.name} → ${x.dest}` },
        h('div', { class: 'xfer-top' }, icon(x.kind === 'upload' ? 'i-upload' : 'i-download'), h('span', { class: 'xfer-name', text: x.name }), ...btns),
        h('div', { class: 'xfer-bar' }, h('i', { style: `width:${pct.toFixed(1)}%` })),
        h('div', { class: 'xfer-info', text: info }));
    });
    $('xfers').replaceChildren(...rows);
  }

  function inputDialog(title, label, value, okLabel) {
    const d = $('input-dialog');
    $('input-title').textContent = title;
    $('input-label').textContent = label;
    $('input-ok').textContent = okLabel || 'OK';
    const inp = $('input-value');
    inp.value = value || '';
    d.returnValue = 'cancel';
    bringHere(d);
    d.showModal();
    inp.focus();
    // Select the name without its extension, as Explorer does.
    const dot = inp.value.lastIndexOf('.');
    inp.setSelectionRange(0, dot > 0 ? dot : inp.value.length);
    return closed(d).then((rv) => {
      bringHome(d);
      const v = inp.value.trim();
      return rv === 'ok' && v ? v : '';
    });
  }

  function bindFiles() {
    $('files-toggle').addEventListener('click', () => toggleFiles());
    $('files-close').addEventListener('click', () => toggleFiles(false));
    $('files-root').addEventListener('click', toggleRoot);
    $('files-tools').addEventListener('click', (e) => {
      const b = e.target.closest('button[data-act]');
      if (b && !b.disabled) fileAction(b.dataset.act);
    });
    $('files-path-form').addEventListener('submit', (e) => {
      e.preventDefault();
      const tab = S.tabs.get(S.active);
      const p = $('files-path').value.trim();
      if (isConnected(tab) && p) loadDir(tab, p).then(() => $('files-list').focus());
    });
    $('files-path').addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        const tab = S.tabs.get(S.active);
        $('files-path').value = tab && tab.files ? tab.files.path : '';
        $('files-list').focus();
      }
    });
    $('files-list').addEventListener('keydown', filesKey);
    $('files-list').addEventListener('contextmenu', (e) => {
      e.preventDefault();
      const tab = S.tabs.get(S.active);
      if (!isConnected(tab)) return;
      fstate(tab).sel = new Set();
      renderFiles();
      fileMenu(tab, e.clientX, e.clientY);
    });
    $('files-list').addEventListener('click', (e) => {
      if (e.target !== $('files-list')) return;
      const tab = S.tabs.get(S.active);
      if (tab && tab.files) { tab.files.sel = new Set(); renderFiles(); }
    });
    $('input-form').addEventListener('submit', (e) => {
      // Names only: no slashes but for a rename's target path.
      const v = $('input-value').value.trim();
      if (e.submitter && e.submitter.value === 'ok' && (v === '.' || v === '..')) {
        e.preventDefault();
        toast('Tên không hợp lệ', true);
      }
    });
    if (rt().OnFileDrop) {
      rt().OnFileDrop((_x, _y, paths) => {
        const tab = S.tabs.get(S.active);
        if (!F.open || !isConnected(tab)) {
          toast('Mở bảng duyệt file của một tab đã kết nối rồi thả file vào đó', true);
          return;
        }
        uploadPaths(tab, paths);
      }, true);
    }
    rt().EventsOn('files:transfer', onTransfer);
    $('side-tab-servers').addEventListener('click', () => {
      TL.open = false;
      toggleFiles(false);
    });
    $('side-tab-files').addEventListener('click', () => toggleFiles(true));
    showFilesMode();
  }

  // ------------------------------------------------------------------ tools
  // Tools work on the active tab's server. The network tool runs on a
  // root shell Go keeps open while its dialog is (desktop/net.go): Go
  // reads the configuration, works out the change and applies it; here
  // the person edits a copy of it (the draft).
  const TL = { open: false };

  function toggleTools(on = !TL.open) {
    TL.open = on;
    if (on && F.open) {
      F.open = false;
      pref('lb.files', '0');
    }
    if (on && $('app').classList.contains('sidebar-hidden')) toggleSidebar(false);
    showFilesMode();
    requestAnimationFrame(() => S.tabs.forEach(fitTab));
    renderTools();
  }

  function renderTools() {
    if (!TL.open) return;
    const t = S.tabs.get(S.active);
    const ok = isConnected(t);
    $('tools-host').textContent = t ? t.state.target : '';
    $('tools-dot').className = 'dot ' + (t ? t.state.state : '');
    $('tool-net').disabled = !ok;
    $('tool-health').disabled = !ok;
    $('tool-svc').disabled = !ok;
    $('tool-run').disabled = !connectedTabs().length;
    $('tool-nc').disabled = !ok;
    $('tool-disk').disabled = !ok;
    $('tool-time').disabled = !ok;
    $('tool-tun').disabled = !ok;
    $('tool-fw').disabled = !ok;
    $('tool-users').disabled = !ok;
    $('tools-msg').hidden = ok;
    $('tools-msg').textContent = t ? 'Tab này chưa kết nối.' : 'Mở một tab SSH để dùng công cụ.';
  }

  const N = { tab: null, info: null, draft: [], sel: '', busy: false, showAll: false, named: new Set(), statusErr: false, phantom: new Map(), editing: null };

  const KIND_TEXT = { ethernet: 'Ethernet', bond: 'Bond', vlan: 'VLAN', bridge: 'Bridge', wifi: 'Wi-Fi', loopback: 'Loopback', other: 'Khác' };
  const BOND_MODES = [['active-backup', 'active-backup (dự phòng)'], ['802.3ad', '802.3ad (LACP)'], ['balance-rr', 'balance-rr'],
    ['balance-xor', 'balance-xor'], ['broadcast', 'broadcast'], ['balance-tlb', 'balance-tlb'], ['balance-alb', 'balance-alb']];
  const BOND_HASHES = [['', 'Mặc định (layer2)'], ['layer2', 'layer2'], ['layer2+3', 'layer2+3'], ['layer3+4', 'layer3+4'], ['encap2+3', 'encap2+3'], ['encap3+4', 'encap3+4']];
  const BOND_HELP = {
    'active-backup': 'Một card chạy, card còn lại chờ thay khi card đó mất tín hiệu. Không cần cấu hình gì trên switch.',
    '802.3ad': 'Gộp băng thông các card theo chuẩn LACP. Cổng switch phải được cấu hình LACP (port-channel) tương ứng.',
    'balance-rr': 'Gửi lần lượt qua từng card. Cổng switch phải gộp tĩnh (static EtherChannel); gói có thể đến sai thứ tự.',
    'balance-xor': 'Chọn card theo hash địa chỉ. Cổng switch phải gộp tĩnh (static EtherChannel).',
    broadcast: 'Gửi mọi gói ra tất cả các card. Chỉ dùng cho trường hợp đặc biệt.',
    'balance-tlb': 'Chia tải chiều gửi theo tải từng card; nhận qua một card. Không cần cấu hình switch.',
    'balance-alb': 'Như balance-tlb, chia cả chiều nhận (bằng ARP). Không cần cấu hình switch.',
  };
  // Bond settings only some modes use, as on the Go side (netcfg.bondOnly):
  // a mode change clears the others.
  const BOND_ONLY = {
    bond_lacp: ['802.3ad'], bond_min_links: ['802.3ad'],
    bond_hash: ['balance-xor', '802.3ad', 'balance-tlb'],
    bond_primary: ['active-backup', 'balance-tlb', 'balance-alb'],
    bond_fail_over_mac: ['active-backup'],
  };
  const bondUses = (f, k) => BOND_ONLY[k].includes(f.bond_mode);
  const NET_FIELDS = { name: '', kind: '', dhcp4: false, dhcp6: false, addrs: [], gateway4: '', gateway6: '', dns: [], search: [], mtu: 0, routes: [],
    members: [], bond_mode: '', bond_miimon: 0, bond_lacp: '', bond_hash: '', bond_primary: '',
    bond_updelay: 0, bond_downdelay: 0, bond_min_links: 0, bond_fail_over_mac: '', vlan_link: '', vlan_id: 0, stp: false, down: false };

  const clone = (x) => JSON.parse(JSON.stringify(x));
  const blankIface = (name, kind) => ({ ...clone(NET_FIELDS), name, kind });
  const splitList = (s) => s.split(/[\s,;]+/).filter(Boolean);
  const isV6 = (a) => a.includes(':');

  // norm is an interface as Go takes it: the known fields, nothing else.
  function norm(f) {
    const o = {};
    for (const [k, v] of Object.entries(NET_FIELDS)) o[k] = f[k] == null ? clone(v) : clone(f[k]);
    return o;
  }

  const draftOf = (n) => N.draft.find((f) => f.name === n);
  const haveOf = (n) => N.info.ifaces.find((f) => f.name === n);
  const linkOf = (n) => N.info.links.find((l) => l.name === n);
  const ownerOf = (n) => N.draft.find((f) => (f.members || []).includes(n));
  const sameIface = (a, b) => JSON.stringify(norm(a)) === JSON.stringify(norm(b));

  function dirtyNames() {
    if (!N.info) return [];
    const out = [];
    for (const f of N.draft) {
      const hv = haveOf(f.name);
      if (!hv || !sameIface(f, hv)) out.push(f.name);
    }
    for (const hv of N.info.ifaces) if (!draftOf(hv.name)) out.push(hv.name);
    return out;
  }

  async function openNet() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    Object.assign(N, { tab, info: null, draft: [], sel: '', busy: false, named: new Set(), phantom: new Map(), editing: null });
    const d = $('net-dialog');
    netStatus('');
    renderNet();
    d.returnValue = '';
    showToolWin(d);
    $('net-list').focus();
    closed(d).then(() => {
      if (N.tab === tab) N.tab = null;
      api().NetClose(tab.id);
    });
    await loadNet();
  }

  async function loadNet() {
    const tab = N.tab;
    if (!tab) return;
    N.busy = true;
    netStatus('Đang đọc cấu hình mạng…');
    renderNet();
    try {
      const info = await api().NetOpen(tab.id);
      if (N.tab !== tab) return;
      netStatus('');
      setNetInfo(info);
    } catch (e) {
      if (N.tab !== tab) return;
      if (/^đã huỷ$/i.test(errText(e))) {
        $('net-dialog').close();
        return;
      }
      netStatus(errText(e), true);
    } finally {
      N.busy = false;
      if (N.tab === tab) renderNet();
    }
  }

  function setNetInfo(info) {
    // Go sends empty lists as null.
    info.ifaces = (info.ifaces || []).map((f) => ({ ...norm(f), kept: f.kept || [] }));
    info.links = (info.links || []).map((l) => ({ ...l, addrs: l.addrs || [] }));
    info.notes = info.notes || [];
    N.info = info;
    N.draft = clone(info.ifaces);
    N.named = new Set();
    N.phantom = new Map();
    const items = netItems();
    if (!items.some((x) => x.name === N.sel)) {
      const ssh = items.find((x) => x.name === info.ssh_iface);
      N.sel = (ssh || items[0] || { name: '' }).name;
    }
    renderNet();
  }

  function netStatus(text, err) {
    N.statusErr = !!(err && text);
    $('net-status').textContent = text;
    $('net-status').className = 'net-status' + (N.statusErr ? ' err' : '');
  }

  // netItems is what the list shows: configured interfaces, those to be
  // deleted, then cards the kernel has that nothing configures.
  function netItems() {
    if (!N.info) return [];
    const out = N.draft.map((f) => ({ name: f.name, kind: f.kind }));
    for (const hv of N.info.ifaces) if (!draftOf(hv.name)) out.push({ name: hv.name, kind: hv.kind });
    for (const l of N.info.links) {
      if (l.kind === 'loopback' || out.some((x) => x.name === l.name)) continue;
      if (l.kind === 'other' && !N.showAll) continue;
      out.push({ name: l.name, kind: l.kind });
    }
    return out;
  }

  function renderNet() {
    const info = N.info;
    $('net-sub').textContent = N.tab ? [N.tab.state.target, info && info.os, info && (info.backend_name || 'chỉ xem được')].filter(Boolean).join(' · ') : '';
    const notes = $('net-notes');
    notes.replaceChildren(...((info && info.notes) || []).map((t) => h('p', { text: t })));
    notes.hidden = !notes.childElementCount;
    renderNetList();
    renderNetEdit();
    renderNetFoot();
  }

  function renderNetFoot() {
    const dirty = dirtyNames().length;
    const can = !!(N.info && N.info.backend);
    $('net-apply').disabled = N.busy || !dirty || !can;
    $('net-reset').disabled = N.busy || !dirty;
    $('net-reload').disabled = N.busy || !N.tab;
    for (const b of $('net-dialog').querySelectorAll('[data-add]')) b.disabled = N.busy || !can;
    if (!N.statusErr && !N.busy) $('net-status').textContent = dirty ? `${dirty} card có thay đổi chưa áp dụng` : '';
  }

  function linkUp(l) {
    return l && (l.state === 'up' || (l.state === 'unknown' && l.carrier));
  }

  function renderNetList() {
    const list = $('net-list');
    list.replaceChildren();
    if (!N.info) return;
    for (const it of netItems()) {
      const l = linkOf(it.name);
      const f = draftOf(it.name);
      const hv = haveOf(it.name);
      const own = ownerOf(it.name);
      const tags = [];
      if (it.name === N.info.ssh_iface) tags.push(['ssh', 'SSH']);
      if (f && !hv) tags.push(['new', 'mới']);
      else if (hv && !f) tags.push(['', 'sẽ xoá']);
      else if (f && !sameIface(f, hv)) tags.push(['dirty', 'đã sửa']);
      if (own) tags.push(['', 'thuộc ' + own.name]);
      if (f && f.down) tags.push(['', 'tắt']);
      if (!f && !hv && !own && it.kind !== 'other') tags.push(['', 'chưa cấu hình']);
      if (hv && !l) tags.push(['', 'không thấy card']);
      const ips = l ? (l.addrs || []).join(', ') : '';
      list.append(h('button', {
        class: 'net-item' + (it.name === N.sel ? ' sel' : ''), type: 'button', role: 'option', 'data-name': it.name,
        onclick: () => { N.sel = it.name; renderNet(); },
      },
      h('span', { class: 'dot ' + (l ? (linkUp(l) ? 'up' : 'down') : '') }),
      h('span', { class: 'net-name', text: it.name }),
      h('span', { class: 'net-kind', text: KIND_TEXT[it.kind] || it.kind }),
      ips ? h('span', { class: 'net-ips', text: ips }) : null,
      tags.length ? h('span', { class: 'net-tags' }, tags.map(([c, t]) => h('span', { class: 'net-tag ' + c, text: t }))) : null));
    }
  }

  // Small builders for the editor.
  const netMsg = (text) => h('div', { class: 'net-msg', text });
  const field = (label, input, wide) => h('label', { class: 'field' + (wide ? ' wide' : '') }, h('span', { text: label }), input);
  function textInput(value, onInput, attrs) {
    const i = h('input', { class: 'input mono', spellcheck: 'false', ...attrs });
    i.value = value == null ? '' : String(value);
    i.addEventListener('input', () => { onInput(i.value); netTouched(); });
    return i;
  }
  function select(value, options, onChange, tag) {
    const s = h('select', { class: 'input', 'data-f': tag }, options.map(([v, t]) => h('option', { value: v, text: t })));
    s.value = value;
    s.addEventListener('change', () => { adoptEditing(); onChange(s.value); renderNet(); });
    return s;
  }

  // netTouched follows a typed edit without rebuilding the editor (focus
  // stays where it is).
  function netTouched() {
    adoptEditing();
    if (N.statusErr) netStatus('');
    renderNetList();
    renderNetFoot();
  }

  function renderNetEdit() {
    const box = $('net-edit');
    box.replaceChildren();
    N.editing = null;
    if (!N.info) return;
    const name = N.sel;
    if (!name) {
      box.append(h('p', { class: 'net-empty', text: 'Chọn một card ở bên trái.' }));
      return;
    }
    const l = linkOf(name);
    const f = draftOf(name);
    const hv = haveOf(name);
    const own = ownerOf(name);
    const kind = f ? f.kind : hv ? hv.kind : l ? l.kind : '';
    box.append(h('h3', null, h('span', { class: 'mono', text: name }), h('span', { class: 'net-tag', text: KIND_TEXT[kind] || kind })));
    if (l) {
      const bits = [];
      if (l.mac) bits.push('MAC ' + l.mac);
      bits.push(linkUp(l) ? 'đang chạy' : 'không có tín hiệu / tắt');
      if (l.speed) bits.push(l.speed >= 1000 ? l.speed / 1000 + ' Gb/s' : l.speed + ' Mb/s');
      bits.push('MTU ' + l.mtu);
      if (l.detail) bits.push(l.detail);
      if (l.master) bits.push('thuộc ' + l.master);
      if ((l.addrs || []).length) bits.push('IP hiện tại ' + l.addrs.join(', '));
      box.append(h('p', { class: 'net-info mono' }, bits.map((b) => h('span', { text: b }))));
    } else {
      box.append(h('p', { class: 'net-info', text: f && !hv ? 'Card mới: tạo khi áp dụng.' : 'Không thấy card này trên máy: cấu hình có thể dành cho một card đã đổi tên hoặc đã tháo.' }));
    }
    if (name === N.info.ssh_iface) box.append(netMsg(`Kết nối SSH đang đi qua card này (${N.info.ssh_addr}). Đổi sai IP hoặc gateway sẽ mất kết nối.`));
    if (!N.info.backend) {
      box.append(netMsg('Công cụ chưa sửa được cấu hình mạng trên server này: chỉ xem được (lý do ở ghi chú phía trên).'));
      return;
    }
    if (hv && !f) {
      box.append(netMsg('Card này sẽ bị xoá khi áp dụng.'),
        h('div', { class: 'net-del' }, h('button', { class: 'btn', type: 'button', onclick: () => { N.draft.push(clone(hv)); renderNet(); } }, 'Giữ lại')));
      return;
    }
    if (own) {
      box.append(netMsg(`Card này là thành viên của ${own.name}: IP, gateway, DNS đặt trên ${own.name}.`),
        h('div', { class: 'net-del' }, h('button', { class: 'btn', type: 'button', onclick: () => {
          own.members = own.members.filter((m) => m !== name);
          if (own.bond_primary === name) own.bond_primary = '';
          renderNet();
        } }, 'Bỏ khỏi ' + own.name)));
      return;
    }
    if (l && kind === 'ethernet' && !l.carrier) {
      box.append(netMsg('Card không có tín hiệu (chưa cắm dây hoặc đầu bên kia tắt): vẫn cấu hình được, có hiệu lực khi có tín hiệu.'));
    }
    let cur = f;
    if (!cur) {
      if (kind === 'other' || kind === 'wifi' || !l) {
        box.append(netMsg(kind === 'wifi' ? 'Card Wi-Fi: công cụ chưa cấu hình Wi-Fi.' : 'Card ảo do phần mềm khác tạo (docker, VM…): công cụ không cấu hình loại này.'));
        return;
      }
      box.append(netMsg('Card này chưa có trong cấu hình đã lưu; dưới đây là cấu hình nó đang chạy. Sửa gì thì card được thêm vào cấu hình khi áp dụng.'));
      cur = phantomOf(name);
    }
    N.editing = cur;
    editIface(box, cur, hv);
  }

  // phantomOf is where a card the saved configuration does not cover
  // starts from: how it runs now. It joins the draft on its first edit
  // (adoptEditing), so looking at it changes nothing.
  function phantomOf(name) {
    if (N.phantom.has(name)) return N.phantom.get(name);
    const l = linkOf(name);
    const f = blankIface(name, l.kind);
    const addrs = l.addrs || [];
    if (l.dhcp4) f.dhcp4 = true;
    else f.addrs.push(...addrs.filter((a) => !isV6(a)));
    if (l.dhcp6) f.dhcp6 = true;
    else f.addrs.push(...addrs.filter(isV6));
    if (l.kind === 'bond' || l.kind === 'bridge') f.members = N.info.links.filter((x) => x.master === name).map((x) => x.name);
    if (l.kind === 'bond') Object.assign(f, { bond_mode: BOND_MODES.some(([m]) => m === l.detail) ? l.detail : 'active-backup', bond_miimon: 100 });
    if (l.kind === 'vlan') Object.assign(f, { vlan_link: l.vlan_link || '', vlan_id: l.vlan_id || 0 });
    N.phantom.set(name, f);
    return f;
  }

  function adoptEditing() {
    const f = N.editing;
    if (f && !N.draft.includes(f) && N.phantom.get(f.name) === f) N.draft.push(f);
  }

  function editIface(box, f, hv) {
    const grid = (...kids) => h('div', { class: 'net-grid' }, ...kids);
    const top = [];
    if (!hv && !linkOf(f.name)) {
      top.push(field('Tên card', textInput(f.name, (v) => {
        const nv = v.trim();
        if (!nv || draftOf(nv) || linkOf(nv)) return;
        for (const o of N.draft) {
          o.members = (o.members || []).map((m) => (m === f.name ? nv : m));
          if (o.vlan_link === f.name) o.vlan_link = nv;
        }
        f.name = nv;
        N.sel = nv;
        N.named.add(nv);
      }, { maxlength: 15 })));
    }
    top.push(field('Trạng thái card', select(f.down ? 'down' : 'up', [['up', 'Bật (tự lên khi khởi động)'], ['down', 'Tắt (shutdown)']], (v) => { f.down = v === 'down'; }, 'state')));
    box.append(grid(...top));
    if (f.down) {
      box.append(f.name === N.info.ssh_iface
        ? h('div', { class: 'net-warn' }, h('p', { text: `Card này đang giữ kết nối SSH (${N.info.ssh_addr}): tắt nó thì mất kết nối ngay và chỉ bật lại được từ console của máy.` }))
        : netMsg('Card sẽ bị tắt khi áp dụng và không tự bật khi khởi động lại. Cấu hình bên dưới vẫn được giữ để bật lại sau.'));
    }

    if (f.kind === 'bond' || f.kind === 'bridge') {
      box.append(h('h4', { text: f.kind === 'bond' ? 'Bond' : 'Bridge' }));
      const can = f.kind === 'bond' ? ['ethernet'] : ['ethernet', 'bond', 'vlan'];
      const names = [...new Set([...N.draft.map((x) => x.name), ...N.info.links.map((x) => x.name)])]
        .filter((n) => n !== f.name && can.includes((draftOf(n) || linkOf(n) || {}).kind));
      const checks = h('div', { class: 'net-check' });
      for (const n of names) {
        const other = N.draft.find((o) => o !== f && (o.members || []).includes(n));
        const cb = h('input', { type: 'checkbox', 'data-member': n, checked: (f.members || []).includes(n), disabled: !!other });
        cb.addEventListener('change', () => toggleMember(f, n, cb.checked));
        checks.append(h('label', { class: other ? 'busy' : '', title: other ? 'Đang thuộc ' + other.name : '' }, cb, n + (n === N.info.ssh_iface ? ' (SSH)' : '')));
      }
      if (!names.length) checks.append(h('span', { class: 'muted', text: 'Không có card nào dùng được.' }));
      box.append(field('Card thành viên', checks, true));
      if (f.kind === 'bond') {
        const num = (k, label, attrs) => field(label, textInput(f[k] || '', (v) => { f[k] = parseInt(v, 10) || 0; }, { type: 'number', min: 0, 'data-f': k, ...attrs }));
        const kids = [field('Chế độ', select(f.bond_mode, BOND_MODES, (v) => {
          f.bond_mode = v;
          // What the new mode does not use goes, so it is not saved.
          for (const k of Object.keys(BOND_ONLY)) if (!bondUses(f, k)) f[k] = NET_FIELDS[k];
        }, 'bond_mode')),
        num('bond_miimon', 'MII monitor (ms)', { placeholder: '100' }),
        num('bond_updelay', 'Up delay (ms)', { placeholder: '0', step: f.bond_miimon || 100 }),
        num('bond_downdelay', 'Down delay (ms)', { placeholder: '0', step: f.bond_miimon || 100 })];
        if (bondUses(f, 'bond_lacp')) kids.push(field('LACP rate', select(f.bond_lacp, [['', 'Mặc định (slow)'], ['slow', 'slow (30 giây)'], ['fast', 'fast (1 giây)']], (v) => { f.bond_lacp = v; }, 'bond_lacp')));
        if (bondUses(f, 'bond_min_links')) kids.push(num('bond_min_links', 'Min links', { placeholder: '0', max: (f.members || []).length }));
        if (bondUses(f, 'bond_hash')) kids.push(field('Hash policy', select(f.bond_hash, BOND_HASHES, (v) => { f.bond_hash = v; }, 'bond_hash')));
        if (bondUses(f, 'bond_primary')) kids.push(field('Card chính', select(f.bond_primary, [['', 'Không chọn'], ...(f.members || []).map((m) => [m, m])], (v) => { f.bond_primary = v; }, 'bond_primary')));
        if (bondUses(f, 'bond_fail_over_mac')) {
          kids.push(field('Fail over MAC', select(f.bond_fail_over_mac, [['', 'Mặc định (none)'], ['active', 'active (VM, Hyper-V…)'], ['follow', 'follow']], (v) => { f.bond_fail_over_mac = v; }, 'bond_fail_over_mac')));
        }
        box.append(grid(...kids));
        if (BOND_HELP[f.bond_mode]) box.append(h('p', { class: 'net-hint', text: BOND_HELP[f.bond_mode] }));
      } else {
        const stp = h('input', { type: 'checkbox', checked: !!f.stp });
        stp.addEventListener('change', () => { f.stp = stp.checked; netTouched(); });
        box.append(h('div', { class: 'net-check' }, h('label', null, stp, 'Bật STP (spanning tree)')));
      }
    }
    if (f.kind === 'vlan') {
      box.append(h('h4', { text: 'VLAN' }));
      box.append(grid(
        field('Card gốc', select(f.vlan_link, vlanLinks(f).map((n) => [n, n]), (v) => { f.vlan_link = v; autoVlanName(f); })),
        field('VLAN ID', textInput(f.vlan_id || '', (v) => {
          f.vlan_id = parseInt(v, 10) || 0;
          if (autoVlanName(f)) renderNetList();
        }, { type: 'number', min: 1, max: 4094 }))));
    }

    const v4 = f.addrs.filter((a) => !isV6(a));
    const v6 = f.addrs.filter(isV6);
    f._m4 = f._m4 || (f.dhcp4 ? 'dhcp' : v4.length || f.gateway4 ? 'static' : 'off');
    f._m6 = f._m6 || (v6.length || f.gateway6 ? 'static' : f.dhcp6 ? 'auto' : 'off');
    box.append(h('h4', { text: 'IPv4' }));
    const k4 = [field('Cách lấy IP', select(f._m4, [['dhcp', 'DHCP (tự động)'], ['static', 'IP tĩnh'], ['off', 'Không dùng IPv4']], (v) => {
      f._m4 = v;
      f.dhcp4 = v === 'dhcp';
      if (v !== 'static') {
        f.addrs = f.addrs.filter(isV6);
        f.gateway4 = '';
      }
    }, 'm4'))];
    if (f._m4 === 'static') {
      k4.push(field('Gateway', textInput(f.gateway4, (v) => { f.gateway4 = v.trim(); }, { placeholder: 'vd: 192.168.1.1', 'data-f': 'gateway4' })));
      k4.push(field('Địa chỉ (mỗi dòng một IP/prefix)', addrBox(v4, (list) => { f.addrs = [...list, ...f.addrs.filter(isV6)]; }, '192.168.1.10/24', 'addrs4'), true));
    }
    box.append(grid(...k4));

    box.append(h('h4', { text: 'IPv6' }));
    const k6 = [field('Cách lấy IP', select(f._m6, [['auto', 'Tự động (SLAAC/DHCPv6)'], ['static', 'IP tĩnh'], ['off', 'Không cấu hình']], (v) => {
      f._m6 = v;
      f.dhcp6 = v === 'auto';
      if (v !== 'static') {
        f.addrs = f.addrs.filter((a) => !isV6(a));
        f.gateway6 = '';
      }
    }, 'm6'))];
    if (f._m6 === 'static') {
      k6.push(field('Gateway', textInput(f.gateway6, (v) => { f.gateway6 = v.trim(); }, { placeholder: 'vd: fd00::1' })));
      k6.push(field('Địa chỉ (mỗi dòng một IP/prefix)', addrBox(v6, (list) => { f.addrs = [...f.addrs.filter((a) => !isV6(a)), ...list]; }, 'fd00::10/64', 'addrs6'), true));
    }
    box.append(grid(...k6));

    box.append(h('h4', { text: 'DNS và khác' }));
    box.append(grid(
      field('DNS server', textInput(f.dns.join(', '), (v) => { f.dns = splitList(v); }, { placeholder: 'vd: 1.1.1.1, 8.8.8.8', 'data-f': 'dns' })),
      field('Search domain', textInput(f.search.join(', '), (v) => { f.search = splitList(v); }, { placeholder: 'vd: corp.local' })),
      field('MTU', textInput(f.mtu || '', (v) => { f.mtu = parseInt(v, 10) || 0; }, { type: 'number', min: 68, max: 65535, placeholder: 'Mặc định' }))));

    box.append(h('h4', { text: 'Route tĩnh' }));
    const routes = h('div', { class: 'net-routes' });
    f.routes.forEach((r, i) => {
      routes.append(h('div', { class: 'net-route' },
        textInput(r.to, (v) => { r.to = v.trim(); }, { placeholder: 'Đích, vd: 10.20.0.0/16', 'aria-label': 'Đích' }),
        textInput(r.via, (v) => { r.via = v.trim(); }, { placeholder: 'Qua (next hop)', 'aria-label': 'Qua' }),
        textInput(r.metric || '', (v) => { r.metric = parseInt(v, 10) || 0; }, { type: 'number', min: 0, placeholder: 'Metric', 'aria-label': 'Metric' }),
        h('button', { class: 'btn btn-ghost btn-square', type: 'button', title: 'Bỏ route này', onclick: () => { adoptEditing(); f.routes.splice(i, 1); renderNet(); } }, icon('i-x'))));
    });
    routes.append(h('div', null, h('button', { class: 'btn btn-ghost', type: 'button', onclick: () => { adoptEditing(); f.routes.push({ to: '', via: '', metric: 0 }); renderNet(); } }, icon('i-plus'), 'Thêm route')));
    box.append(routes);

    const kept = (hv && hv.kept) || [];
    if (kept.length) box.append(h('p', { class: 'net-kept', text: 'Giữ nguyên, công cụ không sửa: ' + kept.join(', ') }));
    if (['bond', 'vlan', 'bridge'].includes(f.kind) && N.draft.includes(f)) {
      box.append(h('div', { class: 'net-del' }, h('button', { class: 'btn', type: 'button', 'data-act': 'delete', onclick: () => deleteVirtual(f) }, icon('i-trash'), 'Xoá ' + f.name)));
    }
  }

  function addrBox(list, onInput, placeholder, tag) {
    const t = h('textarea', { class: 'input mono', rows: Math.max(2, list.length + 1), spellcheck: 'false', placeholder, 'data-f': tag });
    t.value = list.join('\n');
    t.addEventListener('input', () => { onInput(splitList(t.value)); netTouched(); });
    return t;
  }

  function toggleMember(f, n, on) {
    adoptEditing();
    f.members = (f.members || []).filter((m) => m !== n);
    if (on) {
      f.members.push(n);
      const own = draftOf(n);
      if (own) own.down = false; // a member goes up and down with its bond or bridge
      if (own && (own.dhcp4 || own.dhcp6 || own.addrs.length || own.gateway4 || own.gateway6 || own.routes.length || own.dns.length)) {
        Object.assign(own, norm(blankIface(n, own.kind)), { _m4: 'off', _m6: 'off' });
        toast(`Đã bỏ IP riêng của ${n}: thành viên không có IP`);
      }
    } else if (f.bond_primary === n) {
      f.bond_primary = '';
    }
    renderNet();
  }

  function vlanLinks(f) {
    const ok = (n) => ['ethernet', 'bond', 'bridge'].includes((draftOf(n) || linkOf(n) || {}).kind) && !ownerOf(n) && n !== f.name;
    const names = N.draft.map((x) => x.name);
    // netplan and networkd make a VLAN through its link's own configuration.
    if (!['netplan', 'networkd'].includes(N.info.backend)) names.push(...N.info.links.filter((l) => l.kind === 'ethernet').map((l) => l.name));
    return [...new Set(names)].filter(ok);
  }

  // autoVlanName names a new VLAN link.id until the person names it.
  function autoVlanName(f) {
    if (haveOf(f.name) || N.named.has(f.name) || !f.vlan_link || !f.vlan_id) return false;
    const n = `${f.vlan_link}.${f.vlan_id}`;
    if (n === f.name || n.length > 15 || draftOf(n) || linkOf(n)) return false;
    if (N.sel === f.name) N.sel = n;
    f.name = n;
    return true;
  }

  function addVirtual(kind) {
    if (!N.info || !N.info.backend) return;
    const taken = (n) => draftOf(n) || linkOf(n) || haveOf(n);
    let f;
    if (kind === 'vlan') {
      const links = vlanLinks({ name: '' });
      if (!links.length) {
        toast('Chưa có card nào đặt VLAN lên được (cấu hình card gốc trước)', true);
        return;
      }
      let id = 10;
      while (taken(`${links[0]}.${id}`)) id++;
      f = Object.assign(blankIface(`${links[0]}.${id}`, 'vlan'), { vlan_link: links[0], vlan_id: id });
    } else {
      const base = kind === 'bond' ? 'bond' : 'br';
      let i = 0;
      while (taken(base + i)) i++;
      f = blankIface(base + i, kind);
      if (kind === 'bond') Object.assign(f, { bond_mode: 'active-backup', bond_miimon: 100 });
    }
    f._m4 = 'off';
    f._m6 = 'off';
    N.draft.push(f);
    N.sel = f.name;
    renderNet();
  }

  function deleteVirtual(f) {
    const users = N.draft.filter((o) => o.vlan_link === f.name || (o.members || []).includes(f.name));
    if (users.length) {
      toast(`${users.map((u) => u.name).join(', ')} đang dùng ${f.name}: bỏ chúng trước`, true);
      return;
    }
    N.draft = N.draft.filter((o) => o !== f);
    if (!haveOf(f.name)) N.sel = '';
    renderNet();
  }

  async function applyNet() {
    const tab = N.tab;
    if (!tab || N.busy || !N.info) return;
    const want = N.draft.map(norm);
    let pv;
    N.busy = true;
    netStatus('Đang tính thay đổi…');
    renderNetFoot();
    try {
      pv = await api().NetPreview(tab.id, want);
      netStatus('');
    } catch (e) {
      netStatus(errText(e), true);
      return;
    } finally {
      N.busy = false;
      renderNetFoot();
    }
    if (!(await reviewNet(pv)) || N.tab !== tab) return;
    N.busy = true;
    netStatus('Đang áp dụng…');
    renderNetFoot();
    let failed = '';
    try {
      const res = await api().NetApply(tab.id, want, N.info.version);
      if (res.lost) {
        $('net-dialog').close();
        toast('Mất kết nối trong lúc áp dụng. Thay đổi vẫn chạy tiếp trên server; nếu IP đã đổi, hãy kết nối lại bằng IP mới.', true);
        return;
      }
      netStatus('');
      if (res.info && res.info.version) setNetInfo(res.info);
      toast('Đã áp dụng cấu hình mạng');
    } catch (e) {
      failed = errText(e);
    } finally {
      N.busy = false;
    }
    if (failed && /vừa thay đổi/.test(failed)) await loadNet();
    if (failed) netStatus(failed, true);
    renderNetFoot();
  }

  function reviewNet(pv) {
    const d = $('net-review');
    const warns = pv.warnings || [];
    $('net-review-sub').textContent = N.tab.state.target;
    $('net-review-warn').replaceChildren(...warns.map((t) => h('p', { text: t })));
    $('net-review-warn').hidden = !warns.length;
    const pre = $('net-review-text');
    pre.replaceChildren();
    for (const line of pv.text.split('\n')) {
      const cls = line.startsWith('+ ') ? 'add' : line.startsWith('- ') ? 'del' : /^(Sửa|Tạo|Xoá) file|^Lệnh sẽ chạy/.test(line) ? 'file' : '';
      pre.append(cls ? h('span', { class: cls, text: line }) : line, '\n');
    }
    $('net-review-ok').className = 'btn ' + (warns.length ? 'btn-danger' : 'btn-primary');
    d.returnValue = 'cancel';
    d.showModal();
    return closed(d).then((rv) => rv === 'ok');
  }

  async function closeNetAsk(e) {
    if (!dirtyNames().length || N.busy) return;
    e.preventDefault();
    if (await confirmDialog('Bỏ các thay đổi?', 'Các thay đổi chưa áp dụng sẽ mất.', 'Bỏ thay đổi', true)) $('net-dialog').close();
  }

  // -------------------------------------------------------- network checks
  // Checks run from the active tab's server (sysinfo/netcheck.go), each as
  // a run on that one server: the output streams in like the run tool's.
  const NC_KINDS = [
    { kind: 'ping', name: 'Ping', help: 'Server có tới được máy này không (ICMP). Không ping được chưa chắc máy đã tắt: nhiều nơi chặn ICMP, hãy thử thêm cổng TCP.', fields: ['host'] },
    { kind: 'tcp', name: 'Cổng TCP', help: 'Server có kết nối được tới cổng này không: mở, đóng (bị từ chối) hay không trả lời (thường do firewall chặn).', fields: ['host', 'ports'] },
    { kind: 'dns', name: 'Phân giải tên (DNS)', help: 'Server phân giải tên này ra IP nào, và đang dùng máy chủ DNS nào. Nhập IP để tra ngược.', fields: ['host'] },
    { kind: 'http', name: 'Web (HTTP/HTTPS)', help: 'Mã trả về, thời gian từng bước (DNS, kết nối, TLS), header, và chứng chỉ TLS: ai cấp, hạn dùng, có hợp lệ không.', fields: ['url'] },
    { kind: 'trace', name: 'Traceroute', help: 'Các chặng mạng từ server tới máy này, để thấy gói tin dừng ở đâu.', fields: ['host'] },
    { kind: 'route', name: 'Định tuyến', help: 'Server đi tới máy này qua card và gateway nào, cùng bảng định tuyến. Để trống tên máy để chỉ xem bảng.', fields: ['host'] },
    { kind: 'listen', name: 'Cổng đang mở trên server', help: 'Các dịch vụ trên server đang chờ kết nối, ở cổng nào, địa chỉ nào.', fields: ['sudo'] },
  ];
  const NC = { tab: null, kind: 'ping', id: '', starting: false, items: [] };
  const NC_KEEP = 20;

  function openNetCheck() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    if (NC.tab !== tab) {
      NC.items = [];
      for (const k of ['nc-host', 'nc-ports', 'nc-url']) $(k).value = '';
    }
    NC.tab = tab;
    $('nc-sub').textContent = tab.state.target;
    ncStatus('');
    const d = $('nc-dialog');
    d.returnValue = '';
    showToolWin(d);
    renderNetCheck();
    renderNcResults();
    focusNcField();
  }

  function ncStatus(text, err) {
    $('nc-status').textContent = text;
    $('nc-status').classList.toggle('err', !!err);
  }

  const ncKind = () => NC_KINDS.find((k) => k.kind === NC.kind);

  function focusNcField() {
    const f = ncKind().fields[0];
    const el = f === 'sudo' ? $('nc-go') : $('nc-' + f);
    el.focus();
  }

  function renderNetCheck() {
    const k = ncKind();
    $('nc-kinds').replaceChildren(...NC_KINDS.map((x) => h('button', {
      class: 'net-item nc-kind' + (x.kind === NC.kind ? ' sel' : ''), type: 'button', role: 'option', 'data-kind': x.kind,
      'aria-selected': x.kind === NC.kind ? 'true' : 'false',
      onclick: () => { NC.kind = x.kind; renderNetCheck(); focusNcField(); },
    }, h('span', { class: 'net-name', text: x.name }))));
    $('nc-help').textContent = k.help;
    $('nc-host-f').hidden = !k.fields.includes('host');
    $('nc-ports-f').hidden = !k.fields.includes('ports');
    $('nc-url-f').hidden = !k.fields.includes('url');
    $('nc-sudo-f').hidden = !k.fields.includes('sudo');
    $('nc-host-f').querySelector('span').textContent = NC.kind === 'route' ? 'Tên máy hoặc IP (không bắt buộc)' : NC.kind === 'dns' ? 'Tên miền hoặc IP' : 'Tên máy hoặc IP';
    const busy = !!NC.id || NC.starting;
    $('nc-go').hidden = busy;
    $('nc-stop').hidden = !NC.id;
  }

  async function runNetCheck() {
    if (NC.id || NC.starting || !NC.tab) return;
    const k = ncKind();
    const req = { kind: k.kind };
    let label = k.name;
    if (k.fields.includes('host')) {
      req.target = $('nc-host').value.trim();
      if (!req.target && k.kind !== 'route') {
        ncStatus('Chưa nhập tên máy hoặc IP.', true);
        $('nc-host').focus();
        return;
      }
      if (req.target) label += ' ' + req.target;
    }
    if (k.fields.includes('ports')) {
      req.ports = $('nc-ports').value.trim();
      if (!req.ports) {
        ncStatus('Chưa nhập cổng.', true);
        $('nc-ports').focus();
        return;
      }
      label += ' : ' + req.ports;
    }
    if (k.fields.includes('url')) {
      req.url = $('nc-url').value.trim();
      if (!req.url) {
        ncStatus('Chưa nhập URL.', true);
        $('nc-url').focus();
        return;
      }
      label += ' ' + req.url;
    }
    const sudo = k.fields.includes('sudo') && $('nc-sudo').checked;
    if (sudo) label += ' (sudo)';
    const tab = NC.tab;
    NC.starting = true;
    ncStatus('Đang kiểm tra…');
    renderNetCheck();
    try {
      await startOwnedRun(NC_EVENTS, () => api().NetCheckStart(tab.id, req, sudo), (r) => {
        NC.starting = false;
        NC.id = r.id;
        const at = new Date().toLocaleTimeString('vi-VN', { hour12: false });
        NC.items.unshift({ id: r.id, title: label, target: at, text: '', cut: false, end: null, open: true, el: null, pre: null });
        for (const x of NC.items.slice(1)) x.open = false; // the newest in view
        NC.items.length = Math.min(NC.items.length, NC_KEEP);
        renderNetCheck();
        renderNcResults();
      });
    } catch (e) {
      NC.starting = false;
      ncStatus(errText(e), true);
      renderNetCheck();
    }
  }

  const NC_EVENTS = {
    out(run, tab, text) {
      const x = NC.items.find((i) => i.id === run);
      if (!x) return;
      x.text += text;
      if (x.text.length > RUN_KEEP) {
        x.text = x.text.slice(x.text.length - RUN_KEEP);
        x.cut = true;
      }
      paintItem(x);
    },
    end(run, tab, end) {
      const x = NC.items.find((i) => i.id === run);
      if (!x) return;
      x.end = end;
      paintItem(x);
    },
    done(run) {
      if (NC.id !== run) return;
      NC.id = '';
      const x = NC.items.find((i) => i.id === run);
      ncStatus(x && x.end ? (x.end.status === 'ok' ? 'Xong.' : resState(x).text) : '', x && x.end && x.end.status !== 'ok');
      renderNetCheck();
    },
  };

  function renderNcResults() {
    $('nc-results').replaceChildren(...NC.items.map((x) => {
      if (!x.el) {
        x.pre = h('pre', { class: 'svc-pre run-out', tabindex: '0' });
        x.state = h('span', { class: 'run-state' });
        const toggle = () => { x.open = !x.open; paintItem(x, true); };
        x.el = h('div', { class: 'run-res' },
          h('div', { class: 'run-res-head', role: 'button', tabindex: '0', onclick: toggle,
            onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggle(); } } },
          h('span', { class: 'dot' }),
          h('b', { class: 'nc-label', text: x.title }),
          h('span', { class: 'run-tgt mono', text: x.target }),
          x.state,
          h('button', { class: 'btn btn-ghost run-copy', type: 'button', title: 'Copy kết quả', 'aria-label': 'Copy',
            onclick: (e) => { e.stopPropagation(); copyRes(x); } }, icon('i-copy'))),
          x.pre);
      }
      paintItem(x, true);
      return x.el;
    }));
  }

  // paintItem shows a result block (run tool or network check), at once or
  // batched.
  function paintItem(x, now) {
    if (!x.el) return;
    if (!now) {
      if (!x.raf) x.raf = setTimeout(() => { x.raf = 0; paintItem(x, true); }, 60);
      return;
    }
    const st = resState(x);
    x.el.className = 'run-res ' + st.cls + (x.open ? '' : ' shut');
    x.state.textContent = st.text;
    const pre = x.pre;
    const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
    let text = plainText(x.text).replace(/^\n+/, '');
    if (x.cut) text = '… (phần đầu đã bỏ bớt)\n' + text;
    if (x.end && x.end.dropped) text += `\n… (${fmtSize(x.end.dropped)} output nữa không hiện)`;
    if (!text && x.end) text = '(không in ra gì)';
    pre.textContent = text;
    if (atEnd) pre.scrollTop = pre.scrollHeight;
  }

  function bindNetCheck() {
    $('tool-nc').addEventListener('click', () => openTool('nc-dialog', openNetCheck));
    $('nc-go').addEventListener('click', runNetCheck);
    $('nc-stop').addEventListener('click', () => { if (NC.id) api().RunStop(NC.id); ncStatus('Đang dừng…'); });
    for (const id of ['nc-host', 'nc-ports', 'nc-url']) {
      $(id).addEventListener('keydown', (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault(); // not the form's first button, which closes it
        runNetCheck();
      });
    }
    $('nc-kinds').addEventListener('keydown', (e) => {
      if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
      e.preventDefault();
      const i = NC_KINDS.findIndex((k) => k.kind === NC.kind);
      NC.kind = NC_KINDS[clamp(i + (e.key === 'ArrowDown' ? 1 : -1), 0, NC_KINDS.length - 1)].kind;
      renderNetCheck();
      $('nc-kinds').querySelector('.sel').focus();
    });
    // Closing stops a check still running: its output would go nowhere.
    new MutationObserver(() => {
      if (!$('nc-dialog').open && NC.id) api().RunStop(NC.id);
    }).observe($('nc-dialog'), { attributes: true, attributeFilter: ['open'] });
  }

  // ------------------------------------------------------------------- run
  // One command or script on several connected tabs' servers at once
  // (desktop/run.go). Output streams in as run:out events, one block per
  // server; run:end says how each ended, run:done that all have.
  // Run events (run:out, run:end, run:done) go to whoever started the
  // run: the run tool or the network checks. They can beat the start
  // call's answer, so until it is known whose run they belong to they
  // wait in early.
  const RUNS = { owners: new Map(), starting: 0, early: [] };

  function runEvent(kind, run, ...args) {
    const o = RUNS.owners.get(run);
    if (o) {
      o[kind](run, ...args);
      if (kind === 'done') RUNS.owners.delete(run);
    } else if (RUNS.starting) {
      RUNS.early.push([kind, run, args]);
    }
  }

  // startOwnedRun calls start (RunStart, NetCheckStart), then setup with
  // its answer, then gives owner the events that came meanwhile.
  async function startOwnedRun(owner, start, setup) {
    RUNS.starting++;
    let r;
    try {
      r = await start();
    } finally {
      RUNS.starting--;
      if (!r && !RUNS.starting) RUNS.early = [];
    }
    setup(r);
    RUNS.owners.set(r.id, owner);
    const mine = RUNS.early.filter((e) => e[1] === r.id);
    RUNS.early = RUNS.starting ? RUNS.early.filter((e) => e[1] !== r.id) : [];
    for (const [kind, run, args] of mine) runEvent(kind, run, ...args);
    return r;
  }

  const RN = {
    id: '', // the run going on, '' when none
    starting: false,
    picked: new Set(), // tab ids ticked
    res: new Map(), // tab id -> { title, target, text, end, open, el }
    order: [],
    scripts: [],
    script: null, // the saved script loaded, if any
    begun: 0,
  };
  const RUN_KEEP = 2 << 20; // characters kept per server
  const RUN_STATUS = { ok: 'OK', failed: 'Lỗi', cancelled: 'Đã dừng', error: 'Không chạy được' };

  const connectedTabs = () => S.order.map((id) => S.tabs.get(id)).filter(isConnected);

  // Terminal output as plain text: colours and cursor codes dropped, a
  // line redrawn with \r (progress bars) kept as last drawn.
  function plainText(s) {
    return s.replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, '').replace(/\x1b\][^\x07\x1b]*(\x07|\x1b\\)/g, '').replace(/\r\n/g, '\n')
      .split('\n').map((l) => (l.includes('\r') ? l.slice(l.lastIndexOf('\r', l.length - 2) + 1).replace(/\r$/, '') : l)).join('\n');
  }

  function fmtDur(ms) {
    if (ms < 1000) return ms + ' ms';
    if (ms < 60000) return (ms / 1000).toFixed(1).replace(/\.0$/, '') + ' giây';
    return Math.floor(ms / 60000) + ' phút ' + Math.round((ms % 60000) / 1000) + ' giây';
  }

  async function openRun() {
    const tabs = connectedTabs();
    if (!tabs.length) return;
    const live = new Set(tabs.map((t) => t.id));
    RN.picked = new Set([...RN.picked].filter((id) => live.has(id)));
    if (!RN.picked.size) {
      const t = S.tabs.get(S.active);
      RN.picked.add(isConnected(t) ? t.id : tabs[0].id);
    }
    runStatus('');
    const d = $('run-dialog');
    d.returnValue = '';
    showToolWin(d);
    renderRunTargets();
    renderRunResults();
    $('run-script').focus();
    loadScripts();
  }

  function runStatus(text, err) {
    $('run-status').textContent = text;
    $('run-status').classList.toggle('err', !!err);
  }

  function renderRunTargets() {
    if (!$('run-dialog').open && !RN.starting) return;
    const tabs = connectedTabs();
    const busy = !!RN.id || RN.starting;
    const rows = tabs.map((t) => h('label', { class: 'net-item run-target' + (RN.picked.has(t.id) ? ' sel' : '') },
      h('input', { type: 'checkbox', checked: RN.picked.has(t.id), disabled: busy, 'data-tab': t.id,
        onchange: (e) => { if (e.target.checked) RN.picked.add(t.id); else RN.picked.delete(t.id); renderRunTargets(); } }),
      h('span', { class: 'net-name', text: t.state.title }),
      h('span', { class: 'run-tgt mono', text: t.state.target })));
    if (!rows.length) rows.push(h('div', { class: 'net-empty', text: 'Không có tab nào đang kết nối.' }));
    $('run-targets').replaceChildren(...rows);
    const n = tabs.filter((t) => RN.picked.has(t.id)).length;
    $('run-sub').textContent = `${n}/${tabs.length} server đang kết nối được chọn`;
    $('run-all').textContent = n === tabs.length && n ? 'Bỏ chọn' : 'Chọn tất cả';
    $('run-all').disabled = busy || !tabs.length;
    $('run-go').hidden = busy;
    $('run-stop').hidden = !RN.id;
    $('run-go').disabled = !n;
    $('run-sudo').disabled = busy;
    $('run-script').readOnly = busy;
  }

  async function loadScripts() {
    try {
      RN.scripts = (await api().ListScripts()) || [];
    } catch (e) {
      RN.scripts = [];
      runStatus('Không đọc được script đã lưu: ' + errText(e), true);
    }
    renderScripts();
  }

  function renderScripts() {
    const rows = RN.scripts.map((s) => h('div', { class: 'net-item run-saved' + (RN.script && RN.script.id === s.id ? ' sel' : ''), 'data-id': s.id, title: s.body,
      onclick: () => useScript(s) },
    icon('i-file'),
    h('span', { class: 'net-name', text: s.name + (s.sudo ? ' (sudo)' : '') }),
    h('button', { class: 'btn btn-ghost run-del', type: 'button', title: 'Xoá script này', 'aria-label': 'Xoá',
      onclick: (e) => { e.stopPropagation(); deleteScript(s); } }, icon('i-trash'))));
    if (!rows.length) rows.push(h('div', { class: 'run-none', text: 'Chưa lưu script nào. Gõ lệnh rồi bấm "Lưu script".' }));
    $('run-scripts').replaceChildren(...rows);
  }

  function useScript(s) {
    if (RN.id || RN.starting) return;
    RN.script = s;
    $('run-script').value = s.body;
    $('run-sudo').checked = !!s.sudo;
    renderScripts();
  }

  async function saveScript() {
    const body = $('run-script').value;
    if (!body.trim()) {
      runStatus('Chưa có gì để lưu.', true);
      return;
    }
    const name = await inputDialog('Lưu script', 'Tên script', RN.script ? RN.script.name : '', 'Lưu');
    if (!name) return;
    const same = RN.scripts.find((s) => s.name.toLowerCase() === name.toLowerCase());
    if (same && (!RN.script || same.id !== RN.script.id)
      && !(await confirmDialog('Ghi đè script?', `Đã có script tên "${same.name}". Thay nó bằng nội dung này?`, 'Ghi đè', true))) return;
    const id = same ? same.id : RN.script && RN.script.name.toLowerCase() === name.toLowerCase() ? RN.script.id : '';
    try {
      RN.script = await api().SaveScript({ id, name, body, sudo: $('run-sudo').checked });
      runStatus(`Đã lưu "${RN.script.name}".`);
    } catch (e) {
      runStatus('Không lưu được: ' + errText(e), true);
    }
    loadScripts();
  }

  async function deleteScript(s) {
    if (!(await confirmDialog('Xoá script?', `Xoá script "${s.name}" khỏi máy này?`, 'Xoá', true))) return;
    try {
      await api().DeleteScript(s.id);
      if (RN.script && RN.script.id === s.id) RN.script = null;
    } catch (e) {
      runStatus('Không xoá được: ' + errText(e), true);
    }
    loadScripts();
  }

  async function startRun() {
    if (RN.id || RN.starting) return;
    const script = $('run-script').value;
    const tabs = connectedTabs().filter((t) => RN.picked.has(t.id));
    const sudo = $('run-sudo').checked;
    if (!script.trim()) {
      runStatus('Chưa nhập lệnh.', true);
      $('run-script').focus();
      return;
    }
    if (!tabs.length) {
      runStatus('Chưa chọn server nào.', true);
      return;
    }
    if (tabs.length > 1 || sudo) {
      const names = tabs.map((t) => t.state.title).join(', ');
      const ok = await confirmDialog('Chạy lệnh?', `Chạy trên ${tabs.length} server${sudo ? ', bằng sudo (quyền root)' : ''}: ${names}.`, 'Chạy', sudo);
      if (!ok) return;
    }
    RN.starting = true;
    RN.res = new Map();
    RN.order = [];
    RN.begun = Date.now();
    runStatus('Đang chạy…');
    renderRunTargets();
    try {
      await startOwnedRun(RUN_EVENTS, () => api().RunStart({ tabs: tabs.map((t) => t.id), script, sudo }), (r) => {
        RN.starting = false;
        RN.id = r.id;
        for (const t of r.targets || []) {
          RN.res.set(t.tab, { title: t.title, target: t.target, text: '', cut: false, end: null, open: true, el: null, pre: null });
          RN.order.push(t.tab);
        }
        renderRunTargets();
        renderRunResults();
      });
    } catch (e) {
      RN.starting = false;
      runStatus(errText(e), true);
      renderRunTargets();
    }
  }

  function stopRun() {
    if (RN.id) api().RunStop(RN.id);
    runStatus('Đang dừng…');
  }

  const RUN_EVENTS = {
    out(run, tab, text) {
      if (run !== RN.id) return;
      const x = RN.res.get(tab);
      if (!x) return;
      x.text += text;
      if (x.text.length > RUN_KEEP) {
        x.text = x.text.slice(x.text.length - RUN_KEEP);
        x.cut = true;
      }
      paintRes(tab);
    },
    end(run, tab, end) {
      if (run !== RN.id) return;
      const x = RN.res.get(tab);
      if (!x) return;
      x.end = end;
      if (end.status === 'ok' && RN.res.size > 3) x.open = false; // many servers: keep the failures in view
      paintRes(tab);
      renderRunSum();
    },
    done(run) {
      if (run !== RN.id) return;
      RN.id = '';
      renderRunTargets();
      renderRunSum();
      const bad = [...RN.res.values()].filter((x) => !x.end || x.end.status !== 'ok').length;
      runStatus(bad ? `Xong sau ${fmtDur(Date.now() - RN.begun)}: ${bad}/${RN.res.size} server không thành công.`
        : `Xong sau ${fmtDur(Date.now() - RN.begun)}: thành công trên cả ${RN.res.size} server.`, bad > 0);
    },
  };

  function resState(x) {
    if (!x.end) return { cls: 'busy', text: 'Đang chạy…' };
    const e = x.end;
    let text = RUN_STATUS[e.status] || e.status;
    if (e.status === 'failed') text += ` (mã ${e.code})`;
    if (e.error) text += ': ' + e.error;
    if (e.status !== 'error') text += ' · ' + fmtDur(e.ms);
    return { cls: e.status, text };
  }

  function renderRunResults() {
    const box = $('run-results');
    if (!RN.order.length) {
      box.replaceChildren();
      $('run-resbar').hidden = true;
      return;
    }
    $('run-resbar').hidden = false;
    box.replaceChildren(...RN.order.map((id) => {
      const x = RN.res.get(id);
      x.pre = h('pre', { class: 'svc-pre run-out', tabindex: '0' });
      x.state = h('span', { class: 'run-state' });
      x.el = h('div', { class: 'run-res', 'data-tab': id },
        h('div', { class: 'run-res-head', role: 'button', tabindex: '0', onclick: () => { x.open = !x.open; paintRes(id); },
          onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); x.open = !x.open; paintRes(id); } } },
        h('span', { class: 'dot' }),
        h('b', { text: x.title }),
        h('span', { class: 'run-tgt mono', text: x.target }),
        x.state,
        h('button', { class: 'btn btn-ghost run-copy', type: 'button', title: 'Copy output của server này', 'aria-label': 'Copy',
          onclick: (e) => { e.stopPropagation(); copyRes(x); } }, icon('i-copy'))),
        x.pre);
      paintRes(id, true);
      return x.el;
    }));
    renderRunSum();
  }

  function paintRes(id, now) {
    const x = RN.res.get(id);
    if (!x || !x.el) return;
    if (!now) {
      if (x.raf) return;
      x.raf = setTimeout(() => { x.raf = 0; paintRes(id, true); }, 60);
      return;
    }
    const st = resState(x);
    x.el.className = 'run-res ' + st.cls + (x.open ? '' : ' shut');
    x.state.textContent = st.text;
    x.el.hidden = $('run-only-bad').checked && x.end && x.end.status === 'ok';
    const pre = x.pre;
    const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
    let text = plainText(x.text);
    if (x.cut) text = '… (phần đầu đã bỏ bớt)\n' + text;
    if (x.end && x.end.dropped) text += `\n… (${fmtSize(x.end.dropped)} output nữa không hiện)`;
    if (!text && x.end) text = '(không in ra gì)';
    pre.textContent = text;
    if (atEnd) pre.scrollTop = pre.scrollHeight;
  }

  function renderRunSum() {
    const all = [...RN.res.values()];
    const n = (s) => all.filter((x) => x.end && x.end.status === s).length;
    const running = all.filter((x) => !x.end).length;
    const parts = [];
    if (running) parts.push(`${running} đang chạy`);
    if (n('ok')) parts.push(`${n('ok')} OK`);
    if (n('failed')) parts.push(`${n('failed')} lỗi`);
    if (n('error')) parts.push(`${n('error')} không chạy được`);
    if (n('cancelled')) parts.push(`${n('cancelled')} đã dừng`);
    $('run-sum').textContent = parts.join(' · ');
  }

  async function copyRes(x) {
    try {
      if ((await rt().ClipboardSetText(plainText(x.text))) === false) throw new Error('clipboard');
      toast('Đã copy');
    } catch (_) {
      toast('Không copy được vào clipboard', true);
    }
  }

  async function exportRun() {
    const stamp = new Date().toISOString().slice(0, 16).replace(/[-:]/g, '').replace('T', '-');
    const parts = [`# ${$('run-script').value.trim().split('\n').join('\n# ')}`, ''];
    for (const id of RN.order) {
      const x = RN.res.get(id);
      parts.push(`===== ${x.title} (${x.target}) — ${resState(x).text} =====`, plainText(x.text).replace(/\n$/, ''), '');
    }
    try {
      const p = await api().SaveText(`ket-qua-${stamp}.txt`, parts.join('\n'));
      if (p) toast('Đã lưu ' + p);
    } catch (e) {
      toast('Không lưu được: ' + errText(e), true);
    }
  }

  async function closeRunAsk(e) {
    if (!RN.id && !RN.starting) return;
    e.preventDefault();
    if (await confirmDialog('Dừng lượt đang chạy?', 'Lệnh còn đang chạy trên server sẽ bị dừng.', 'Dừng và đóng', true)) {
      stopRun();
      $('run-dialog').close();
    }
  }

  function bindRun() {
    rt().EventsOn('run:out', (...a) => runEvent('out', ...a));
    rt().EventsOn('run:end', (...a) => runEvent('end', ...a));
    rt().EventsOn('run:done', (...a) => runEvent('done', ...a));
    $('tool-run').addEventListener('click', () => openTool('run-dialog', openRun));
    $('run-go').addEventListener('click', startRun);
    $('run-stop').addEventListener('click', stopRun);
    $('run-save').addEventListener('click', saveScript);
    $('run-export').addEventListener('click', exportRun);
    $('run-only-bad').addEventListener('change', () => RN.order.forEach((id) => paintRes(id, true)));
    $('run-all').addEventListener('click', () => {
      const tabs = connectedTabs();
      const all = tabs.every((t) => RN.picked.has(t.id));
      RN.picked = all ? new Set() : new Set(tabs.map((t) => t.id));
      renderRunTargets();
    });
    $('run-script').addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && e.ctrlKey) {
        e.preventDefault();
        startRun();
      }
    });
    $('run-form').addEventListener('submit', (e) => { if (e.submitter && e.submitter.value === 'close') closeRunAsk(e); });
    $('run-dialog').addEventListener('cancel', closeRunAsk);
  }

  // ---------------------------------------------------------------- health
  // The overview runs as the login user (desktop/sysinfo.go): no sudo.
  // Go judges what deserves a look; here it is laid out.
  const HL = { tab: null, busy: false, timer: 0, data: null, at: 0 };

  const pct = (a, b) => (b > 0 ? Math.round((a * 100) / b) : 0);
  const lvl = (p, warn, err) => (p >= err ? 'err' : p >= warn ? 'warn' : 'ok');
  const usedPct = (d) => (d.used + d.avail > 0 ? Math.ceil((d.used * 100) / (d.used + d.avail)) : 0);
  const meter = (p, level) => h('div', { class: 'hl-bar ' + level }, h('span', { style: `width:${clamp(p, 0, 100)}%` }));

  function fmtUptime(s) {
    const d = Math.floor(s / 86400);
    const hh = Math.floor((s % 86400) / 3600);
    const mm = Math.floor((s % 3600) / 60);
    return d ? `${d} ngày ${hh} giờ` : hh ? `${hh} giờ ${mm} phút` : `${mm} phút`;
  }

  function openHealth() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    clearTimeout(HL.timer);
    Object.assign(HL, { tab, data: null, busy: false });
    const d = $('health-dialog');
    $('health-sub').textContent = tab.state.target;
    $('health-body').replaceChildren(h('div', { class: 'net-empty', text: 'Đang đọc…' }));
    d.returnValue = '';
    showToolWin(d);
    closed(d).then(() => {
      if (HL.tab !== tab) return;
      HL.tab = null;
      clearTimeout(HL.timer);
    });
    loadHealth();
  }

  function healthStatus(text, err) {
    $('health-status').textContent = text;
    $('health-status').classList.toggle('err', !!err);
  }

  async function loadHealth() {
    const tab = HL.tab;
    if (!tab || HL.busy) return;
    clearTimeout(HL.timer);
    HL.busy = true;
    $('health-reload').disabled = true;
    healthStatus('Đang đọc…');
    try {
      const x = await api().Health(tab.id);
      if (HL.tab !== tab) return;
      HL.data = x;
      HL.at = Date.now();
      renderHealth();
      const t = new Date(HL.at);
      healthStatus('Đọc lúc ' + [t.getHours(), t.getMinutes(), t.getSeconds()].map((n) => String(n).padStart(2, '0')).join(':'));
    } catch (e) {
      if (HL.tab !== tab) return;
      healthStatus(errText(e), true);
      if (!HL.data) $('health-body').replaceChildren(h('div', { class: 'net-empty', text: errText(e) }));
    } finally {
      HL.busy = false;
      if (HL.tab === tab) {
        $('health-reload').disabled = false;
        if ($('health-auto').checked) HL.timer = setTimeout(loadHealth, 10000);
      }
    }
  }

  function renderHealth() {
    const x = HL.data;
    const L = (v) => v || [];
    $('health-sub').textContent = [x.host, x.os, x.kernel].filter(Boolean).join(' · ');
    const warns = L(x.warnings).slice();
    // The server's clock against this machine's, both read at about the
    // same moment.
    const drift = x.now ? Math.round(x.now - HL.at / 1000) : 0;
    if (Math.abs(drift) >= 30) warns.push({ level: 'warn', text: `Giờ server lệch ${Math.abs(drift)} giây so với máy này (${drift > 0 ? 'nhanh' : 'chậm'} hơn)` });

    const card = (title, big, sub, p, level) => h('div', { class: 'hl-card' },
      h('div', { class: 'hl-card-t', text: title }),
      h('div', { class: 'hl-big ' + (level || ''), text: big }),
      p == null ? null : meter(p, level),
      h('div', { class: 'hl-card-s', text: sub }));
    const memUsed = x.mem_total - x.mem_available;
    const memP = pct(memUsed, x.mem_total);
    const swapUsed = x.swap_total - x.swap_free;
    const swapP = pct(swapUsed, x.swap_total);
    const load = x.load || [0, 0, 0];
    const loadLvl = !x.cpus ? 'ok' : load[1] > 2 * x.cpus ? 'err' : load[1] > x.cpus ? 'warn' : 'ok';
    const timeText = !x.time_known ? '—' : x.time_synced ? 'Đã đồng bộ' : x.ntp ? 'Chưa đồng bộ' : 'NTP tắt';
    const cards = h('div', { class: 'hl-cards' },
      card('CPU', `${Math.round(x.cpu_use)}%`, `${x.cpus} CPU${x.cpu_model ? ' · ' + x.cpu_model : ''}`, x.cpu_use, lvl(x.cpu_use, 80, 95)),
      card('RAM', `${memP}%`, `${fmtSize(memUsed)} / ${fmtSize(x.mem_total)} · còn ${fmtSize(x.mem_available)}`, memP, lvl(memP, 85, 95)),
      x.swap_total
        ? card('Swap', `${swapP}%`, `${fmtSize(swapUsed)} / ${fmtSize(x.swap_total)}`, swapP, lvl(swapP, 50, 80))
        : card('Swap', '—', 'Không có swap'),
      card('Load', load[0].toFixed(2), `5 phút ${load[1].toFixed(2)} · 15 phút ${load[2].toFixed(2)} · ${x.cpus} CPU`, x.cpus ? pct(load[1], x.cpus) : null, loadLvl),
      card('Đã chạy', fmtUptime(x.uptime), `${x.sessions} phiên đăng nhập`),
      card('Giờ', timeText, (x.timezone || '') + (drift ? ` · lệch ${drift > 0 ? '+' : ''}${drift}s` : ''), null, x.time_known && !x.time_synced ? 'warn' : ''));

    const table = (heads, rows, cls) => h('table', { class: 'hl-table ' + (cls || '') },
      h('thead', null, h('tr', null, heads.map((t) => h('th', { text: t })))), h('tbody', null, rows));
    const disks = table(['Mount', 'Thiết bị', 'Loại', 'Đã dùng', '', 'Còn trống', 'Inode'], L(x.disks).map((d) => {
      const p = usedPct(d);
      const ip = d.inodes_pct;
      return h('tr', null,
        h('td', { class: 'mono', text: d.mount }),
        h('td', { class: 'mono dim', text: d.device }),
        h('td', { class: 'dim', text: d.type }),
        h('td', { class: 'hl-meter' }, meter(p, lvl(p, 80, 90))),
        h('td', { class: 'num ' + lvl(p, 80, 90), text: `${p}% · ${fmtSize(d.used)} / ${fmtSize(d.size)}` }),
        h('td', { class: 'num', text: fmtSize(d.avail) }),
        h('td', { class: 'num ' + (ip < 0 ? '' : lvl(ip, 80, 90)), text: ip < 0 ? '—' : ip + '%' }));
    }));
    const procs = (list) => table(['PID', 'User', 'CPU', 'RAM', 'Lệnh'], L(list).map((p) => h('tr', null,
      h('td', { class: 'num mono', text: p.pid }),
      h('td', { class: 'mono dim', text: p.user }),
      h('td', { class: 'num', text: p.cpu.toFixed(1) + '%' }),
      h('td', { class: 'num', text: fmtSize(p.rss) }),
      h('td', { class: 'mono hl-cmd', text: p.cmd, title: p.cmd }))), 'hl-procs');
    const failed = L(x.failed).map((u) => h('div', { class: 'hl-failed' },
      h('span', { class: 'mono', text: u.name }),
      h('span', { class: 'dim', text: u.description }),
      h('button', { class: 'btn btn-ghost', type: 'button', 'data-unit': u.name, onclick: () => openTool('svc-dialog', () => openSvc(u.name), true) }, 'Xem service & log')));

    $('health-body').replaceChildren(h('div', { class: 'hl-inner' },
      warns.length
        ? h('div', { class: 'hl-warns' }, warns.map((w) => h('div', { class: 'hl-warn ' + w.level, text: w.text })))
        : h('div', { class: 'hl-good', text: 'Không thấy vấn đề gì đáng chú ý.' }),
      cards,
      failed.length ? [h('h4', { text: 'Service lỗi' }), ...failed] : null,
      h('h4', { text: 'Ổ đĩa' }), L(x.disks).length ? disks : h('p', { class: 'dim', text: 'Không đọc được.' }),
      h('div', { class: 'hl-two' },
        h('div', null, h('h4', { text: 'Dùng CPU nhiều nhất' }), procs(x.top_cpu)),
        h('div', null, h('h4', { text: 'Dùng RAM nhiều nhất' }), procs(x.top_mem)))));
  }

  // ------------------------------------------------------- services & log
  // systemd services on the root shell the network tool uses (one sudo
  // password per opening). The journal is read in full once, then, when
  // followed, from where the last read stopped.
  const SV = {
    tab: null, list: [], sel: '', detail: null, detailErr: '', busy: false, acting: '', view: 'log',
    log: [], cursor: '', logErr: '', logBusy: false, logGen: 0, follow: 0, followGen: 0, timer: 0,
    init: '', journal: true, source: '', q: { lines: 200, priority: '', since: '' }, find: '', filter: '', logFind: '',
  };
  const LOG_KEEP = 20000;
  const INIT_NAME = { systemd: 'systemd', openrc: 'OpenRC', runit: 'runit', sysv: 'SysV init', rcd: 'Slackware rc.d' };
  const SVC_ACTIONS = { start: 'Start', stop: 'Stop', restart: 'Restart', reload: 'Reload', enable: 'Enable', disable: 'Disable' };
  const SVC_DOING = { start: 'start', stop: 'stop', restart: 'restart', reload: 'reload', enable: 'enable', disable: 'disable' };

  const svcState = (s) => (s.active === 'failed' ? 'failed' : s.active === 'active' ? (s.sub === 'running' ? 'running' : 'active')
    : /ing$/.test(s.active || '') ? 'busy' : 'stopped');
  const svcWord = (s) => (s.active === 'unknown' ? 'không rõ' : s.active === 'active' ? s.sub || 'active' : s.active);
  const svcShort = (n) => n.replace(/\.service$/, '');

  // What an action risks beyond the service itself, said before it runs.
  function svcRisk(name, action) {
    const n = svcShort(name);
    const harms = action === 'stop' || action === 'restart' || action === 'disable' || action === 'reload';
    if (!harms) return '';
    if (/^(ssh|sshd|openssh-server|dropbear)$/.test(n)) return 'Đây là service SSH. Kết nối đang mở thường vẫn giữ, nhưng nếu nó không chạy lại được thì sẽ không SSH vào server được nữa.';
    if (/^(networking|NetworkManager|systemd-networkd|systemd-resolved)$/.test(n)) return 'Đây là service mạng: server có thể mất mạng, kể cả kết nối SSH này.';
    if (/^(docker|containerd|podman|crio|cri-o|kubelet)$/.test(n)) return 'Các container trên server sẽ bị dừng hoặc khởi động lại theo.';
    if (/^(corosync|pve-cluster|pvedaemon|pveproxy|pvestatd|pve-ha-lrm|pve-ha-crm)$/.test(n) || /^ceph/.test(n)) return 'Service của cụm Proxmox/Ceph: có thể ảnh hưởng quorum và các node khác.';
    return '';
  }

  function svcStatus(text, err) {
    $('svc-status').textContent = text;
    $('svc-status').classList.toggle('err', !!err);
  }

  async function openSvc(unit) {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    stopFollow();
    Object.assign(SV, { tab, list: [], sel: unit || '', detail: null, detailErr: '', busy: false, acting: '', view: 'log',
      log: [], cursor: '', logErr: '', logBusy: false, find: '', filter: '', logFind: '', init: '', journal: true, source: '' });
    $('svc-search').value = '';
    $('svc-filter').value = '';
    $('svc-sub').textContent = tab.state.target;
    svcStatus('');
    const d = $('svc-dialog');
    renderSvcList();
    renderSvcMain();
    d.returnValue = '';
    showToolWin(d);
    $('svc-search').focus();
    closed(d).then(() => {
      if (SV.tab === tab) {
        SV.tab = null;
        stopFollow();
      }
      api().SvcClose(tab.id);
    });
    await loadSvcList();
    if (SV.tab === tab && SV.sel) {
      const it = $('svc-list').querySelector(`[data-name="${CSS.escape(SV.sel)}"]`);
      if (it) it.scrollIntoView({ block: 'center' });
      selectSvc(SV.sel);
    }
  }

  async function loadSvcList() {
    const tab = SV.tab;
    if (!tab || SV.busy) return;
    SV.busy = true;
    $('svc-reload').disabled = true;
    svcStatus('Đang đọc danh sách service…');
    renderSvcList();
    try {
      const r = await api().SvcOpen(tab.id);
      if (SV.tab !== tab) return;
      SV.list = r.services || [];
      SV.init = r.init;
      SV.journal = !!r.journal;
      $('svc-sub').textContent = `${tab.state.target} · ${INIT_NAME[r.init] || r.init}`;
      if (SV.sel) renderSvcMain();
      svcStatus('');
    } catch (e) {
      if (SV.tab !== tab) return;
      if (/^đã huỷ$/i.test(errText(e))) {
        $('svc-dialog').close();
        return;
      }
      svcStatus(errText(e), true);
    } finally {
      SV.busy = false;
      if (SV.tab === tab) {
        $('svc-reload').disabled = false;
        renderSvcList();
      }
    }
  }

  function svcShown() {
    const q = SV.find.trim().toLowerCase();
    const f = SV.filter;
    return SV.list.filter((s) => (!q || s.name.toLowerCase().includes(q) || (s.description || '').toLowerCase().includes(q))
      && (!f || (f === 'running' && s.active === 'active') || (f === 'failed' && s.active === 'failed')
        || (f === 'stopped' && s.active === 'inactive') || (f === 'enabled' && s.enabled === 'enabled')));
  }

  function renderSvcList() {
    const shown = svcShown();
    const items = shown.map((s) => h('div', {
      class: 'net-item svc-item' + (s.name === SV.sel ? ' sel' : ''), role: 'option', 'data-name': s.name,
      'aria-selected': s.name === SV.sel ? 'true' : 'false', onclick: () => selectSvc(s.name),
    },
    h('span', { class: 'dot ' + svcState(s) }),
    h('span', { class: 'net-name', text: svcShort(s.name), title: s.name }),
    h('span', { class: 'net-kind', text: svcWord(s) }),
    s.description ? h('span', { class: 'net-ips', text: s.description, title: s.description }) : null));
    if (!items.length) items.push(h('div', { class: 'net-empty', text: SV.busy ? 'Đang đọc…' : SV.list.length ? 'Không có service nào khớp.' : '' }));
    $('svc-list').replaceChildren(...items);
    const failed = SV.list.filter((s) => s.active === 'failed').length;
    $('svc-count').textContent = SV.list.length
      ? `${shown.length === SV.list.length ? '' : shown.length + ' / '}${SV.list.length} service` + (failed ? ` · ${failed} lỗi` : '') : '';
  }

  function selectSvc(name) {
    if (!SV.tab) return;
    stopFollow();
    Object.assign(SV, { sel: name, detail: null, detailErr: '', log: [], cursor: '', logErr: '', view: 'log' });
    renderSvcList();
    renderSvcMain();
    loadDetail();
    loadLog();
  }

  async function loadDetail() {
    const tab = SV.tab;
    const name = SV.sel;
    try {
      const d = await api().SvcDetail(tab.id, name);
      if (SV.tab !== tab || SV.sel !== name) return;
      setDetail(d);
    } catch (e) {
      if (SV.tab !== tab || SV.sel !== name) return;
      SV.detailErr = errText(e);
      renderSvcHead();
    }
  }

  // setDetail shows d, and keeps the list's row in step with it.
  function setDetail(d) {
    SV.detail = d;
    SV.detailErr = '';
    const row = SV.list.find((s) => s.name === d.name);
    if (row) Object.assign(row, { active: d.active, sub: d.sub, enabled: d.enabled, load: d.load });
    renderSvcList();
    renderSvcHead();
    if (SV.view === 'unit') renderSvcView();
  }

  function renderSvcMain() {
    const main = $('svc-main');
    if (!SV.sel) {
      main.replaceChildren(h('div', { class: 'net-empty', text: SV.busy ? '' : 'Chọn một service để xem trạng thái và log.' }));
      return;
    }
    const sel = (opts, value, onChange, label) => {
      const s = h('select', { class: 'input', 'aria-label': label, onchange: (e) => onChange(e.target.value) },
        opts.map(([v, t]) => h('option', { value: v, text: t })));
      s.value = String(value);
      return s;
    };
    const tabBtn = (v, text) => h('button', { class: 'svc-tab' + (SV.view === v ? ' on' : ''), type: 'button', 'data-view': v, onclick: () => {
      SV.view = v;
      for (const b of main.querySelectorAll('.svc-tab')) b.classList.toggle('on', b.dataset.view === v);
      main.querySelector('.svc-logbar').hidden = v !== 'log';
      renderSvcView();
    } }, text);
    const follow = h('label', { class: 'svc-follow' }, h('input', { type: 'checkbox', id: 'svc-follow', onchange: (e) => (e.target.checked ? startFollow() : stopFollow()) }), 'Theo dõi');
    main.replaceChildren(
      h('div', { class: 'svc-head', id: 'svc-head' }),
      h('div', { class: 'svc-tabs' }, tabBtn('log', 'Log'), tabBtn('unit', 'Unit file')),
      h('div', { class: 'svc-logbar' },
        sel([[200, '200 dòng cuối'], [1000, '1000 dòng cuối'], [5000, '5000 dòng cuối']], SV.q.lines, (v) => { SV.q.lines = +v; loadLog(); }, 'Số dòng'),
        sel([['', 'Mọi mức'], ['warning', 'Cảnh báo trở lên'], ['err', 'Chỉ lỗi']], SV.q.priority, (v) => { SV.q.priority = v; loadLog(); }, 'Mức log'),
        SV.journal ?         sel([['', 'Mọi lúc'], ['1h', '1 giờ qua'], ['24h', '24 giờ qua'], ['today', 'Hôm nay'], ['boot', 'Từ lần khởi động này']], SV.q.since, (v) => { SV.q.since = v; loadLog(); }, 'Khoảng thời gian') : null,
        h('input', { class: 'input svc-logfind', type: 'search', placeholder: 'Lọc dòng…', spellcheck: 'false', value: SV.logFind,
          oninput: (e) => { SV.logFind = e.target.value; renderSvcView(); } }),
        follow,
        h('button', { class: 'btn btn-ghost btn-square', type: 'button', title: 'Chép các dòng đang hiện', 'aria-label': 'Chép', id: 'svc-copy', onclick: copyLog }, icon('i-copy')),
        h('button', { class: 'btn btn-ghost btn-square', type: 'button', title: 'Lưu log ra file', 'aria-label': 'Lưu', id: 'svc-save', onclick: saveLog }, icon('i-download'))),
      h('div', { class: 'svc-source', id: 'svc-source' }),
      h('div', { class: 'svc-view', id: 'svc-view' }));
    renderSvcHead();
    renderSvcView();
  }

  function renderSvcHead() {
    const head = $('svc-head');
    if (!head) return;
    const d = SV.detail;
    const row = SV.list.find((s) => s.name === SV.sel) || { name: SV.sel };
    const s = d || row;
    const st = s.active ? svcState(s) : '';
    const tag = (text, cls) => h('span', { class: 'net-tag ' + (cls || ''), text });
    const btn = (a, danger) => h('button', { class: 'btn' + (danger ? ' svc-danger' : ''), type: 'button', 'data-action': a,
      disabled: !!SV.acting || !d, onclick: () => svcAction(a) }, SV.acting === a ? SVC_ACTIONS[a] + '…' : SVC_ACTIONS[a]);
    const buttons = [];
    if (d && d.load !== 'masked') {
      if (d.active === 'unknown') buttons.push(btn('start'), btn('restart'), btn('stop', true));
      else if (d.active === 'active' || d.active === 'reloading') buttons.push(btn('restart'), btn('reload'), btn('stop', true));
      else buttons.push(btn('start'), ...(d.active === 'failed' ? [btn('restart')] : []));
      if (d.enabled === 'enabled') buttons.push(btn('disable', true));
      else if (d.enabled === 'disabled') buttons.push(btn('enable'));
    }
    const facts = [];
    if (d) {
      if (d.pid) facts.push(`PID ${d.pid}`);
      if (d.memory >= 0) facts.push(`RAM ${fmtSize(d.memory)}`);
      if (d.tasks >= 0) facts.push(`${d.tasks} task`);
      if (d.since) facts.push(`từ ${d.since}`);
      if (d.restarts) facts.push(`đã tự khởi động lại ${d.restarts} lần`);
      if (d.result && d.result !== 'success') facts.push(`kết quả lần trước: ${d.result}`);
    }
    head.replaceChildren(...[
      h('h3', null, h('span', { class: 'dot ' + st }), h('span', { class: 'mono', text: s.name }),
        s.active ? tag(svcWord(s), st === 'failed' ? 'bad' : st === 'running' ? 'good' : '') : null,
        s.enabled ? tag(s.enabled === 'enabled' ? 'tự bật khi khởi động' : s.enabled) : null),
      s.description ? h('p', { class: 'net-info', text: s.description }) : null,
      facts.length ? h('p', { class: 'net-info' }, facts.map((f) => h('span', { text: f }))) : null,
      d && d.path ? h('p', { class: 'net-info mono', text: d.path }) : null,
      d && d.status ? h('pre', { class: 'svc-status', text: d.status }) : null,
      d && d.load === 'masked' ? h('p', { class: 'net-msg', text: 'Service bị mask: không start được cho tới khi unmask.' }) : null,
      SV.detailErr ? h('p', { class: 'net-warn', text: SV.detailErr }) : null,
      buttons.length ? h('div', { class: 'svc-actions' }, buttons) : null].filter(Boolean));
  }

  const LOG_ERR = /\b(error|err|errors|fail|failed|failure|fatal|crit|critical|panic|denied|refused|segfault|oom|killed)\b/i;
  const LOG_WARN = /\b(warn|warning|deprecated|timeout|timed out)\b/i;
  const logLine = (l) => h('div', { class: LOG_ERR.test(l) ? 'e' : LOG_WARN.test(l) ? 'w' : null, text: l });
  const logShown = (lines) => {
    const q = SV.logFind.trim().toLowerCase();
    return q ? lines.filter((l) => l.toLowerCase().includes(q)) : lines;
  };

  function renderSvcView() {
    const v = $('svc-view');
    if (!v) return;
    const src = $('svc-source');
    if (src) src.textContent = SV.view !== 'log' || !SV.source ? ''
      : 'Nguồn: ' + (SV.source === 'journal' ? 'journal (systemd)' : SV.source === 'none' ? 'không tìm thấy file log nào của service này' : SV.source);
    if (SV.view === 'unit') {
      const d = SV.detail;
      v.replaceChildren(h('pre', { class: 'svc-pre svc-unit', text: d ? d.unit || '(không có)' : SV.detailErr || 'Đang đọc…' }));
      return;
    }
    const lines = logShown(SV.log);
    const pre = h('div', { class: 'svc-pre svc-log', id: 'svc-log', tabindex: '0' });
    if (SV.logErr) pre.append(h('div', { class: 'e', text: SV.logErr }));
    else if (!lines.length) pre.append(h('div', { class: 'dim', text: SV.logBusy ? 'Đang đọc log…' : SV.log.length ? 'Không có dòng nào khớp.' : 'Không có log nào.' }));
    else pre.append(...lines.map(logLine));
    v.replaceChildren(pre);
    pre.scrollTop = pre.scrollHeight;
  }

  function logQuery(cursor) {
    return { unit: SV.sel, lines: SV.q.lines, priority: SV.q.priority, since: SV.q.since, cursor: cursor || '' };
  }

  async function loadLog() {
    const tab = SV.tab;
    const gen = ++SV.logGen;
    SV.logBusy = true;
    SV.logErr = '';
    SV.log = [];
    if (SV.view === 'log') renderSvcView();
    try {
      const l = await api().SvcLog(tab.id, logQuery());
      if (SV.logGen !== gen || SV.tab !== tab) return;
      SV.log = l.lines || [];
      SV.cursor = l.cursor || '';
      SV.source = l.source || '';
    } catch (e) {
      if (SV.logGen !== gen || SV.tab !== tab) return;
      SV.logErr = errText(e);
    } finally {
      if (SV.logGen === gen && SV.tab === tab) {
        SV.logBusy = false;
        if (SV.view === 'log') renderSvcView();
      }
    }
  }

  function startFollow() {
    SV.follow = ++SV.followGen;
    clearTimeout(SV.timer);
    SV.timer = setTimeout(() => pollLog(SV.follow), 1000);
  }

  function stopFollow() {
    SV.follow = 0;
    clearTimeout(SV.timer);
    const cb = $('svc-follow');
    if (cb) cb.checked = false;
  }

  // pollLog adds what the journal got since the last read. fg is the
  // following it belongs to: ticking the box again starts a new one.
  async function pollLog(fg) {
    const tab = SV.tab;
    if (SV.follow !== fg || !tab) return;
    const gen = SV.logGen;
    const had = SV.cursor;
    if (!SV.logBusy) {
      try {
        const l = await api().SvcLog(tab.id, logQuery(had));
        if (SV.follow !== fg || SV.tab !== tab) return;
        if (SV.logGen === gen) { // not read anew meanwhile
          const add = l.lines || [];
          if (l.cursor) SV.cursor = l.cursor;
          if (!had) {
            SV.log = add; // nothing to follow from: the latest lines
            if (SV.view === 'log') renderSvcView();
          } else if (add.length) {
            SV.log.push(...add);
            if (SV.log.length > LOG_KEEP) SV.log.splice(0, SV.log.length - LOG_KEEP);
            appendLog(add);
          }
        }
      } catch (e) {
        if (SV.follow !== fg || SV.tab !== tab) return;
        svcStatus('Theo dõi log dừng: ' + errText(e), true);
        stopFollow();
        return;
      }
    }
    if (SV.follow === fg && SV.tab === tab) SV.timer = setTimeout(() => pollLog(fg), 2000);
  }

  function appendLog(add) {
    const pre = $('svc-log');
    if (!pre || SV.view !== 'log') return;
    const atEnd = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
    const lines = logShown(add);
    if (!lines.length) return;
    if (pre.firstChild && pre.firstChild.classList.contains('dim')) pre.replaceChildren();
    pre.append(...lines.map(logLine));
    while (pre.childElementCount > LOG_KEEP) pre.firstChild.remove();
    if (atEnd) pre.scrollTop = pre.scrollHeight;
  }

  async function copyLog() {
    const text = logShown(SV.log).join('\n');
    if (!text) return;
    try {
      if ((await rt().ClipboardSetText(text)) === false) throw new Error('clipboard');
      toast(`Đã chép ${logShown(SV.log).length} dòng log.`);
    } catch {
      toast('Không chép được vào clipboard.', true);
    }
  }

  async function saveLog() {
    const text = logShown(SV.log).join('\n');
    if (!text) return;
    const t = new Date();
    const p = (n) => String(n).padStart(2, '0');
    const name = `${svcShort(SV.sel)}-${t.getFullYear()}${p(t.getMonth() + 1)}${p(t.getDate())}-${p(t.getHours())}${p(t.getMinutes())}.log`;
    try {
      const path = await api().SaveText(name, text + '\n');
      if (path) toast('Đã lưu log vào ' + path);
    } catch (e) {
      toast(errText(e), true);
    }
  }

  async function svcAction(action) {
    const tab = SV.tab;
    const name = SV.sel;
    if (!tab || !name || SV.acting) return;
    const risk = svcRisk(name, action);
    const msg = `Chạy "systemctl ${action} ${name}" trên ${tab.state.target}.` + (risk ? '\n\n' + risk : '');
    const danger = !!risk || action === 'stop' || action === 'disable';
    if (!(await confirmDialog(`${SVC_ACTIONS[action]} ${svcShort(name)}?`, msg, SVC_ACTIONS[action], danger))) return;
    if (SV.tab !== tab || SV.sel !== name) return;
    SV.acting = action;
    renderSvcHead();
    svcStatus(`Đang ${SVC_DOING[action]} ${name}…`);
    try {
      const r = await api().SvcAction(tab.id, action, name);
      if (SV.tab !== tab) return;
      if (r.ok) svcStatus(`Đã ${SVC_DOING[action]} ${name}.`);
      else svcStatus(`systemctl ${action} ${name} lỗi: ${r.output || 'không rõ lý do'}`, true);
      if (r.detail && r.detail.name && SV.sel === name) setDetail(r.detail);
      if (SV.sel === name && !SV.follow) loadLog(); // the journal tells what happened
    } catch (e) {
      if (SV.tab === tab) svcStatus(errText(e), true);
    } finally {
      SV.acting = '';
      if (SV.tab === tab) renderSvcHead();
    }
  }

  function bindTools() {
    $('side-tab-tools').addEventListener('click', () => toggleTools(true));
    $('tool-net').addEventListener('click', () => openTool('net-dialog', openNet));
    $('tool-health').addEventListener('click', () => openTool('health-dialog', openHealth));
    $('health-reload').addEventListener('click', loadHealth);
    $('health-auto').addEventListener('change', (e) => {
      clearTimeout(HL.timer);
      if (e.target.checked) loadHealth();
    });
    $('tool-svc').addEventListener('click', () => openTool('svc-dialog', () => openSvc('')));
    $('svc-reload').addEventListener('click', loadSvcList);
    $('svc-search').addEventListener('input', (e) => { SV.find = e.target.value; renderSvcList(); });
    $('svc-filter').addEventListener('change', (e) => { SV.filter = e.target.value; renderSvcList(); });
    $('net-reload').addEventListener('click', () => {
      if (!dirtyNames().length) return loadNet();
      confirmDialog('Đọc lại cấu hình?', 'Các thay đổi chưa áp dụng sẽ mất.', 'Đọc lại', true).then((ok) => ok && loadNet());
    });
    $('net-reset').addEventListener('click', () => { if (N.info) setNetInfo(N.info); });
    $('net-apply').addEventListener('click', applyNet);
    $('net-show-all').addEventListener('change', (e) => { N.showAll = e.target.checked; renderNet(); });
    for (const b of $('net-dialog').querySelectorAll('[data-add]')) b.addEventListener('click', () => addVirtual(b.dataset.add));
    $('net-form').addEventListener('submit', (e) => { if (e.submitter && e.submitter.value === 'close') closeNetAsk(e); });
    $('net-dialog').addEventListener('cancel', closeNetAsk);
  }

  // ------------------------------------------------------------------ disks
  // Disks, partitions, LVM and RAID, on the root shell the other tools use
  // (desktop/disk.go). Go reads the layout and works out every grow plan;
  // here it is laid out, and a plan's steps run one at a time once the
  // person has read them.
  const DK = { tab: null, data: null, sel: '', busy: false, grow: null };
  const DK_KIND = { disk: 'Disk', part: 'Phân vùng', loop: 'Loop', lvm: 'LV', dm: 'Device-mapper', md: 'RAID' };

  const dkL = (v) => v || [];
  const dkBlock = (name) => dkL(DK.data && DK.data.blocks).find((b) => b.name === name);
  const dkVG = (name) => dkL(DK.data && DK.data.vgs).find((v) => v.name === name);
  // Loop devices that hold only snaps and disc images clutter the list.
  const dkHidden = (b) => b.kind === 'loop' && (b.ro || /^(squashfs|iso9660)$/.test(b.fs_type || '')) && !dkL(b.holders).length;
  const dkParts = (d) => dkL(DK.data.blocks).filter((b) => b.kind === 'part' && b.parent === d.name).sort((a, b) => a.number - b.number);
  // What a device can grow: the planner says why not when it cannot.
  const dkGrowable = (b) => !b.ro && (b.kind === 'lvm' || b.kind === 'part' || !!b.vg ||
    ((b.kind === 'disk' || b.kind === 'loop') && !!b.fs_type && !dkL(b.holders).length));

  function diskStatus(text, err) {
    $('disk-status').textContent = text;
    $('disk-status').classList.toggle('err', !!err);
  }

  async function openDisk() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    Object.assign(DK, { tab, data: null, sel: '', busy: false, grow: null });
    $('disk-sub').textContent = tab.state.target;
    diskStatus('');
    $('disk-list').replaceChildren();
    $('disk-main').replaceChildren(h('div', { class: 'net-empty', text: 'Đang đọc…' }));
    const d = $('disk-dialog');
    d.returnValue = '';
    showToolWin(d);
    $('disk-list').focus();
    closed(d).then(() => {
      if (DK.tab === tab) DK.tab = null;
      api().DiskClose(tab.id);
    });
    await loadDisk();
  }

  // loadDisk reads the layout, through how() when given (a rescan).
  async function loadDisk(how, doing) {
    const tab = DK.tab;
    if (!tab || DK.busy) return null;
    DK.busy = true;
    $('disk-reload').disabled = $('disk-scan').disabled = true;
    diskStatus(doing || 'Đang đọc…');
    try {
      const x = await (how ? how() : api().DiskOpen(tab.id));
      if (DK.tab !== tab) return null;
      DK.data = x;
      if (!diskKnown(DK.sel)) DK.sel = '';
      if (!DK.sel) DK.sel = diskFirst();
      renderDisk();
      diskStatus('');
      return x;
    } catch (e) {
      if (DK.tab !== tab) return null;
      if (!DK.data && /^đã huỷ$/i.test(errText(e))) {
        $('disk-dialog').close();
        return null;
      }
      diskStatus(errText(e), true);
      if (!DK.data) $('disk-main').replaceChildren(h('div', { class: 'net-empty', text: errText(e) }));
      return null;
    } finally {
      DK.busy = false;
      if (DK.tab === tab) $('disk-reload').disabled = $('disk-scan').disabled = false;
    }
  }

  function diskKnown(key) {
    if (!key || !DK.data) return false;
    const [k, n] = [key.slice(0, key.indexOf(':')), key.slice(key.indexOf(':') + 1)];
    if (k === 'b') return !!dkBlock(n);
    if (k === 'vg') return !!dkVG(n);
    if (key === 'x:mdstat') return !!DK.data.mdstat;
    return key === 'x:fstab';
  }

  // The disk holding / first, else the first disk.
  function diskFirst() {
    const top = diskTops();
    const root = dkL(DK.data.blocks).find((b) => dkL(b.mounts).includes('/'));
    return 'b:' + ((root && root.name) || (top[0] && top[0].name) || '');
  }

  // The list's top level: disks, RAID, loops worth showing, and
  // device-mapper devices that are not LVs.
  const diskTops = () => dkL(DK.data.blocks).filter((b) => (b.kind === 'disk' || b.kind === 'md' || b.kind === 'dm' || b.kind === 'loop') && !dkHidden(b));

  function blockSub(b) {
    if (b.vg && b.kind !== 'lvm') return 'PV · VG ' + b.vg;
    const used = dkL(b.holders).map(dkBlock).filter((x) => x && x.kind !== 'part');
    if (used.length && !b.fs_type) return 'dùng cho ' + used.map((x) => x.dm_name || x.name).join(', ');
    const out = [];
    if (b.swap) out.push('swap đang dùng');
    else if (b.fs_type) out.push(b.fs_type);
    if (dkL(b.mounts).length) out.push(b.mounts[0]);
    if (!out.length && (b.kind === 'disk' || b.kind === 'loop' || b.kind === 'md')) {
      const n = dkParts(b).length;
      if (n) out.push(n + ' phân vùng');
    }
    return out.join(' · ') || 'trống';
  }

  function diskRow(key, name, size, sub, depth, tags) {
    const sel = key === DK.sel;
    return h('button', {
      type: 'button', class: 'net-item dk-item' + (sel ? ' sel' : '') + (depth ? ' dk-child' : ''), role: 'option',
      'data-key': key, 'aria-selected': sel ? 'true' : 'false', onclick: () => selectDisk(key),
    },
    h('span', { class: 'net-name', text: name }),
    h('span', { class: 'dk-size', text: size }),
    h('span', { class: 'net-ips', text: sub }),
    tags && tags.length ? h('span', { class: 'net-tags' }, tags.map(([t, c]) => h('span', { class: 'net-tag ' + (c || ''), text: t }))) : null);
  }

  function useTag(b) {
    if (!b.fs_size || !b.mounts) return null;
    const p = usedPct({ used: b.fs_used, avail: b.fs_avail });
    return p >= 80 ? [p + '% đầy', p >= 90 ? 'bad' : 'ssh'] : null;
  }

  function renderDiskList() {
    const x = DK.data;
    if (!x) return;
    const rows = [h('div', { class: 'dk-group', text: 'Ổ đĩa' })];
    const tops = diskTops();
    for (const d of tops) {
      const tags = [];
      if (d.ro) tags.push(['chỉ đọc']);
      if (d.kind === 'md' && d.md_degraded > 0) tags.push(['thiếu đĩa', 'bad']);
      if (d.free_end > 0) tags.push(['trống ' + fmtSize(d.free_end), 'new']);
      const u = useTag(d);
      if (u) tags.push(u);
      rows.push(diskRow('b:' + d.name, d.name, fmtSize(d.size), [DK_KIND[d.kind], blockSub(d)].filter(Boolean).join(' · '), 0, tags));
      for (const p of dkParts(d)) {
        const pt = [];
        if (p.free_after > 0) pt.push(['phía sau trống ' + fmtSize(p.free_after), 'new']);
        const pu = useTag(p);
        if (pu) pt.push(pu);
        rows.push(diskRow('b:' + p.name, p.name, fmtSize(p.size), blockSub(p), 1, pt));
      }
    }
    if (!tops.length) rows.push(h('div', { class: 'net-empty', text: 'Không thấy disk nào.' }));
    if (dkL(x.vgs).length) {
      rows.push(h('div', { class: 'dk-group', text: 'LVM' }));
      for (const vg of x.vgs) {
        rows.push(diskRow('vg:' + vg.name, vg.name, fmtSize(vg.size), `VG · trống ${fmtSize(vg.free)} · ${dkL(vg.pvs).length} PV`, 0,
          vg.free > 0 ? [['trống ' + fmtSize(vg.free), 'new']] : null));
        for (const lv of dkL(vg.lvs)) {
          const b = lv.block ? dkBlock(lv.block) : null;
          if (!b) {
            rows.push(h('div', { class: 'dk-off', text: `${lv.name} · ${fmtSize(lv.size)} · chưa bật (inactive)` }));
            continue;
          }
          const u = useTag(b);
          rows.push(diskRow('b:' + b.name, lv.name, fmtSize(lv.size), blockSub(b), 1, u ? [u] : null));
        }
      }
    }
    rows.push(h('div', { class: 'dk-group', text: 'Khác' }));
    rows.push(diskRow('x:fstab', '/etc/fstab', '', `${dkL(x.fstab).length} dòng`, 0));
    if (x.mdstat) rows.push(diskRow('x:mdstat', '/proc/mdstat', '', 'RAID phần mềm', 0));
    $('disk-list').replaceChildren(...rows);
  }

  function selectDisk(key) {
    DK.sel = key;
    renderDisk();
  }

  function renderDisk() {
    renderDiskList();
    renderDiskMain();
  }

  const dkTable = (heads, rows) => h('table', { class: 'hl-table' },
    h('thead', null, h('tr', null, heads.map((t) => h('th', { text: t })))), h('tbody', null, rows));
  const dkKV = (pairs) => h('table', { class: 'hl-table dk-kv' }, h('tbody', null,
    pairs.filter((p) => p && p[1] !== '' && p[1] != null).map(([k, v, cls]) => h('tr', null, h('td', { class: 'dim', text: k }), h('td', { class: cls || '', text: v })))));

  function fsUse(b) {
    if (!b.fs_size) return null;
    const p = usedPct({ used: b.fs_used, avail: b.fs_avail });
    const level = lvl(p, 80, 90);
    return h('div', { class: 'dk-use' }, meter(p, level),
      h('span', { class: level === 'ok' ? 'dim' : level, text: `${p}% · đã dùng ${fmtSize(b.fs_used)} / ${fmtSize(b.fs_size)} · còn ${fmtSize(b.fs_avail)}` }));
  }

  // fstabFor finds b's lines in /etc/fstab, by UUID, label or path.
  function fstabFor(b) {
    const names = new Set([b.path, '/dev/' + b.name]);
    if (b.uuid) ['UUID=', '/dev/disk/by-uuid/'].forEach((p) => names.add(p + b.uuid));
    if (b.label) ['LABEL=', '/dev/disk/by-label/'].forEach((p) => names.add(p + b.label));
    if (b.dm_name) names.add('/dev/disk/by-id/dm-name-' + b.dm_name);
    if (b.vg && b.lv) {
      names.add(`/dev/${b.vg}/${b.lv}`);
      names.add(`/dev/mapper/${b.vg.replace(/-/g, '--')}-${b.lv.replace(/-/g, '--')}`);
    }
    return dkL(DK.data.fstab).filter((e) => names.has(e.spec));
  }

  function renderDiskMain() {
    const main = $('disk-main');
    const x = DK.data;
    if (!x) return;
    const key = DK.sel;
    let view;
    if (key.startsWith('b:')) view = blockView(dkBlock(key.slice(2)));
    else if (key.startsWith('vg:')) view = vgView(dkVG(key.slice(3)));
    else if (key === 'x:fstab') {
      view = [h('h3', { text: '/etc/fstab' }), h('p', { class: 'net-info', text: 'Các filesystem tự mount khi khởi động.' }),
        dkL(x.fstab).length
          ? dkTable(['Thiết bị', 'Mount', 'Loại', 'Tuỳ chọn'], x.fstab.map((e) => h('tr', null,
            h('td', { class: 'mono', text: e.spec }), h('td', { class: 'mono', text: e.mount }), h('td', { class: 'dim', text: e.type }), h('td', { class: 'dim', text: e.options }))))
          : h('p', { class: 'dim', text: 'File trống hoặc không đọc được.' })];
    } else if (key === 'x:mdstat') {
      view = [h('h3', { text: '/proc/mdstat' }), h('pre', { class: 'net-diff mono', text: x.mdstat })];
    }
    const notes = [];
    if (!x.lvm && dkL(x.blocks).some((b) => b.kind === 'lvm' || b.fs_type === 'LVM2_member')) {
      notes.push(h('div', { class: 'net-notes', text: 'Server chưa cài lvm2 nên không đọc được VG/LV.' }));
    }
    main.replaceChildren(...notes, ...(view || [h('div', { class: 'net-empty', text: 'Chọn một mục bên trái.' })]));
  }

  function blockView(b) {
    if (!b) return null;
    const head = h('h3', null, b.path, h('span', { class: 'net-tag', text: DK_KIND[b.kind] || b.kind }),
      b.ro ? h('span', { class: 'net-tag', text: 'chỉ đọc' }) : null,
      b.swap ? h('span', { class: 'net-tag ssh', text: 'swap đang dùng' }) : null);
    const info = h('p', { class: 'net-info' },
      h('span', { text: fmtSize(b.size) }),
      b.model ? h('span', { text: b.model }) : null,
      b.kind === 'disk' ? h('span', { text: b.rotational ? 'HDD' : 'SSD' }) : null,
      b.pt_type ? h('span', { text: b.pt_type === 'dos' ? 'bảng phân vùng MBR' : 'bảng phân vùng GPT' }) : null,
      b.kind === 'lvm' ? h('span', { text: `VG ${b.vg} · LV ${b.lv}` }) : null,
      b.kind === 'dm' && b.dm_type ? h('span', { text: b.dm_type === 'CRYPT' ? 'mã hoá LUKS' : b.dm_type }) : null);
    const acts = [];
    if (dkGrowable(b)) {
      acts.push(h('button', { class: 'btn btn-primary', type: 'button', id: 'disk-grow-open', onclick: () => openGrow(b.name) }, 'Nới rộng…'));
    }
    if (b.rescan) {
      acts.push(h('button', { class: 'btn', type: 'button', id: 'disk-rescan', onclick: () => rescanDisk(b.name) }, 'Quét lại dung lượng'));
    }
    const out = [head, info];
    if (acts.length) out.push(h('div', { class: 'svc-actions dk-acts' }, acts));
    if (b.rescan) out.push(h('p', { class: 'net-hint dk-hint', text: 'Vừa tăng dung lượng disk này ở máy ảo (VMware, Proxmox, cloud…)? Bấm "Quét lại dung lượng" để server nhận dung lượng mới, rồi Nới rộng.' }));
    else if (b.kind === 'disk') out.push(h('p', { class: 'net-hint dk-hint', text: 'Disk này tự cập nhật dung lượng khi máy ảo đổi cỡ: bấm Đọc lại. Nếu vẫn như cũ thì cần khởi động lại server.' }));

    if (b.fs_type && b.fs_type !== 'LVM2_member') {
      const tab = fstabFor(b);
      out.push(h('h4', { text: 'Filesystem' }), dkKV([
        ['Loại', b.swap ? 'swap (đang dùng)' : b.fs_type],
        ['Nhãn', b.label || ''],
        ['UUID', b.uuid || '', 'mono'],
        ['Mount', dkL(b.mounts).join(', ') || 'chưa mount', 'mono'],
        ['Trong fstab', tab.length ? tab.map((e) => `${e.mount} (${e.type}, ${e.options || 'defaults'})`).join('; ') : 'không có dòng nào'],
      ]), fsUse(b));
    }
    if (b.kind === 'part') {
      const d = dkBlock(b.parent);
      out.push(h('h4', { text: 'Phân vùng' }), dkKV([
        ['Disk', d ? `${d.path} (${fmtSize(d.size)})` : b.parent, 'mono'],
        ['Số', String(b.number)],
        ['Bắt đầu', fmtSize(b.start)],
        ['Phía sau còn trống', b.free_after > 0 ? fmtSize(b.free_after) + ': nới vào được' : 'không'],
      ]));
    }
    if (b.vg && b.kind !== 'lvm') {
      const vg = dkVG(b.vg);
      const pv = vg && dkL(vg.pvs).find((p) => p.block === b.name);
      if (pv) {
        const grow = pv.dev_size - pv.size - pv.pe_start >= vg.extent;
        out.push(h('h4', { text: 'LVM' }), dkKV([
          ['VG', vg.name, 'mono'],
          ['Cỡ PV', fmtSize(pv.size)],
          ['PV còn trống', fmtSize(pv.free)],
          ['Thiết bị', fmtSize(pv.dev_size) + (grow ? ': lớn hơn PV, nới PV được' : '')],
        ]), h('button', { class: 'btn btn-ghost dk-link', type: 'button', onclick: () => selectDisk('vg:' + vg.name) }, 'Xem VG ' + vg.name));
      }
    }
    if (b.kind === 'lvm') {
      const vg = dkVG(b.vg);
      const lv = vg && dkL(vg.lvs).find((l) => l.name === b.lv);
      out.push(h('h4', { text: 'LVM' }), dkKV([
        ['VG', b.vg, 'mono'],
        ['VG còn trống', vg ? fmtSize(vg.free) : ''],
        ['Loại LV', lv ? lv.segtype : ''],
        ['Thuộc tính', lv ? lv.attr : '', 'mono'],
        ['Nằm trên', dkL(b.slaves).map((s) => (dkBlock(s) || { path: s }).path).join(', '), 'mono'],
      ]), vg ? h('button', { class: 'btn btn-ghost dk-link', type: 'button', onclick: () => selectDisk('vg:' + vg.name) }, 'Xem VG ' + vg.name) : null);
    }
    if (b.kind === 'md') {
      out.push(h('h4', { text: 'RAID' }), dkKV([
        ['Mức', b.md_level || ''],
        ['Trạng thái', b.md_state || ''],
        ['Thiếu đĩa', b.md_degraded > 0 ? String(b.md_degraded) : 'không', b.md_degraded > 0 ? 'err' : ''],
        ['Gồm', dkL(b.slaves).join(', '), 'mono'],
      ]));
    }
    const parts = dkParts(b);
    if (parts.length) {
      const rows = parts.map((p) => h('tr', { class: 'dk-row', onclick: () => selectDisk('b:' + p.name) },
        h('td', { class: 'num', text: p.number }),
        h('td', { class: 'mono', text: p.name }),
        h('td', { class: 'num', text: fmtSize(p.size) }),
        h('td', { class: 'dim', text: blockSub(p) })));
      if (b.free_end > 0) rows.push(h('tr', null, h('td'), h('td', { class: 'dim', text: 'chưa chia' }), h('td', { class: 'num', text: fmtSize(b.free_end) }), h('td', { class: 'dim', text: 'trống ở cuối disk' })));
      out.push(h('h4', { text: 'Phân vùng' }), dkTable(['#', 'Tên', 'Cỡ', 'Dùng cho'], rows));
    }
    const users = dkL(b.holders).map(dkBlock).filter((x) => x && x.kind !== 'part');
    if (users.length) {
      out.push(h('h4', { text: 'Đang được dùng bởi' }), dkTable(['Thiết bị', 'Loại', 'Cỡ'], users.map((u) => h('tr', { class: 'dk-row', onclick: () => selectDisk('b:' + u.name) },
        h('td', { class: 'mono', text: u.path }), h('td', { class: 'dim', text: DK_KIND[u.kind] || u.kind }), h('td', { class: 'num', text: fmtSize(u.size) })))));
    }
    return out;
  }

  function vgView(vg) {
    if (!vg) return null;
    const used = vg.size - vg.free;
    const p = pct(used, vg.size);
    return [
      h('h3', null, 'VG ' + vg.name, h('span', { class: 'net-tag', text: 'LVM' })),
      h('p', { class: 'net-info' }, h('span', { text: fmtSize(vg.size) }), h('span', { text: 'còn trống ' + fmtSize(vg.free) }), h('span', { text: 'extent ' + fmtSize(vg.extent) })),
      h('div', { class: 'dk-use' }, meter(p, 'ok'), h('span', { class: 'dim', text: `${p}% đã cấp cho LV · ${fmtSize(used)} / ${fmtSize(vg.size)}` })),
      h('p', { class: 'net-hint dk-hint', text: 'Muốn LV lớn hơn: chọn LV đó rồi bấm Nới rộng. Nếu VG hết chỗ, công cụ nới PV trước (khi disk bên dưới còn chỗ).' }),
      h('h4', { text: 'Physical volume (PV)' }),
      dkTable(['Thiết bị', 'Cỡ PV', 'Còn trống', 'Thiết bị thật'], dkL(vg.pvs).map((pv) => h('tr', { class: pv.block ? 'dk-row' : '', onclick: pv.block ? () => selectDisk('b:' + pv.block) : null },
        h('td', { class: 'mono', text: pv.path }), h('td', { class: 'num', text: fmtSize(pv.size) }), h('td', { class: 'num', text: fmtSize(pv.free) }),
        h('td', { class: 'num', text: fmtSize(pv.dev_size) })))),
      h('h4', { text: 'Logical volume (LV)' }),
      dkTable(['LV', 'Cỡ', 'Dùng cho'], dkL(vg.lvs).map((lv) => {
        const b = lv.block ? dkBlock(lv.block) : null;
        return h('tr', { class: b ? 'dk-row' : '', onclick: b ? () => selectDisk('b:' + b.name) : null },
          h('td', { class: 'mono', text: lv.name }), h('td', { class: 'num', text: fmtSize(lv.size) }), h('td', { class: 'dim', text: b ? blockSub(b) : 'chưa bật (inactive)' }));
      })),
    ];
  }

  async function rescanDisk(name) {
    const tab = DK.tab;
    const before = dkBlock(name);
    const x = await loadDisk(() => api().DiskRescan(tab.id, name), 'Đang quét lại dung lượng…');
    const after = x && dkBlock(name);
    if (!before || !after) return;
    diskStatus(after.size !== before.size ? `${after.path}: ${fmtSize(before.size)} → ${fmtSize(after.size)}` : `${after.path} vẫn ${fmtSize(after.size)}: dung lượng chưa đổi.`);
  }

  async function scanNewDisks() {
    const tab = DK.tab;
    if (!tab || !DK.data) return;
    const had = new Set(diskTops().map((b) => b.name));
    const x = await loadDisk(() => api().DiskRescan(tab.id, ''), 'Đang tìm disk mới…');
    if (!x) return;
    const added = diskTops().filter((b) => !had.has(b.name)).map((b) => b.name);
    diskStatus(added.length ? 'Thấy disk mới: ' + added.join(', ') : 'Không thấy disk mới.');
  }

  // ----------------------------------------------------------- grow dialog
  function growStatus(text, err) {
    $('disk-grow-status').textContent = text;
    $('disk-grow-status').classList.toggle('err', !!err);
  }

  async function openGrow(name) {
    const tab = DK.tab;
    if (!tab) return;
    const b = dkBlock(name);
    const g = { name, plan: null, err: '', mode: 'all', gib: '', max: 0, amount: false, seq: 0, busy: false, running: false, done: false, cur: -1, results: [] };
    DK.grow = g;
    $('disk-grow-title').textContent = 'Nới rộng ' + (b ? b.path : name);
    $('disk-grow-sub').textContent = tab.state.target;
    growStatus('');
    renderGrow();
    const d = $('disk-grow');
    d.returnValue = '';
    d.showModal();
    closed(d).then(() => { if (DK.grow === g) DK.grow = null; });
    await planGrow();
  }

  async function planGrow() {
    const g = DK.grow;
    const tab = DK.tab;
    if (!g || !tab || g.running || g.done) return;
    let mib = 0;
    if (g.mode === 'some') {
      const v = parseFloat(String(g.gib).replace(',', '.'));
      if (!(v > 0)) {
        g.plan = null;
        g.err = 'Nhập số GB muốn thêm.';
        renderGrow();
        return;
      }
      mib = Math.round(v * 1024);
    }
    const seq = ++g.seq;
    g.busy = true;
    growStatus('Đang lập kế hoạch…');
    renderGrow();
    try {
      const p = await api().DiskPlan(tab.id, g.name, mib);
      if (DK.grow !== g || seq !== g.seq) return;
      g.plan = p;
      g.err = '';
      if (p.amount && !g.amount) Object.assign(g, { amount: true, max: p.max });
    } catch (e) {
      if (DK.grow !== g || seq !== g.seq) return;
      g.plan = null;
      g.err = errText(e);
    } finally {
      if (DK.grow === g && seq === g.seq) {
        g.busy = false;
        growStatus('');
        renderGrow();
      }
    }
  }

  function renderGrow() {
    const g = DK.grow;
    if (!g) return;
    const p = g.plan;
    const locked = g.running || g.done;
    const body = [];
    if (g.amount) {
      const pick = (mode) => () => {
        g.mode = mode;
        if (mode === 'all') planGrow();
        else {
          renderGrow();
          $('disk-grow-gib').focus();
        }
      };
      body.push(h('div', { class: 'dk-amount' },
        h('label', null, h('input', { type: 'radio', name: 'dk-amt', value: 'all', checked: g.mode === 'all', disabled: locked, onchange: pick('all') }),
          ` Toàn bộ chỗ trống (${fmtSize(g.max)})`),
        h('label', null, h('input', { type: 'radio', name: 'dk-amt', value: 'some', checked: g.mode === 'some', disabled: locked, onchange: pick('some') }), ' Thêm ',
          h('input', {
            class: 'input dk-gib', id: 'disk-grow-gib', type: 'text', inputmode: 'decimal', value: g.gib, disabled: locked || g.mode !== 'some',
            oninput: (e) => { g.gib = e.target.value; },
            onchange: () => planGrow(),
            onkeydown: (e) => { if (e.key === 'Enter') { e.preventDefault(); planGrow(); } },
          }), ' GB')));
    }
    if (g.err) body.push(h('div', { class: 'net-warn', text: g.err }));
    else if (!p) body.push(h('div', { class: 'net-empty', text: 'Đang lập kế hoạch…' }));
    if (p && !g.err) {
      body.push(h('p', { class: 'dk-sum' }, `${p.what}: ${fmtSize(p.size)} → khoảng `, h('b', { text: fmtSize(p.size + p.gain) }), ` (thêm ${fmtSize(p.gain)}).`));
      for (const n of dkL(p.notes)) body.push(h('div', { class: 'net-notes dk-note', text: n }));
      body.push(h('ol', { class: 'dk-steps' }, dkL(p.steps).map((s, i) => {
        const r = g.results[i];
        const state = r ? (r.ok ? 'ok' : 'fail') : g.running && i === g.cur ? 'run' : g.done ? 'skip' : '';
        const mark = { ok: '✓', fail: '✗', run: '…', skip: '–' }[state] || String(i + 1);
        return h('li', { class: 'dk-step ' + state },
          h('span', { class: 'dk-mark', text: mark }),
          h('div', { class: 'dk-step-b' },
            h('div', { class: 'dk-step-t', text: s.title }),
            h('code', { class: 'dk-cmd mono', text: s.cmd }),
            r && r.output ? h('pre', { class: 'dk-out mono', text: r.output }) : null));
      })));
      if (!locked) {
        body.push(h('p', { class: 'dk-safe', text: 'Các lệnh chạy bằng quyền root trên server, lần lượt từng lệnh; lệnh nào lỗi thì dừng ở đó. Không cần unmount, không xoá dữ liệu. Nên có bản sao lưu hoặc snapshot máy ảo trước khi đụng tới ổ đĩa.' }));
      }
    }
    $('disk-grow-body').replaceChildren(...body);
    const n = p && !g.err ? dkL(p.steps).length : 0;
    const run = $('disk-grow-run');
    run.textContent = g.done ? 'Đóng' : g.running ? 'Đang chạy…' : n ? `Chạy ${n} lệnh` : 'Thực hiện';
    run.disabled = !g.done && (g.busy || g.running || !n);
    $('disk-grow-cancel').hidden = g.done;
    $('disk-grow-cancel').disabled = g.running;
  }

  async function runGrow() {
    const g = DK.grow;
    const tab = DK.tab;
    if (!g || !tab) return;
    if (g.done) {
      $('disk-grow').close();
      return;
    }
    const p = g.plan;
    if (!p || g.running || g.busy) return;
    g.running = true;
    g.results = [];
    let ok = true;
    for (let i = 0; i < p.steps.length; i++) {
      g.cur = i;
      renderGrow();
      growStatus(`Đang chạy lệnh ${i + 1}/${p.steps.length}…`);
      let r;
      try {
        r = await api().DiskStep(tab.id, p.id, i);
      } catch (e) {
        r = { ok: false, output: errText(e), last: true };
      }
      if (DK.grow !== g) return;
      g.results[i] = r;
      if (!r.ok) {
        ok = false;
        break;
      }
    }
    Object.assign(g, { running: false, done: true, cur: -1 });
    renderGrow();
    growStatus(ok ? 'Xong.' : 'Đã dừng ở lệnh lỗi; các lệnh trước đó đã chạy xong.', !ok);
    const x = await loadDisk();
    const b = x && dkBlock(g.name);
    if (ok && b && DK.grow === g) growStatus(`Xong: ${b.path} giờ ${fmtSize(b.size)}${b.fs_size ? ', filesystem ' + fmtSize(b.fs_size) : ''}.`);
  }

  function bindDisk() {
    $('tool-disk').addEventListener('click', () => openTool('disk-dialog', openDisk));
    $('disk-reload').addEventListener('click', () => loadDisk());
    $('disk-scan').addEventListener('click', scanNewDisks);
    $('disk-grow-run').addEventListener('click', runGrow);
    // Running steps cannot be left half seen.
    $('disk-grow').addEventListener('cancel', (e) => { if (DK.grow && DK.grow.running) e.preventDefault(); });
    $('disk-dialog').addEventListener('cancel', (e) => { if (DK.grow && DK.grow.running) e.preventDefault(); });
  }

  // -------------------------------------------------------- hostname & time
  // Names, time zone, clock and NTP, on the root shell the other tools use
  // (desktop/timehost.go). Each change goes to Go, which reads the server
  // again, builds the checked script and reads the state after it.
  const TM = { tab: null, x: null, at: 0, busy: false, timer: 0, out: '' };
  const NTP_NAME = { chrony: 'chrony', timesyncd: 'systemd-timesyncd', ntpd: 'ntpd', busybox: 'ntpd (BusyBox)', openntpd: 'OpenNTPD' };

  function timeStatus(text, err) {
    $('time-status').textContent = text;
    $('time-status').classList.toggle('err', !!err);
  }

  async function openTime() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    Object.assign(TM, { tab, x: null, busy: false, out: '' });
    $('time-sub').textContent = tab.state.target;
    timeStatus('');
    $('time-body').replaceChildren(h('div', { class: 'net-empty', text: 'Đang đọc…' }));
    const d = $('time-dialog');
    d.returnValue = '';
    showToolWin(d);
    closed(d).then(() => {
      clearInterval(TM.timer);
      if (TM.tab === tab) TM.tab = null;
      api().TimeClose(tab.id);
    });
    clearInterval(TM.timer);
    TM.timer = setInterval(tickTime, 1000);
    await loadTime();
  }

  async function loadTime() {
    const tab = TM.tab;
    if (!tab || TM.busy) return;
    TM.busy = true;
    $('time-reload').disabled = true;
    timeStatus('Đang đọc…');
    try {
      const x = await api().TimeOpen(tab.id);
      if (TM.tab !== tab) return;
      setTime(x);
      timeStatus('');
    } catch (e) {
      if (TM.tab !== tab) return;
      timeStatus(errText(e), true);
      if (!TM.x) $('time-body').replaceChildren(h('div', { class: 'net-empty', text: errText(e) }));
    } finally {
      if (TM.tab === tab) {
        TM.busy = false;
        $('time-reload').disabled = false;
        if (TM.x) renderTime();
      }
    }
  }

  function setTime(x) {
    TM.x = x;
    TM.at = Date.now();
    renderTime();
  }

  // fmtClock shows unix seconds in zone (the server's when it names one
  // this computer knows).
  function fmtClock(sec, zone) {
    const o = { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false };
    try {
      return new Date(sec * 1000).toLocaleString('sv-SE', Object.assign({ timeZone: zone || 'UTC' }, o));
    } catch (_) {
      return new Date(sec * 1000).toLocaleString('sv-SE', Object.assign({ timeZone: 'UTC' }, o)) + ' UTC';
    }
  }

  function fmtSkew(s) {
    const a = Math.abs(s);
    if (a < 2) return 'khớp với máy này';
    const t = a < 120 ? a + ' giây' : a < 7200 ? Math.round(a / 60) + ' phút' : a < 172800 ? Math.round(a / 3600) + ' giờ' : Math.round(a / 86400) + ' ngày';
    return (s > 0 ? 'nhanh hơn' : 'chậm hơn') + ' máy này ' + t;
  }

  function tickTime() {
    const x = TM.x;
    if (!x || !TM.tab) return;
    const sec = x.now + Math.floor((Date.now() - TM.at) / 1000);
    const a = $('tm-server');
    const b = $('tm-laptop');
    if (a) a.textContent = fmtClock(sec, x.timezone);
    if (b) b.textContent = fmtClock(Math.floor(Date.now() / 1000), Intl.DateTimeFormat().resolvedOptions().timeZone);
  }

  const tmRow = (k, ...v) => h('tr', null, h('td', { class: 'dim', text: k }), h('td', null, ...v));
  const tmWarn = (level, text) => h('div', { class: 'hl-warn ' + level, text });

  function renderTime() {
    const x = TM.x;
    if (!x) return;
    const busy = TM.busy;
    const host = h('div', { class: 'hl-card tm-card' }, h('div', { class: 'hl-card-t', text: 'Tên máy' }));
    host.append(h('div', { class: 'hl-big mono', text: x.hostname || '?' }));
    const ht = h('table', { class: 'hl-table' });
    if (x.static && x.static !== x.hostname) ht.append(tmRow('Trong /etc/hostname', h('span', { class: 'mono', text: x.static })));
    if (x.fqdn) ht.append(tmRow('Tên đầy đủ', h('span', { class: 'mono', text: x.fqdn })));
    if (x.pretty) ht.append(tmRow('Tên hiển thị', x.pretty));
    ht.append(tmRow('/etc/hosts', x.hosts.length ? h('span', { class: 'mono', text: x.hosts.join('\n') }) : h('span', { class: 'warn', text: 'không dòng nào phân giải tên này' })));
    host.append(ht);
    if (x.pve) {
      host.append(tmWarn('warn', 'Đây là node Proxmox VE: đổi hostname sẽ làm hỏng node và cụm (chứng chỉ, /etc/pve). Công cụ không đổi tên ở đây.'));
    } else {
      if (x.cloud_init === 'cloudinit') host.append(tmWarn('warn', 'Máy có cloud-init: tên có thể bị đặt lại khi khởi động lại. Muốn giữ tên mới thì thêm "preserve_hostname: true" vào /etc/cloud/cloud.cfg.'));
      const inp = h('input', { class: 'input mono', id: 'tm-name', placeholder: 'tên mới, ví dụ web-02', spellcheck: 'false', value: '' });
      inp.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); renameHost(); } });
      host.append(h('div', { class: 'tm-line' }, inp, h('button', { class: 'btn', type: 'button', id: 'tm-rename', disabled: busy, onclick: renameHost, text: 'Đổi tên' })));
    }

    const clk = h('div', { class: 'hl-card tm-card' }, h('div', { class: 'hl-card-t', text: 'Giờ' }));
    const far = Math.abs(x.skew) >= 5;
    clk.append(h('div', { class: 'hl-big mono', id: 'tm-server' }));
    const ct = h('table', { class: 'hl-table' });
    ct.append(tmRow('Múi giờ', h('span', { class: 'mono', text: x.timezone || 'không rõ' })));
    ct.append(tmRow('Máy này', h('span', { class: 'mono', id: 'tm-laptop' })));
    ct.append(tmRow('Độ lệch', h('span', { class: far ? 'warn' : '', id: 'tm-skew', text: fmtSkew(x.skew) })));
    if (x.rtc_local) ct.append(tmRow('Đồng hồ phần cứng', h('span', { class: 'warn', text: 'giữ giờ địa phương (nên để UTC)' })));
    clk.append(ct);
    if (far && x.ntp_running) clk.append(tmWarn('warn', 'Giờ lệch dù dịch vụ đồng bộ đang chạy: xem nó có tới được máy chủ NTP không (bên dưới), hoặc bấm "Đồng bộ ngay".'));
    const zl = h('datalist', { id: 'tm-zones' }, x.zones.map((z) => h('option', { value: z })));
    const zi = h('input', { class: 'input mono', id: 'tm-zone', list: 'tm-zones', placeholder: x.zones.length ? 'gõ để tìm, ví dụ Asia/Ho_Chi_Minh' : 'server thiếu gói tzdata', spellcheck: 'false' });
    zi.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); setZone(zi.value); } });
    clk.append(h('div', { class: 'tm-line' }, zi, zl, h('button', { class: 'btn', type: 'button', id: 'tm-setzone', disabled: busy, onclick: () => setZone($('tm-zone').value), text: 'Đặt múi giờ' })));
    const quick = h('div', { class: 'tm-quick' });
    for (const z of ['Asia/Ho_Chi_Minh', 'UTC']) {
      if (z !== x.timezone && x.zones.includes(z)) quick.append(h('button', { class: 'btn btn-ghost tm-small', type: 'button', disabled: busy, onclick: () => setZone(z), text: z }));
    }
    quick.append(h('button', { class: 'btn btn-ghost tm-small', type: 'button', id: 'tm-clock', disabled: busy, onclick: setClock, text: 'Chỉnh giờ server theo máy này' }));
    clk.append(quick);

    const ntp = h('div', { class: 'hl-card tm-card tm-wide' }, h('div', { class: 'hl-card-t', text: 'Đồng bộ giờ (NTP)' }));
    if (!x.ntp_kind) {
      ntp.append(tmWarn('warn', 'Server chưa cài dịch vụ đồng bộ giờ. Cài gói chrony (apt/dnf/zypper install chrony, apk add chrony) rồi bấm Đọc lại; server không ra Internet thì bật Internet cho server trước.'));
    } else {
      const st = x.ntp_running ? (x.synced === 'no' ? ['warn', 'đang chạy, chưa đồng bộ được'] : ['ok', 'đang chạy' + (x.synced === 'yes' ? ', đã đồng bộ' : '')]) : ['err', 'đang tắt'];
      const nt = h('table', { class: 'hl-table' });
      nt.append(tmRow('Dịch vụ', h('span', { class: 'mono', text: (NTP_NAME[x.ntp_kind] || x.ntp_kind) + (x.ntp_service ? ' · ' + x.ntp_service : '') })));
      nt.append(tmRow('Trạng thái', h('span', { class: 'tm-' + st[0], id: 'tm-ntp-state', text: st[1] }), x.ntp_enabled ? h('span', { class: 'dim', text: ' · khởi động cùng máy: ' + (x.ntp_enabled === 'enabled' ? 'có' : x.ntp_enabled === 'disabled' ? 'không' : x.ntp_enabled) }) : null));
      nt.append(tmRow('Máy chủ đang đặt', x.servers.length ? h('span', { class: 'mono', id: 'tm-servers', text: x.servers.join('\n') }) : h('span', { class: 'dim', id: 'tm-servers', text: 'mặc định của dịch vụ' })));
      ntp.append(nt);
      ntp.append(h('div', { class: 'tm-quick' },
        h('button', { class: 'btn btn-ghost tm-small', type: 'button', id: 'tm-ntp', disabled: busy, onclick: () => timeAct({ action: 'ntp', on: !x.ntp_running }, x.ntp_running ? 'Tắt đồng bộ giờ' : 'Bật đồng bộ giờ'), text: x.ntp_running ? 'Tắt đồng bộ' : 'Bật đồng bộ' }),
        x.ntp_running ? h('button', { class: 'btn btn-ghost tm-small', type: 'button', id: 'tm-sync', disabled: busy, onclick: () => timeAct({ action: 'sync' }, 'Đồng bộ ngay'), text: 'Đồng bộ ngay' }) : null));
      const si = h('input', { class: 'input mono', id: 'tm-ntp-servers', placeholder: 'máy chủ NTP riêng, cách nhau bởi dấu cách hoặc phẩy', spellcheck: 'false' });
      si.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); setServers(); } });
      ntp.append(h('div', { class: 'tm-line' }, si,
        h('button', { class: 'btn', type: 'button', id: 'tm-use-servers', disabled: busy, onclick: setServers, text: 'Dùng các máy chủ này' }),
        h('button', { class: 'btn btn-ghost', type: 'button', id: 'tm-default-servers', disabled: busy, onclick: () => timeAct({ action: 'servers', servers: [] }, 'Trả máy chủ NTP về mặc định'), text: 'Về mặc định' })));
      ntp.append(h('p', { class: 'tm-hint', text: 'Dùng khi server không ra Internet mà trong mạng có máy chủ giờ riêng. Các dòng máy chủ cũ được tắt bằng dấu # (có đánh dấu) và bật lại khi bấm "Về mặc định"; file cũ lưu kèm đuôi .bak.' }));
      if (x.sync_detail) ntp.append(h('details', { class: 'tm-detail' }, h('summary', { text: 'Chi tiết đồng bộ' }), h('pre', { class: 'mono', text: x.sync_detail })));
    }

    const body = [h('div', { class: 'tm-grid' }, host, clk, ntp)];
    if (TM.out) body.push(h('h4', { text: 'Kết quả lần làm gần nhất' }), h('pre', { class: 'tm-out mono', id: 'tm-out', text: TM.out }));
    const act = $('time-body').ownerDocument.activeElement;
    const keep = act && act.id;
    const vals = {};
    for (const id of ['tm-name', 'tm-zone', 'tm-ntp-servers']) { const e = $(id); if (e) vals[id] = e.value; }
    $('time-body').replaceChildren(...body);
    for (const [id, v] of Object.entries(vals)) { const e = $(id); if (e) e.value = v; }
    if (keep && $(keep)) $(keep).focus();
    tickTime();
  }

  // timeAct makes one change; Go reads the state again around it.
  async function timeAct(change, what) {
    const tab = TM.tab;
    if (!tab || TM.busy) return false;
    TM.busy = true;
    $('time-reload').disabled = true;
    renderTime();
    timeStatus(what + '…');
    let ok = false;
    try {
      const r = await api().TimeAction(tab.id, change);
      if (TM.tab !== tab) return false;
      ok = r.ok;
      TM.out = r.output || '';
      if (r.state && r.state.hostname !== undefined) setTime(r.state);
      timeStatus(ok ? what + ': xong.' : what + ': lỗi, xem kết quả bên dưới.', !ok);
    } catch (e) {
      if (TM.tab === tab) timeStatus(errText(e), true);
    } finally {
      if (TM.tab === tab) {
        TM.busy = false;
        $('time-reload').disabled = false;
        renderTime();
      }
    }
    return ok;
  }

  async function renameHost() {
    const n = $('tm-name').value.trim();
    if (!n) return $('tm-name').focus();
    if (!/^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$/.test(n)) {
      timeStatus('Tên chỉ gồm chữ, số, dấu gạch ngang và dấu chấm; không bắt đầu hay kết thúc bằng gạch ngang.', true);
      return;
    }
    const ok = await confirmDialog(`Đổi tên ${TM.x.hostname} thành ${n}?`,
      'Tên mới có hiệu lực ngay; /etc/hosts được sửa để tên mới vẫn phân giải được (bản cũ lưu ở /etc/hosts.bak). Dấu nhắc lệnh trong tab chỉ đổi khi đăng nhập lại.', 'Đổi tên');
    if (ok && await timeAct({ action: 'hostname', value: n }, 'Đổi hostname')) $('tm-name').value = '';
  }

  async function setZone(z) {
    z = (z || '').trim();
    if (!z) return $('tm-zone').focus();
    if (TM.x.zones.length && !TM.x.zones.includes(z)) {
      timeStatus(`Server không có múi giờ ${z}.`, true);
      return;
    }
    if (await timeAct({ action: 'timezone', value: z }, 'Đặt múi giờ ' + z)) $('tm-zone').value = '';
  }

  async function setClock() {
    const x = TM.x;
    const msg = 'Giờ server được đặt bằng giờ máy này lúc bấm (và ghi vào đồng hồ phần cứng nếu có).' +
      (x.ntp_running ? ' Dịch vụ đồng bộ giờ đang chạy sẽ chỉnh lại theo máy chủ NTP; giờ lệch thì nên xem nó trước.' : '');
    if (await confirmDialog('Chỉnh giờ server theo máy này?', msg, 'Chỉnh giờ')) timeAct({ action: 'clock' }, 'Chỉnh giờ server');
  }

  async function setServers() {
    const list = $('tm-ntp-servers').value.split(/[\s,;]+/).filter(Boolean);
    if (!list.length) return $('tm-ntp-servers').focus();
    if (await timeAct({ action: 'servers', servers: list }, 'Đặt máy chủ NTP')) $('tm-ntp-servers').value = '';
  }

  function bindTime() {
    $('tool-time').addEventListener('click', () => openTool('time-dialog', openTime));
    $('time-reload').addEventListener('click', loadTime);
    $('time-dialog').addEventListener('cancel', (e) => { if (TM.busy) e.preventDefault(); });
  }

  // ------------------------------------------------------------- SSH tunnels
  // Local forwards and SOCKS proxies on a tab's connection, on 127.0.0.1
  // only (desktop/tunnel.go). Saved ones belong to a saved server and can
  // start by themselves when it connects.
  const TN = { tab: null, running: [], saved: [], timer: 0, busy: false };

  const tunWhere = (x) => x.kind === 'socks' ? 'SOCKS proxy' : `→ ${x.host.includes(':') ? '[' + x.host + ']' : x.host}:${x.host_port}`;

  function tunStatus(text, err) {
    $('tun-status').textContent = text;
    $('tun-status').classList.toggle('err', !!err);
  }

  // tunCount notes how many tunnels a tab runs, for the status bar.
  function tunCount(tab, list) {
    tab.tunnels = list.length;
    if (S.active === tab.id) updateTun();
  }

  function updateTun() {
    const tab = S.tabs.get(S.active);
    const n = tab ? tab.tunnels || 0 : 0;
    $('status-tun').hidden = !n;
    $('status-tun-text').textContent = `Tunnel: ${n}`;
  }

  // autoTunnels starts a saved server's tunnels marked to start by
  // themselves, once per tab: they outlive a reconnect.
  async function autoTunnels(tab) {
    let list;
    try {
      list = (await api().ListTunnels(tab.state.session_id)).filter((t) => t.auto);
    } catch (e) {
      return toast('Không đọc được tunnel đã lưu: ' + errText(e), true);
    }
    if (!list.length) return;
    const bad = [];
    for (const t of list) {
      try {
        await api().TunnelStart(tab.id, tunSpec(t));
      } catch (e) {
        bad.push(`${t.name || t.port}: ${errText(e)}`);
      }
    }
    try { tunCount(tab, await api().TunnelList(tab.id)); } catch (_) { /* tab gone */ }
    if (bad.length) toast('Tunnel không bật được: ' + bad.join('; '), true);
    else toast(`Đã bật ${list.length} tunnel của ${tab.state.title}.`);
    if (TN.tab === tab) loadTun();
  }

  const tunSpec = (t) => ({ id: t.id || '', name: t.name || '', kind: t.kind, port: t.port || 0, host: t.host || '', host_port: t.host_port || 0 });

  function openTun() {
    const tab = S.tabs.get(S.active);
    if (!tab) return; // a closed tab's tunnels still run and can be stopped
    Object.assign(TN, { tab, running: [], saved: [], busy: false });
    $('tun-sub').textContent = tab.state.target;
    const saved = !!tab.state.session_id;
    $('tun-saved-wrap').hidden = !saved;
    $('tun-save-f').hidden = $('tun-auto-f').hidden = !saved;
    $('tun-save').checked = false;
    $('tun-auto').checked = false;
    $('tun-auto').disabled = true;
    tunStatus('');
    renderTunKind();
    const d = $('tun-dialog');
    d.returnValue = '';
    showToolWin(d);
    clearInterval(TN.timer);
    TN.timer = setInterval(() => loadTun(true), 1500);
    closed(d).then(() => {
      clearInterval(TN.timer);
      if (TN.tab === tab) TN.tab = null;
    });
    loadTun();
    $('tun-port').focus();
  }

  async function loadTun(quiet) {
    const tab = TN.tab;
    if (!tab) return;
    try {
      const [running, saved] = await Promise.all([
        api().TunnelList(tab.id),
        tab.state.session_id && !quiet ? api().ListTunnels(tab.state.session_id) : Promise.resolve(null),
      ]);
      if (TN.tab !== tab) return;
      TN.running = running;
      if (saved) TN.saved = saved;
      tunCount(tab, running);
      renderTun();
    } catch (e) {
      if (TN.tab === tab && !quiet) tunStatus(errText(e), true);
    }
  }

  function renderTunKind() {
    const local = $('tun-kind').value === 'local';
    for (const el of $('tun-form').querySelectorAll('.tun-target')) el.hidden = !local;
  }

  function renderTun() {
    const run = $('tun-running');
    if (!TN.running.length) run.replaceChildren(h('div', { class: 'tun-empty', text: 'Chưa có tunnel nào chạy trên tab này.' }));
    else {
      run.replaceChildren(...TN.running.map((x) => h('div', { class: 'tun-row' + (x.last_error ? ' bad' : ''), 'data-id': x.id },
        h('span', { class: 'tun-kindtag ' + x.kind, text: x.kind === 'socks' ? 'SOCKS' : '-L' }),
        h('span', { class: 'tun-main' },
          h('b', { class: 'mono', text: x.addr }),
          h('span', { class: 'tun-to', text: ' ' + tunWhere(x) + (x.name ? ' · ' + x.name : '') }),
          h('span', { class: 'tun-stats', text: `${x.conns} kết nối đang mở · ${x.total} từ lúc bật · ↓ ${fmtSize(x.in)} ↑ ${fmtSize(x.out)}` }),
          x.last_error ? h('span', { class: 'tun-err', text: `Lỗi gần nhất (${x.failed} lần): ${x.last_error}` }) : null),
        h('button', { class: 'btn btn-ghost tm-small', type: 'button', title: 'Chép địa chỉ', onclick: () => copyTun(x), text: 'Chép' }),
        h('button', { class: 'btn btn-ghost tm-small', type: 'button', 'data-act': 'stop', onclick: () => stopTun(x), text: 'Dừng' }))));
    }
    if (!TN.tab || !TN.tab.state.session_id) return;
    const sv = $('tun-saved');
    if (!TN.saved.length) {
      sv.replaceChildren(h('div', { class: 'tun-empty', text: 'Chưa lưu tunnel nào: tick "Lưu cho server này" khi bật tunnel mới.' }));
      return;
    }
    const on = new Set(TN.running.map((x) => x.id));
    sv.replaceChildren(...TN.saved.map((t) => {
      const auto = h('input', { type: 'checkbox', checked: t.auto, onchange: (e) => saveTunAuto(t, e.target.checked) });
      return h('div', { class: 'tun-row', 'data-id': t.id },
        h('span', { class: 'tun-kindtag ' + t.kind, text: t.kind === 'socks' ? 'SOCKS' : '-L' }),
        h('span', { class: 'tun-main' },
          h('b', { class: 'mono', text: '127.0.0.1:' + t.port }),
          h('span', { class: 'tun-to', text: ' ' + tunWhere(t) + (t.name ? ' · ' + t.name : '') })),
        h('label', { class: 'svc-follow', title: 'Bật tunnel này mỗi khi server kết nối' }, auto, ' Tự bật'),
        on.has(t.id) ? h('span', { class: 'tun-on', text: 'đang chạy' })
          : h('button', { class: 'btn btn-ghost tm-small', type: 'button', 'data-act': 'start', onclick: () => startTun(tunSpec(t)), text: 'Bật' }),
        h('button', { class: 'btn btn-ghost tm-small', type: 'button', 'data-act': 'delete', onclick: () => deleteTun(t), text: 'Xoá' }));
    }));
  }

  async function copyTun(x) {
    const text = x.kind === 'socks' ? 'socks5://' + x.addr : x.addr;
    try {
      if ((await rt().ClipboardSetText(text)) === false) throw new Error('clipboard');
      toast('Đã chép ' + text);
    } catch (_) {
      toast('Không chép được', true);
    }
  }

  async function startTun(spec) {
    const tab = TN.tab;
    if (!tab || TN.busy) return false;
    TN.busy = true;
    tunStatus('Đang bật…');
    try {
      const x = await api().TunnelStart(tab.id, spec);
      if (TN.tab !== tab) return true;
      tunStatus(`Đã bật: ${x.addr} ${tunWhere(x)}.`);
      await loadTun(true);
      return true;
    } catch (e) {
      if (TN.tab === tab) tunStatus(errText(e), true);
      return false;
    } finally {
      TN.busy = false;
    }
  }

  async function stopTun(x) {
    const tab = TN.tab;
    if (!tab) return;
    if (x.conns > 0 && !await confirmDialog(`Dừng tunnel ${x.addr}?`, `Đang có ${x.conns} kết nối qua tunnel này; chúng sẽ bị cắt.`, 'Dừng', true)) return;
    try {
      await api().TunnelStop(tab.id, x.id);
      if (TN.tab === tab) tunStatus(`Đã dừng ${x.addr}.`);
    } catch (e) {
      if (TN.tab === tab) tunStatus(errText(e), true);
    }
    loadTun(true);
  }

  async function saveTunAuto(t, auto) {
    try {
      const s = await api().SaveTunnel(Object.assign({}, t, { auto }));
      Object.assign(t, s);
      tunStatus(auto ? `Tunnel ${t.port} sẽ tự bật khi kết nối.` : `Tunnel ${t.port} không tự bật nữa.`);
    } catch (e) {
      tunStatus(errText(e), true);
      loadTun();
    }
  }

  async function deleteTun(t) {
    if (!await confirmDialog(`Xoá tunnel đã lưu 127.0.0.1:${t.port}?`, 'Tunnel đang chạy (nếu có) vẫn chạy tới khi dừng hoặc đóng tab.', 'Xoá', true)) return;
    try {
      await api().DeleteTunnel(t.id);
      tunStatus('Đã xoá.');
    } catch (e) {
      tunStatus(errText(e), true);
    }
    loadTun();
  }

  const tunPort = (v, what, empty) => {
    v = v.trim();
    if (!v && empty) return 0;
    if (!/^\d{1,5}$/.test(v) || +v < 1 || +v > 65535) throw new Error(`${what} phải là số từ 1 tới 65535.`);
    return +v;
  };

  async function newTun() {
    const tab = TN.tab;
    if (!tab || TN.busy) return;
    const kind = $('tun-kind').value;
    let spec;
    try {
      spec = { id: '', name: $('tun-name').value.trim(), kind, port: tunPort($('tun-port').value, 'Cổng trên máy này', true), host: '', host_port: 0 };
      if (kind === 'local') {
        spec.host = $('tun-host').value.trim();
        if (!spec.host) throw new Error('Nhập máy đích (như server thấy, ví dụ 127.0.0.1).');
        spec.host_port = tunPort($('tun-hostport').value, 'Cổng đích');
      }
      if ($('tun-save').checked && !spec.port) throw new Error('Tunnel lưu lại cần cổng cố định trên máy này.');
    } catch (e) {
      return tunStatus(e.message, true);
    }
    if ($('tun-save').checked && tab.state.session_id) {
      try {
        const t = await api().SaveTunnel(Object.assign({ session_id: tab.state.session_id, auto: $('tun-auto').checked }, spec));
        spec.id = t.id;
      } catch (e) {
        return tunStatus(errText(e), true);
      }
      loadTun();
    }
    if (await startTun(spec)) {
      for (const id of ['tun-port', 'tun-hostport', 'tun-name']) $(id).value = '';
    }
  }

  function bindTun() {
    $('tool-tun').addEventListener('click', () => openTool('tun-dialog', openTun));
    $('status-tun').addEventListener('click', () => openTool('tun-dialog', openTun));
    $('tun-kind').addEventListener('change', renderTunKind);
    $('tun-start').addEventListener('click', newTun);
    $('tun-save').addEventListener('change', (e) => { $('tun-auto').disabled = !e.target.checked; if (!e.target.checked) $('tun-auto').checked = false; });
    for (const id of ['tun-port', 'tun-host', 'tun-hostport', 'tun-name']) {
      $(id).addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); newTun(); } });
    }
  }

  // --------------------------------------------------------------- firewall
  // The firewall tool, on the root shell the other tools use
  // (desktop/firewall.go). Go reads ufw, firewalld, nftables or iptables,
  // plans every change (refusing what would cut the SSH connection) and
  // runs it under a rollback: the server undoes it by itself unless
  // "Giữ thay đổi" is pressed before the deadline.
  const FW = { tab: null, data: null, busy: false, plan: null, timer: 0, form: { op: 'allow-port', proto: 'tcp', ports: '', source: '', comment: '', zone: '' } };
  const FW_BACKEND = { ufw: 'ufw', firewalld: 'firewalld', nftables: 'nftables', iptables: 'iptables', none: 'chưa có' };
  const FW_ACT = { allow: 'Cho phép', deny: 'Chặn', reject: 'Từ chối', limit: 'Giới hạn', other: 'Khác' };
  const FW_DIR = { in: 'Vào', out: 'Ra', fwd: 'Chuyển tiếp' };
  const FW_POLICY = { allow: 'cho phép', deny: 'chặn (drop)', reject: 'từ chối (reject)' };
  const FW_OPS = [['allow-port', 'Mở cổng'], ['deny-port', 'Chặn cổng'], ['allow-source', 'Cho phép IP'], ['deny-source', 'Chặn IP']];
  const fwL = (v) => v || [];

  function fwStatus(text, err) {
    $('fw-status').textContent = text;
    $('fw-status').classList.toggle('err', !!err);
  }

  async function openFirewall() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    clearTimeout(FW.timer);
    Object.assign(FW, { tab, data: null, busy: false, plan: null });
    $('fw-sub').textContent = tab.state.target;
    fwStatus('');
    $('fw-main').replaceChildren(h('div', { class: 'net-empty', text: 'Đang đọc…' }));
    const d = $('fw-dialog');
    d.returnValue = '';
    showToolWin(d);
    closed(d).then(() => {
      if (FW.tab === tab) FW.tab = null;
      clearTimeout(FW.timer);
      api().FwClose(tab.id);
    });
    await loadFirewall();
  }

  async function loadFirewall() {
    const tab = FW.tab;
    if (!tab || FW.busy) return;
    FW.busy = true;
    $('fw-reload').disabled = true;
    fwStatus('Đang đọc…');
    try {
      const x = await api().FwOpen(tab.id);
      if (FW.tab !== tab) return;
      FW.data = x;
      renderFirewall();
      fwStatus('');
    } catch (e) {
      if (FW.tab !== tab) return;
      if (!FW.data && /^đã huỷ$/i.test(errText(e))) {
        $('fw-dialog').close();
        return;
      }
      fwStatus(errText(e), true);
      if (!FW.data) $('fw-main').replaceChildren(h('div', { class: 'net-empty', text: errText(e) }));
    } finally {
      FW.busy = false;
      if (FW.tab === tab) $('fw-reload').disabled = false;
    }
  }

  // The waiting change: a countdown to the server's own rollback.
  function fwPendingBox(x) {
    if (!x.pending_dir) return null;
    const left = x.deadline ? Math.max(0, Math.ceil((x.deadline - Date.now()) / 1000)) : -1;
    return h('div', { class: 'fw-pending', id: 'fw-pending' },
      h('div', { class: 'fw-pending-t' },
        h('b', { text: 'Thay đổi đang chờ xác nhận. ' }),
        left >= 0 ? h('span', null, 'Server sẽ tự hoàn tác sau ', h('b', { id: 'fw-left', text: left + ' giây' }), ' nếu không giữ.')
          : h('span', { text: 'Server sẽ tự hoàn tác khi hết hạn nếu không giữ.' })),
      h('div', { class: 'fw-pending-b' },
        h('button', { class: 'btn btn-primary', type: 'button', id: 'fw-keep', onclick: keepFirewall, disabled: FW.busy, text: 'Giữ thay đổi' }),
        h('button', { class: 'btn', type: 'button', id: 'fw-revert', onclick: revertFirewall, disabled: FW.busy, text: 'Hoàn tác ngay' })));
  }

  function fwTick() {
    clearTimeout(FW.timer);
    const x = FW.data;
    if (!x || !x.pending_dir || !x.deadline || !FW.tab) return;
    const left = Math.ceil((x.deadline - Date.now()) / 1000);
    const el = $('fw-left');
    if (el) el.textContent = Math.max(0, left) + ' giây';
    if (left <= 0) {
      // The server rolled it back (or is about to): read it again.
      FW.timer = setTimeout(() => { if (!FW.busy) loadFirewall(); }, 3000);
      return;
    }
    FW.timer = setTimeout(fwTick, 1000);
  }

  function fwRuleCells(r) {
    const ports = r.ports ? (r.proto ? `${r.ports}/${r.proto}` : r.ports) : (r.proto && r.proto !== 'all' ? r.proto : 'mọi cổng');
    return [
      h('td', { text: FW_DIR[r.dir] || r.dir }),
      h('td', { class: 'fw-act ' + r.action, text: FW_ACT[r.action] || r.action }),
      h('td', { class: 'mono', text: (r.service ? r.service + (r.ports ? ' ' : '') : '') + (r.service && !r.ports ? '' : ports) }),
      h('td', { class: 'mono', text: r.source || (r.state ? 'kết nối đã có' : 'mọi nơi') }),
      h('td', { class: 'mono', text: r.iface || '' }),
      h('td', { text: [r.zone, r.family === 'ipv4' ? 'IPv4' : r.family === 'ipv6' ? 'IPv6' : '', r.runtime === 'runtime' ? 'chỉ runtime' : r.runtime === 'permanent' ? 'chỉ permanent' : ''].filter(Boolean).join(' · ') }),
      h('td', { class: 'fw-cmt', text: r.comment || '', title: r.text }),
    ];
  }

  function renderFirewall() {
    const x = FW.data;
    if (!x) return;
    const locked = FW.busy || !!x.pending_dir;
    const body = [];
    if (x.rolled_back) body.push(h('div', { class: 'net-warn', text: `Server đã tự hoàn tác một thay đổi tường lửa lúc ${x.rolled_back} (không được xác nhận kịp).` }));
    const pend = fwPendingBox(x);
    if (pend) body.push(pend);

    // State, default policy and the switches.
    const on = x.backend !== 'none' && x.enabled;
    const policy = h('select', { class: 'input fw-policy', id: 'fw-policy', disabled: locked || x.backend === 'none' && !fwL(x.available).length },
      ['deny', 'reject', 'allow'].map((p) => h('option', { value: p, text: FW_POLICY[p], selected: p === x.policy })));
    body.push(h('div', { class: 'fw-head' },
      h('div', { class: 'fw-state' },
        h('span', { class: 'fw-badge', text: FW_BACKEND[x.backend] || x.backend }),
        h('span', { class: on ? 'fw-on' : 'fw-off', text: on ? 'Đang bật' : 'Đang tắt' }),
        h('span', { class: 'dim', text: `SSH: ${x.ssh_client || '?'} → cổng ${x.ssh_port} (luôn được giữ)` })),
      h('div', { class: 'fw-switch' },
        h('label', { class: 'dim', for: 'fw-policy', text: 'Mặc định cho kết nối vào:' }), policy,
        h('button', { class: 'btn', type: 'button', id: 'fw-policy-set', disabled: locked, onclick: () => planFirewall({ op: 'policy', policy: $('fw-policy').value }), text: 'Đổi' }),
        h('button', { class: 'btn', type: 'button', id: 'fw-toggle', disabled: locked || (x.backend === 'none' && !fwL(x.available).length),
          onclick: () => planFirewall({ op: on ? 'disable' : 'enable' }), text: on ? 'Tắt tường lửa' : 'Bật tường lửa' }))));
    for (const n of fwL(x.notes)) body.push(h('div', { class: 'net-notes fw-note', text: n }));
    if (x.persist) body.push(h('p', { class: 'dim fw-persist', text: x.persist }));

    // Add a rule.
    const f = FW.form;
    const field = (label, el) => h('label', { class: 'fw-field' }, h('span', { class: 'dim', text: label }), el);
    const zones = fwL(x.zones);
    const needsPort = f.op === 'allow-port' || f.op === 'deny-port';
    body.push(h('div', { class: 'fw-add' },
      field('Thao tác', h('select', { class: 'input', id: 'fw-op', disabled: locked, onchange: (e) => { f.op = e.target.value; renderFirewall(); } },
        FW_OPS.map(([v, t]) => h('option', { value: v, text: t, selected: v === f.op })))),
      field(needsPort ? 'Cổng' : 'Cổng (tuỳ chọn)', h('input', { class: 'input mono fw-ports', id: 'fw-ports', value: f.ports, placeholder: '8080 hoặc 8000-8100', disabled: locked,
        oninput: (e) => { f.ports = e.target.value; } })),
      field('Giao thức', h('select', { class: 'input', id: 'fw-proto', disabled: locked, onchange: (e) => { f.proto = e.target.value; } },
        ['tcp', 'udp'].map((p) => h('option', { value: p, text: p, selected: p === f.proto })))),
      field(needsPort ? 'Nguồn (tuỳ chọn)' : 'Nguồn', h('input', { class: 'input mono', id: 'fw-source', value: f.source, placeholder: '203.0.113.5 hoặc 10.0.0.0/8', disabled: locked,
        oninput: (e) => { f.source = e.target.value; } })),
      x.backend === 'firewalld' && zones.length > 1 ? field('Zone', h('select', { class: 'input', id: 'fw-zone', disabled: locked, onchange: (e) => { f.zone = e.target.value; } },
        zones.map((z) => h('option', { value: z.default ? '' : z.name, text: z.name + (z.default ? ' (mặc định)' : ''), selected: (z.default ? '' : z.name) === f.zone })))) : null,
      field('Ghi chú', h('input', { class: 'input', id: 'fw-comment', value: f.comment, maxlength: 64, disabled: locked, oninput: (e) => { f.comment = e.target.value; } })),
      h('button', { class: 'btn btn-primary', type: 'button', id: 'fw-add', disabled: locked,
        onclick: () => planFirewall({ op: f.op, ports: f.ports.trim(), proto: f.ports.trim() ? f.proto : '', source: f.source.trim(), comment: f.comment.trim(), zone: f.zone }),
        text: 'Xem trước…' })));

    // The rules.
    const rules = fwL(x.rules);
    if (!rules.length) body.push(h('div', { class: 'net-empty fw-none', text: x.backend === 'none' ? 'Chưa có tường lửa nào lọc kết nối vào.' : 'Chưa có quy tắc nào.' }));
    else {
      body.push(h('table', { class: 'hl-table fw-rules', id: 'fw-rules' },
        h('thead', null, h('tr', null, ['Hướng', 'Hành động', 'Cổng', 'Nguồn', 'Card', 'Zone / loại', 'Ghi chú', ''].map((t) => h('th', { text: t })))),
        h('tbody', null, rules.map((r) => h('tr', { 'data-id': r.id || '' }, fwRuleCells(r),
          h('td', null, r.id ? h('button', { class: 'btn btn-ghost btn-xs fw-del', type: 'button', disabled: locked, title: 'Xoá quy tắc này', text: 'Xoá',
            onclick: () => planFirewall({ op: 'delete', rule: r.id }) }) : null))))));
    }

    // What other programs keep, and the raw listings.
    for (const m of fwL(x.managed)) {
      body.push(h('p', { class: 'dim fw-managed', text: `Do ${m.by} quản lý (chỉ xem, không sửa ở đây): ${fwL(m.chains).join(', ')}` }));
    }
    for (const r of fwL(x.raw)) {
      body.push(h('details', { class: 'fw-raw' }, h('summary', { text: r.title }), h('pre', { class: 'mono', text: r.text })));
    }
    $('fw-main').replaceChildren(...body);
    fwTick();
  }

  // planFirewall asks Go for the plan and shows it; nothing runs before
  // "Áp dụng".
  async function planFirewall(change) {
    const tab = FW.tab;
    if (!tab || FW.busy) return;
    FW.busy = true;
    fwStatus('Đang lập kế hoạch…');
    let p;
    try {
      p = await api().FwPlan(tab.id, change);
    } catch (e) {
      if (FW.tab === tab) fwStatus(errText(e), true);
      return;
    } finally {
      FW.busy = false;
    }
    if (FW.tab !== tab) return;
    fwStatus('');
    FW.plan = p;
    $('fw-review-sub').textContent = tab.state.target;
    $('fw-review-body').replaceChildren(
      h('p', { class: 'dk-sum', text: p.summary }),
      ...fwL(p.notes).map((n) => h('div', { class: 'net-notes dk-note', text: n })),
      h('ol', { class: 'dk-steps' }, fwL(p.commands).map((c, i) => h('li', { class: 'dk-step' },
        h('span', { class: 'dk-mark', text: String(i + 1) }), h('div', { class: 'dk-step-b' }, h('code', { class: 'dk-cmd mono', text: c }))))),
      fwL(p.save).length ? h('p', { class: 'dim fw-save', text: 'Khi bấm "Giữ thay đổi" sẽ lưu để còn sau khi khởi động lại: ' + p.persist }) : p.persist ? h('p', { class: 'dim fw-save', text: p.persist }) : null,
      h('p', { class: 'dk-safe', text: `Trước khi chạy, server chụp lại tường lửa hiện tại. Nếu trong ${p.seconds} giây không bấm "Giữ thay đổi" (ví dụ vì mất kết nối), server tự hoàn tác về như cũ.` }));
    const d = $('fw-review');
    d.returnValue = '';
    d.showModal();
    if (await closed(d) !== 'ok' || FW.tab !== tab || FW.plan !== p) return;
    await applyFirewall(p);
  }

  async function applyFirewall(p) {
    const tab = FW.tab;
    if (!tab || FW.busy) return;
    FW.busy = true;
    renderFirewall();
    fwStatus('Đang áp dụng…');
    try {
      const r = await api().FwApply(tab.id, p.id);
      if (FW.tab !== tab) return;
      if (r.lost) {
        fwStatus(`Mất liên lạc với server sau thay đổi: server sẽ tự hoàn tác trong ${p.seconds} giây.`, true);
        FW.data = Object.assign({}, FW.data, { pending_dir: '', deadline: 0 });
        return;
      }
      FW.data = r.view;
      fwStatus('Đã áp dụng. Kiểm tra lại rồi bấm "Giữ thay đổi".');
    } catch (e) {
      if (FW.tab === tab) fwStatus(errText(e), true);
    } finally {
      FW.busy = false;
      FW.plan = null;
      if (FW.tab === tab) renderFirewall();
    }
    if (FW.tab === tab && !FW.data.pending_dir) await loadFirewall();
  }

  async function keepFirewall() {
    const tab = FW.tab;
    if (!tab || FW.busy) return;
    FW.busy = true;
    renderFirewall();
    fwStatus('Đang xác nhận…');
    try {
      const r = await api().FwKeep(tab.id);
      if (FW.tab !== tab) return;
      FW.data = r.view;
      fwStatus(r.reverted ? 'Quá hạn: server đã tự hoàn tác thay đổi này.' : 'Đã giữ thay đổi.', r.reverted);
    } catch (e) {
      if (FW.tab === tab) fwStatus(errText(e), true);
    } finally {
      FW.busy = false;
      if (FW.tab === tab) renderFirewall();
    }
  }

  async function revertFirewall() {
    const tab = FW.tab;
    if (!tab || FW.busy) return;
    FW.busy = true;
    renderFirewall();
    fwStatus('Đang hoàn tác…');
    try {
      const r = await api().FwRevert(tab.id);
      if (FW.tab !== tab) return;
      FW.data = r.view;
      fwStatus('Đã hoàn tác về như trước.');
    } catch (e) {
      if (FW.tab === tab) fwStatus(errText(e), true);
    } finally {
      FW.busy = false;
      if (FW.tab === tab) renderFirewall();
    }
  }

  function bindFirewall() {
    $('tool-fw').addEventListener('click', () => openTool('fw-dialog', openFirewall));
    $('fw-reload').addEventListener('click', () => loadFirewall());
    // A change waiting for "Giữ" stays in sight: closing would let it
    // roll back unseen.
    $('fw-dialog').addEventListener('cancel', (e) => { if (FW.busy || (FW.data && FW.data.pending_dir && FW.data.deadline)) e.preventDefault(); });
  }

  // ------------------------------------------------------- users & SSH keys
  // Accounts, sudo and authorized_keys, on the root shell the other tools
  // use (desktop/users.go). Go reads the server again before each change
  // and refuses what would lock the app out (root, the login user, its
  // last key); passwords go to chpasswd once and are kept nowhere.
  const US = { tab: null, data: null, sel: '', busy: false, find: '', sys: false, out: '' };

  const PW_TEXT = {
    set: ['Có', ''],
    none: ['Chưa đặt: chỉ đăng nhập bằng key', 'dim'],
    empty: ['TRỐNG: đăng nhập không cần mật khẩu', 'err'],
    locked: ['Bị khoá (đăng nhập bằng key vẫn được)', 'warn'],
    unknown: ['Không rõ', 'dim'],
  };

  function usersStatus(text, err) {
    $('users-status').textContent = text;
    $('users-status').classList.toggle('err', !!err);
  }

  const usUser = (name) => US.data && US.data.users.find((u) => u.name === name);
  const usShown = (u) => !u.system || US.sys || u.me || u.keys.length > 0;

  function sudoText(u) {
    if (!u.sudo) return 'Không';
    if (u.sudo === 'root') return 'root: toàn quyền';
    const [how, what] = [u.sudo.slice(0, u.sudo.indexOf(':')), u.sudo.slice(u.sudo.indexOf(':') + 1)];
    return how === 'group' ? `Có, qua nhóm ${what}` : `Có, trong ${what}`;
  }

  async function openUsers() {
    const tab = S.tabs.get(S.active);
    if (!isConnected(tab)) return;
    Object.assign(US, { tab, data: null, sel: '', busy: false, out: '' });
    $('users-sub').textContent = tab.state.target;
    usersStatus('');
    $('users-list').replaceChildren();
    $('users-main').replaceChildren(h('div', { class: 'net-empty', text: 'Đang đọc…' }));
    const d = $('users-dialog');
    d.returnValue = '';
    showToolWin(d);
    $('users-find').focus();
    closed(d).then(() => {
      if (US.tab === tab) US.tab = null;
      api().UsersClose(tab.id);
    });
    await loadUsers();
  }

  async function loadUsers() {
    const tab = US.tab;
    if (!tab || US.busy) return;
    US.busy = true;
    $('users-reload').disabled = $('users-new').disabled = true;
    usersStatus('Đang đọc…');
    try {
      const x = await api().UsersOpen(tab.id);
      if (US.tab !== tab) return;
      setUsers(x);
      usersStatus('');
    } catch (e) {
      if (US.tab !== tab) return;
      usersStatus(errText(e), true);
      if (!US.data) $('users-main').replaceChildren(h('div', { class: 'net-empty', text: errText(e) }));
    } finally {
      if (US.tab === tab) {
        US.busy = false;
        $('users-reload').disabled = $('users-new').disabled = false;
        if (US.data) renderUsersMain();
      }
    }
  }

  function setUsers(x) {
    US.data = x;
    if (!usUser(US.sel)) US.sel = (x.users.find((u) => u.me) || x.users[0] || {}).name || '';
    renderUsers();
  }

  function renderUsers() {
    renderUsersList();
    renderUsersMain();
  }

  function renderUsersList() {
    const x = US.data;
    if (!x) return;
    const q = US.find.trim().toLowerCase();
    const list = x.users.filter((u) => usShown(u) && (!q || u.name.includes(q) || (u.gecos || '').toLowerCase().includes(q)));
    list.sort((a, b) => (b.me - a.me) || ((b.uid === 0) - (a.uid === 0)) || a.name.localeCompare(b.name));
    $('users-list').replaceChildren(...list.map((u) => {
      const tags = [];
      if (u.me) tags.push(['bạn', 'new']);
      if (u.uid === 0) tags.push(['root']);
      if (u.sudo && u.uid !== 0) tags.push(['sudo']);
      if (u.expired) tags.push(['đã khoá', 'bad']);
      if (u.password === 'empty') tags.push(['không mật khẩu', 'bad']);
      if (u.perm && u.perm.length) tags.push(['quyền ~/.ssh sai', 'ssh']);
      if (!u.login) tags.push(['nologin']);
      const sel = u.name === US.sel;
      return h('button', {
        type: 'button', class: 'net-item dk-item' + (sel ? ' sel' : ''), role: 'option', 'data-user': u.name,
        'aria-selected': sel ? 'true' : 'false', onclick: () => { US.sel = u.name; renderUsers(); },
      },
      h('span', { class: 'net-name', text: u.name }),
      h('span', { class: 'dk-size', text: u.keys.filter((k) => k.blob).length ? `${u.keys.filter((k) => k.blob).length} key` : '' }),
      h('span', { class: 'net-ips', text: `uid ${u.uid}${u.gecos ? ' · ' + u.gecos : ''}` }),
      tags.length ? h('span', { class: 'net-tags' }, tags.map(([t, c]) => h('span', { class: 'net-tag ' + (c || ''), text: t }))) : null);
    }));
    if (!list.length) $('users-list').append(h('div', { class: 'net-empty', text: 'Không có user nào khớp.' }));
  }

  // usWarnings says what stands between a user and logging in.
  function usWarnings(u) {
    const x = US.data;
    const w = [];
    const keys = u.keys.filter((k) => k.blob).length;
    if (u.password === 'empty') w.push(['err', 'Mật khẩu trống: ai cũng đăng nhập được bằng tên này nếu SSH cho phép mật khẩu trống. Nên đặt mật khẩu hoặc khoá.']);
    if (u.expired) w.push(['warn', 'Tài khoản đã khoá (hết hạn): không đăng nhập được bằng mật khẩu hay key.']);
    for (const p of u.perm || []) w.push(['warn', p + ': sshd (StrictModes) sẽ bỏ qua key của user này.']);
    if (u.login && !u.expired && !keys && x.sshd.password === 'no') w.push(['warn', 'Chưa có key mà SSH tắt đăng nhập bằng mật khẩu: user này chưa đăng nhập SSH được.']);
    if (u.uid === 0 && x.sshd.root_login === 'no') w.push(['warn', 'SSH đang cấm root đăng nhập (PermitRootLogin no).']);
    if (x.sshd.allow_users && !x.sshd.allow_users.split(/\s+/).some((p) => p.split('@')[0] === u.name || p === '*')) w.push(['warn', `SSH chỉ cho phép: ${x.sshd.allow_users} (AllowUsers).`]);
    if (x.sshd.keys_file && !/(^|\s)\.ssh\/authorized_keys(\s|$)|%h\/\.ssh\/authorized_keys/.test(x.sshd.keys_file)) w.push(['warn', `SSH đọc key ở ${x.sshd.keys_file}, không phải ~/.ssh/authorized_keys: key thêm ở đây có thể không có tác dụng.`]);
    const bad = u.keys.filter((k) => k.bad);
    if (bad.length) w.push(['warn', `authorized_keys có ${bad.length} dòng không phải key: ${bad.map((k) => k.bad).join(' | ')}`]);
    return w;
  }

  function renderUsersMain() {
    const main = $('users-main');
    const u = usUser(US.sel);
    if (!u) {
      main.replaceChildren(h('div', { class: 'net-empty', text: US.data ? 'Chọn một user.' : 'Đang đọc…' }));
      return;
    }
    const x = US.data;
    const busy = US.busy;
    const guard = u.me || u.uid === 0;
    const pw = PW_TEXT[u.password] || PW_TEXT.unknown;
    const tags = [u.me ? h('span', { class: 'net-tag new', text: 'bạn đang đăng nhập bằng user này' }) : null, u.system ? h('span', { class: 'net-tag', text: 'user hệ thống' }) : null];
    const kv = h('table', { class: 'hl-table dk-kv' }, h('tbody', null,
      [['UID / GID', `${u.uid} / ${u.gid}`], ['Tên đầy đủ', u.gecos], ['Home', u.home, 'mono'], ['Shell', u.shell, 'mono'],
        ['Nhóm', u.groups.join(', '), 'mono'], ['Mật khẩu', pw[0], pw[1]], ['Sudo', sudoText(u)], ['Đăng nhập gần nhất', u.last || 'chưa ghi nhận', u.last ? '' : 'dim']]
        .filter((p) => p[1]).map(([k, v, c]) => h('tr', null, h('td', { class: 'dim', text: k }), h('td', { class: c || '', text: v })))));
    const act = (label, id, on, title, danger) => h('button', { class: 'btn' + (danger ? ' btn-danger' : ''), type: 'button', id, disabled: busy || !on, title, onclick: () => userAct(id) , text: label });
    const acts = h('div', { class: 'us-acts' },
      act('Đặt mật khẩu', 'us-passwd', true, 'Đặt mật khẩu mới (chpasswd)'),
      u.expired ? act('Mở khoá', 'us-unlock', !guard, '') : act('Khoá', 'us-lock', !guard, guard ? 'Không khoá root hay user đang đăng nhập' : 'Không đăng nhập được bằng mật khẩu hay key nữa'),
      u.sudo ? act('Bỏ sudo', 'us-unsudo', !guard && u.sudo !== 'root', guard ? 'Không bỏ sudo của root hay user đang đăng nhập' : '') : act('Cho dùng sudo', 'us-sudo', x.sudo_ok, x.sudo_ok ? '' : 'Server chưa cài sudo'),
      act('Xoá user', 'us-delete', !guard && !u.system, guard ? 'Không xoá root hay user đang đăng nhập' : u.system ? 'Không xoá user hệ thống' : '', true));
    const good = u.keys.filter((k) => k.blob);
    const keyRows = good.map((k) => h('div', { class: 'tun-row us-key', 'data-fp': k.fingerprint },
      h('span', { class: 'tun-kindtag', text: k.type.replace(/^ssh-|^ecdsa-sha2-/, '') + (k.bits ? ' ' + k.bits : '') }),
      h('span', { class: 'tun-main' }, h('b', { class: 'mono', text: k.fingerprint }), h('span', { class: 'tun-to', text: ' ' + (k.comment || '(không có tên)') }),
        k.options ? h('span', { class: 'tun-stats mono', text: 'tuỳ chọn: ' + k.options }) : null),
      h('button', { class: 'btn btn-ghost tm-small', type: 'button', 'data-act': 'rmkey', disabled: busy || (u.me && good.length <= 1),
        title: u.me && good.length <= 1 ? 'Key cuối cùng của user đang đăng nhập' : 'Xoá key này khỏi authorized_keys', onclick: () => removeKey(u, k), text: 'Xoá' })));
    const ta = h('textarea', { class: 'input mono', id: 'us-key', rows: 2, spellcheck: 'false', placeholder: 'Dán public key: ssh-ed25519 AAAA... tên@máy (nội dung file .pub)' });
    const body = [
      h('h3', null, u.name, ...tags),
      ...usWarnings(u).map(([c, t]) => h('div', { class: 'hl-warn ' + c, text: t })),
      kv, acts,
      h('h4', { text: `SSH key (${u.home}/.ssh/authorized_keys)` }),
      good.length ? h('div', { class: 'tun-list' }, keyRows) : h('div', { class: 'tun-empty', text: 'Chưa có key nào.' }),
      h('div', { class: 'us-addkey' }, ta, h('button', { class: 'btn', type: 'button', id: 'us-addkey', disabled: busy, onclick: () => addKey(u), text: 'Thêm key' })),
    ];
    if (US.out) body.push(h('h4', { text: 'Kết quả lần làm gần nhất' }), h('pre', { class: 'tm-out mono', id: 'us-out', text: US.out }));
    const keep = $('us-key') ? $('us-key').value : '';
    main.replaceChildren(...body);
    ta.value = keep;
  }

  // userChange sends one change; Go reads the accounts before and after.
  async function userChange(change, what) {
    const tab = US.tab;
    if (!tab || US.busy) return false;
    US.busy = true;
    $('users-reload').disabled = $('users-new').disabled = true;
    renderUsersMain();
    usersStatus(what + '…');
    let ok = false;
    try {
      const r = await api().UsersAction(tab.id, change);
      if (US.tab !== tab) return false;
      ok = r.ok;
      US.out = r.output || '';
      if (r.state && r.state.users) {
        US.data = r.state;
        if (!usUser(US.sel)) US.sel = (r.state.users.find((u) => u.me) || r.state.users[0] || {}).name || '';
      }
      usersStatus(ok ? what + ': xong.' : what + ': lỗi, xem kết quả bên dưới.', !ok);
    } catch (e) {
      if (US.tab === tab) usersStatus(errText(e), true);
    } finally {
      if (US.tab === tab) {
        US.busy = false;
        $('users-reload').disabled = $('users-new').disabled = false;
        renderUsers();
      }
    }
    return ok;
  }

  async function userAct(id) {
    const u = usUser(US.sel);
    if (!u) return;
    switch (id) {
      case 'us-passwd': return openPassword(u);
      case 'us-lock':
        if (await confirmDialog(`Khoá user ${u.name}?`, 'User không đăng nhập được nữa, cả bằng mật khẩu lẫn key (tài khoản hết hạn). Phiên đang mở vẫn chạy. Mở khoá lại được bất cứ lúc nào.', 'Khoá', true)) {
          userChange({ action: 'lock', user: u.name }, 'Khoá ' + u.name);
        }
        return;
      case 'us-unlock': return userChange({ action: 'unlock', user: u.name }, 'Mở khoá ' + u.name);
      case 'us-sudo':
        if (await confirmDialog(`Cho ${u.name} dùng sudo?`, US.data.sudo_group ? `${u.name} được thêm vào nhóm ${US.data.sudo_group}: chạy được mọi lệnh bằng quyền root (với mật khẩu của mình).` : `Thêm file /etc/sudoers.d/90-user-${u.name} (kiểm tra bằng visudo): ${u.name} chạy được mọi lệnh bằng quyền root.`, 'Cho dùng sudo')) {
          userChange({ action: 'sudo', user: u.name, on: true }, 'Cấp sudo cho ' + u.name);
        }
        return;
      case 'us-unsudo':
        if (await confirmDialog(`Bỏ sudo của ${u.name}?`, 'Bỏ user khỏi nhóm sudo/wheel/admin và xoá file sudoers riêng của nó (nếu do công cụ này tạo).', 'Bỏ sudo', true)) {
          userChange({ action: 'sudo', user: u.name, on: false }, 'Bỏ sudo của ' + u.name);
        }
        return;
      case 'us-delete': return openDeleteUser(u);
    }
  }

  async function addKey(u) {
    const key = $('us-key').value.trim();
    if (!key) return $('us-key').focus();
    if (/PRIVATE KEY/.test(key)) return usersStatus('Đây là private key: chỉ dán public key (file .pub). Đừng gửi private key cho ai.', true);
    if (await userChange({ action: 'addkey', user: u.name, key }, 'Thêm key cho ' + u.name)) $('us-key').value = '';
  }

  async function removeKey(u, k) {
    if (!await confirmDialog(`Xoá key của ${u.name}?`, `${k.type} ${k.fingerprint} ${k.comment || ''}\nAi dùng key này sẽ không đăng nhập vào ${u.name} được nữa. File cũ lưu ở authorized_keys.bak.`, 'Xoá key', true)) return;
    userChange({ action: 'rmkey', user: u.name, blob: k.blob }, 'Xoá key của ' + u.name);
  }

  // passwordDialog: what the person typed twice, checked, or null.
  function pwCheck(a, b, status) {
    if (!a) { $(status).textContent = 'Nhập mật khẩu.'; return null; }
    if (a !== b) { $(status).textContent = 'Hai lần nhập không khớp.'; return null; }
    if (/[\r\n]/.test(a)) { $(status).textContent = 'Mật khẩu không được có xuống dòng.'; return null; }
    return a;
  }

  function openPassword(u) {
    const d = $('users-pw');
    $('users-pw-title').textContent = `Đặt mật khẩu cho ${u.name}`;
    for (const id of ['up-pw', 'up-pw2']) { $(id).value = ''; $(id).type = 'password'; }
    $('up-show').checked = false;
    $('up-expire').checked = false;
    $('up-status').textContent = '';
    d.returnValue = '';
    d.showModal();
    $('up-pw').focus();
    d.dataset.user = u.name;
  }

  async function submitPassword() {
    const d = $('users-pw');
    const pw = pwCheck($('up-pw').value, $('up-pw2').value, 'up-status');
    if (pw == null) return;
    const name = d.dataset.user;
    const expire = $('up-expire').checked;
    for (const id of ['up-pw', 'up-pw2']) $(id).value = '';
    d.close('ok');
    userChange({ action: 'password', user: name, password: pw, expire }, 'Đặt mật khẩu cho ' + name);
  }

  function openCreateUser() {
    if (!US.data || US.busy) return;
    const x = US.data;
    const d = $('users-create');
    $('users-create-sub').textContent = US.tab.state.target;
    for (const id of ['uc-name', 'uc-gecos', 'uc-key', 'uc-pw', 'uc-pw2']) $(id).value = '';
    const shells = x.shells.length ? x.shells.filter((s) => !/nologin|false$/.test(s)) : ['/bin/sh'];
    const def = shells.includes('/bin/bash') ? '/bin/bash' : shells[0];
    $('uc-shell').replaceChildren(...shells.map((s) => h('option', { value: s, text: s, selected: s === def })));
    $('uc-sudo').checked = false;
    $('uc-sudo').disabled = !x.sudo_ok;
    $('uc-sudo-f').title = x.sudo_ok ? '' : 'Server chưa cài sudo';
    $('uc-expire').checked = false;
    $('uc-status').textContent = '';
    d.returnValue = '';
    d.showModal();
    $('uc-name').focus();
  }

  async function submitCreateUser() {
    const name = $('uc-name').value.trim();
    const st = $('uc-status');
    if (!/^[a-z_][a-z0-9_-]{0,31}$/.test(name)) { st.textContent = 'Tên: chữ thường, số, _ và -, bắt đầu bằng chữ, tối đa 32 ký tự.'; return $('uc-name').focus(); }
    if (usUser(name)) { st.textContent = `Đã có user ${name}.`; return; }
    const key = $('uc-key').value.trim();
    if (/PRIVATE KEY/.test(key)) { st.textContent = 'Đây là private key: chỉ dán public key (file .pub).'; return; }
    let password = '';
    if ($('uc-pw').value || $('uc-pw2').value) {
      password = pwCheck($('uc-pw').value, $('uc-pw2').value, 'uc-status');
      if (password == null) return;
    }
    const change = { action: 'create', new: { name, gecos: $('uc-gecos').value.trim(), shell: $('uc-shell').value, sudo: $('uc-sudo').checked, key }, password, expire: !!password && $('uc-expire').checked };
    for (const id of ['uc-pw', 'uc-pw2']) $(id).value = '';
    $('users-create').close('ok');
    if (await userChange(change, 'Tạo user ' + name)) {
      US.sel = name;
      renderUsers();
    }
  }

  function openDeleteUser(u) {
    const d = $('users-del');
    $('users-del-title').textContent = `Xoá user ${u.name}?`;
    $('ud-text').textContent = `Tài khoản ${u.name} (uid ${u.uid}) sẽ bị xoá; không đăng nhập được nữa. Không hoàn tác được.`;
    $('ud-label').textContent = `Gõ lại "${u.name}" để xác nhận`;
    $('ud-name').value = '';
    $('ud-home').checked = false;
    $('ud-go').disabled = true;
    d.dataset.user = u.name;
    d.returnValue = '';
    d.showModal();
    $('ud-name').focus();
  }

  function submitDeleteUser() {
    const d = $('users-del');
    const name = d.dataset.user;
    if ($('ud-name').value !== name) return;
    const home = $('ud-home').checked;
    d.close('ok');
    userChange({ action: 'delete', user: name, confirm: $('ud-name').value, remove_home: home }, 'Xoá user ' + name);
  }

  function bindUsers() {
    $('tool-users').addEventListener('click', () => openTool('users-dialog', openUsers));
    $('users-reload').addEventListener('click', loadUsers);
    $('users-new').addEventListener('click', openCreateUser);
    $('users-find').addEventListener('input', (e) => { US.find = e.target.value; renderUsersList(); });
    $('users-sys').addEventListener('change', (e) => { US.sys = e.target.checked; renderUsersList(); });
    $('users-dialog').addEventListener('cancel', (e) => { if (US.busy) e.preventDefault(); });
    $('uc-go').addEventListener('click', submitCreateUser);
    $('up-go').addEventListener('click', submitPassword);
    $('up-show').addEventListener('change', (e) => { for (const id of ['up-pw', 'up-pw2']) $(id).type = e.target.checked ? 'text' : 'password'; });
    $('ud-name').addEventListener('input', () => { $('ud-go').disabled = $('ud-name').value !== $('users-del').dataset.user; });
    $('ud-go').addEventListener('click', submitDeleteUser);
    // Enter submits these forms instead of closing them by their first button.
    const enter = (ids, f) => ids.forEach((id) => $(id).addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); f(); } }));
    enter(['uc-name', 'uc-gecos', 'uc-pw', 'uc-pw2'], submitCreateUser);
    enter(['up-pw', 'up-pw2'], submitPassword);
    enter(['ud-name'], submitDeleteUser);
    // Passwords leave the fields when their dialog closes, however.
    for (const [d, ids] of [['users-pw', ['up-pw', 'up-pw2']], ['users-create', ['uc-pw', 'uc-pw2']]]) {
      $(d).addEventListener('close', () => ids.forEach((id) => { $(id).value = ''; }));
    }
  }

  // ------------------------------------------------------------- status bar
  const STATE_TEXT = {
    connecting: (s) => `Đang kết nối tới ${s.target}…`,
    connected: (s) => `Đã kết nối · ${s.target}`,
    closed: (s) => s.message || 'Đã đóng',
    failed: (s) => s.message || 'Kết nối thất bại',
  };

  function updateStatus() {
    const tab = S.tabs.get(S.active);
    const s = tab ? tab.state : null;
    $('status-dot').className = 'dot ' + (s ? s.state : '');
    $('status-text').textContent = s ? (STATE_TEXT[s.state] || (() => s.state))(s) : 'Chưa có phiên nào';
    $('status-key').textContent = s && s.state === 'connected' && s.host_key ? s.host_key : '';
    $('status-key').title = s && s.server_version ? s.server_version : '';
    $('status-size').textContent = tab ? `${tab.term.cols}×${tab.term.rows}` : '';
    updateNet();
    updateTun();
    updateUptime();
    syncFiles();
    renderTools();
    const title = tab ? `${s.title} — LawOps` : 'LawOps';
    if (title !== S.windowTitle) {
      S.windowTitle = title;
      rt().WindowSetTitle(title);
    }
  }

  function updateUptime() {
    const tab = S.tabs.get(S.active);
    const s = tab && tab.state;
    let text = '';
    if (s && s.state === 'connected' && s.connected_at) {
      const sec = Math.max(0, Math.floor((Date.now() - s.connected_at) / 1000));
      const hh = Math.floor(sec / 3600);
      const mm = String(Math.floor((sec % 3600) / 60)).padStart(2, '0');
      const ss = String(sec % 60).padStart(2, '0');
      text = `${hh}:${mm}:${ss}`;
    }
    // Called every second: the status bar is laid out again only when the
    // text changes (not while nothing is connected).
    const el = $('status-uptime');
    if (el.textContent === text) return;
    el.textContent = text;
    el.title = text ? 'Thời gian kết nối' : '';
  }

  // ---------------------------------------------------------------- updates
  // A newer release on GitHub (main/update.go): checked a little after
  // start and every 6 hours; the version label checks on demand. An
  // installed copy downloads Setup, which installs and starts the new
  // version; a portable copy opens the download page.
  const UPD = { info: null, busy: false };
  const UPD_FIRST = 8000;
  const UPD_EVERY = 6 * 3600 * 1000;

  function updStatus(text, err) {
    $('update-status').textContent = text;
    $('update-status').classList.toggle('err', !!err);
  }

  function setUpdBusy(b) {
    UPD.busy = b;
    for (const id of ['update-go', 'update-skip', 'update-later']) $(id).disabled = b;
  }

  async function checkUpdate(manual) {
    if (UPD.busy) return;
    let info;
    try {
      info = await api().UpdateCheck();
    } catch (e) {
      if (manual) toast('Không kiểm tra được bản mới: ' + errText(e), true);
      return;
    }
    UPD.info = info;
    $('version').classList.toggle('has-update', !!info.newer);
    $('version').title = info.newer ? 'Có bản mới ' + info.latest : 'Kiểm tra bản mới';
    if (info.dev) {
      if (manual) toast('Bản build thử (' + info.current + '): không kiểm tra bản mới.');
      return;
    }
    if (!info.newer) {
      if (manual) toast('Bạn đang dùng bản mới nhất (' + info.latest + ').');
      return;
    }
    if ((!manual && pref('lo.skipUpdate') === info.latest) || $('update-dialog').open) return;
    openUpdate();
  }

  function openUpdate() {
    const info = UPD.info;
    $('update-sub').textContent = 'Bản ' + info.latest + ', bạn đang dùng ' + info.current.replace(/^v/, '') + '.';
    // Release text is Markdown; show it as plain text without the marks.
    $('update-notes').textContent = (info.notes || '').replace(/\*\*|`/g, '').replace(/^#+\s*/gm, '').trim();
    const warn = $('update-warn');
    if (info.can_update) {
      const open = [...S.tabs.values()].filter(isConnected).length;
      warn.hidden = !open;
      warn.textContent = open ? 'Đang có ' + open + ' phiên SSH mở: cập nhật sẽ đóng chúng. LawOps tự mở lại sau khi cài.' : '';
      $('update-go').textContent = 'Cập nhật ngay';
    } else {
      warn.hidden = false;
      warn.textContent = info.installed
        ? 'Bản mới chưa có bộ cài để tự cập nhật: hãy tải về từ trang phát hành.'
        : 'Đây là bản portable: tải bản mới về rồi thay thư mục cũ (dữ liệu vẫn giữ nguyên).';
      $('update-go').textContent = 'Mở trang tải về';
    }
    $('update-progress').hidden = true;
    $('update-bar').style.width = '0';
    updStatus('');
    setUpdBusy(false);
    const d = $('update-dialog');
    d.returnValue = '';
    d.showModal();
    $('update-go').focus();
  }

  async function runUpdate() {
    const info = UPD.info;
    if (!info || UPD.busy) return;
    if (!info.can_update) {
      api().OpenReleasePage(info.page);
      $('update-dialog').close();
      return;
    }
    setUpdBusy(true);
    $('update-progress').hidden = false;
    updStatus('Đang tải bộ cài…');
    try {
      await api().UpdateInstall();
      $('update-bar').style.width = '100%';
      updStatus('Đang cài đặt, LawOps sẽ tự mở lại…');
    } catch (e) {
      setUpdBusy(false);
      $('update-progress').hidden = true;
      updStatus('Không cập nhật được: ' + errText(e), true);
    }
  }

  function onUpdateProgress(done, total) {
    if (!total) return;
    const p = Math.min(100, Math.round(done * 100 / total));
    const mb = (n) => (n / 1048576).toFixed(1);
    $('update-bar').style.width = p + '%';
    updStatus('Đang tải… ' + p + '% (' + mb(done) + '/' + mb(total) + ' MB)');
  }

  function bindUpdate() {
    $('version').addEventListener('click', () => checkUpdate(true));
    $('update-go').addEventListener('click', runUpdate);
    $('update-skip').addEventListener('click', () => {
      if (UPD.info) pref('lo.skipUpdate', UPD.info.latest);
      $('update-dialog').close();
    });
    // While downloading, Esc does not close it: the update goes on.
    $('update-dialog').addEventListener('cancel', (e) => { if (UPD.busy) e.preventDefault(); });
    rt().EventsOn('update:progress', onUpdateProgress);
    setTimeout(() => checkUpdate(false), UPD_FIRST);
    setInterval(() => checkUpdate(false), UPD_EVERY);
  }

  // --------------------------------------------------------------- internet
  // A tab's server can use the internet through this computer, via
  // proxy-guard on the server (Go: desktop.Manager.InternetOn).
  const NET_TEXT = {
    '': 'Internet: tắt',
    starting: 'Đang bật Internet…',
    on: 'Internet: bật',
    stopping: 'Đang tắt Internet…',
  };

  function netState(tab) {
    return (tab && tab.state.internet && tab.state.internet.state) || '';
  }

  function hhmm(ms) {
    const d = new Date(ms);
    return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
  }

  function updateNet() {
    const tab = S.tabs.get(S.active);
    const btn = $('status-net');
    const ns = netState(tab);
    btn.hidden = !tab || (tab.state.state !== 'connected' && ns === '');
    if (btn.hidden) return;
    const net = tab.state.internet || {};
    let text = NET_TEXT[ns] || ns;
    if (ns === 'on' && net.until) text += ' · đến ' + hhmm(net.until);
    $('status-net-text').textContent = text;
    btn.className = 'status-net ' + (ns || 'off');
    btn.disabled = ns === 'stopping';
    btn.title = {
      '': 'Cho server dùng Internet qua máy này: chỉ các domain được phép trong config.yaml, tự tắt khi đóng tab.',
      starting: 'Bấm để huỷ',
      on: 'Bấm để tắt; server trở về như trước khi bật.\nChỉ cho phép: ' + (net.domains || []).join(', '),
      stopping: '',
    }[ns] || '';
  }

  function toggleInternet(tab) {
    if (!tab) return;
    const ns = netState(tab);
    if (ns === 'stopping') return;
    const call = ns === '' ? api().InternetOn(tab.id) : api().InternetOff(tab.id);
    call.catch((e) => toast(errText(e), true));
    tab.term.focus();
  }

  async function uninstallGuard(tab) {
    const yes = await confirmDialog('Gỡ proxy-guard?',
      `Gỡ proxy-guard, quy tắc sudoers và proxy-sweep.service khỏi ${tab.state.target}. `
      + 'Cần quyền sudo. Lần bật Internet sau sẽ cài lại.', 'Gỡ cài đặt', true);
    if (yes) api().UninstallGuard(tab.id).catch((e) => toast(errText(e), true));
  }

  // ------------------------------------------------------------------- init
  function bindUI() {
    $('quick-form').addEventListener('submit', (e) => {
      e.preventDefault();
      quickConnect($('quick-input'), $('quick-error'));
    });
    $('welcome-form').addEventListener('submit', (e) => {
      e.preventDefault();
      quickConnect($('welcome-input'), $('welcome-error'));
    });
    $('quick-input').setAttribute('list', 'recent-targets');
    $('welcome-input').setAttribute('list', 'recent-targets');
    $('quick-key-pick').addEventListener('click', () => pickQuickKey($('quick-input')));
    $('welcome-key-pick').addEventListener('click', () => pickQuickKey($('welcome-input')));
    for (const b of document.querySelectorAll('.key-chip-clear')) {
      b.addEventListener('click', () => {
        setQuickKey('');
        b.closest('form, .welcome-inner').querySelector('input').focus();
      });
    }

    $('new-session').addEventListener('click', () => openSessionDialog());
    $('status-net').addEventListener('click', () => toggleInternet(S.tabs.get(S.active)));
    $('tab-new').addEventListener('click', focusQuick);
    $('multi-toggle').addEventListener('click', () => toggleMulti());
    $('multi-off').addEventListener('click', () => toggleMulti(false));
    $('multi-all').addEventListener('click', () => {
      for (const t of S.tabs.values()) t.multi = true;
      renderTabs();
    });
    $('toggle-sidebar').addEventListener('click', () => toggleSidebar());
    $('open-config').addEventListener('click', () => {
      api().OpenConfigDir().catch((e) => toast(errText(e), true));
    });

    $('session-filter').addEventListener('input', (e) => {
      S.filter = e.target.value;
      renderSessions();
    });
    $('session-list').addEventListener('keydown', (e) => {
      const items = visibleSessions();
      if (!items.length) return;
      let i = items.findIndex((s) => s.id === S.selected);
      const cur = items[i];
      switch (e.key) {
        case 'ArrowDown': i = Math.min(items.length - 1, i + 1); break;
        case 'ArrowUp': i = Math.max(0, i - 1); break;
        case 'Home': i = 0; break;
        case 'End': i = items.length - 1; break;
        case 'Enter': if (cur) connectSession(cur); e.preventDefault(); return;
        case 'F2': if (cur) openSessionDialog(cur); e.preventDefault(); return;
        case 'Delete': if (cur) deleteSession(cur); e.preventDefault(); return;
        default: return;
      }
      e.preventDefault();
      selectSession(items[i].id);
    });

    $('session-form').addEventListener('submit', submitSession);
    $('session-form').elements.namedItem('save_too').addEventListener('change', showNameRow);
    $('session-dialog').querySelector('[data-close]').addEventListener('click', () => $('session-dialog').close());
    $('pick-key').addEventListener('click', async () => {
      try {
        const p = await api().PickKeyFile();
        if (p) $('session-form').elements.namedItem('key_path').value = p;
      } catch (e) {
        toast(errText(e), true);
      }
    });

    $('prompt-form').addEventListener('submit', (e) => {
      e.preventDefault();
      answerPrompt(true);
    });
    $('prompt-cancel').addEventListener('click', () => answerPrompt(false));
    $('prompt-dialog').addEventListener('cancel', (e) => {
      e.preventDefault(); // Esc
      answerPrompt(false);
    });

    $('menu').addEventListener('keydown', menuKey);
    document.addEventListener('mousedown', (e) => {
      if (!$('menu').hidden && !$('menu').contains(e.target)) hideMenu();
    });
    document.addEventListener('keydown', (e) => {
      // Terminals handle their own keys (see termKey). A key they used may
      // still bubble here after its terminal was disposed (Ctrl+Shift+W),
      // so handled keys are skipped by defaultPrevented, not by target.
      if (e.defaultPrevented) return;
      if (e.target instanceof Element && e.target.closest('.xterm, .menu')) return;
      if (modalOpen()) return; // tool windows leave the shortcuts on
      appShortcut(e);
    });
    window.addEventListener('blur', hideMenu);
    // No webview context menu outside text fields and terminals.
    document.addEventListener('contextmenu', (e) => {
      if (!(e.target instanceof Element) || !e.target.closest('input, textarea, .term')) e.preventDefault();
    });

    let fitTimer = 0;
    new ResizeObserver(() => {
      clearTimeout(fitTimer);
      fitTimer = setTimeout(() => S.tabs.forEach(fitTab), 30);
    }).observe($('stage'));
    setInterval(updateUptime, 1000);
  }

  async function init() {
    if (!window.go || !window.runtime || !window.Terminal || !window.FitAddon) {
      document.body.textContent = 'LawOps: không tải được thành phần giao diện.';
      return;
    }
    rt().EventsOn('tab:state', onTabState);
    rt().EventsOn('term:data', onData);
    rt().EventsOn('prompt', onPrompt);
    rt().EventsOn('prompt:done', withdrawPrompt);
    bindUI();
    bindFiles();
    bindTools();
    bindRun();
    bindNetCheck();
    bindDisk();
    bindTime();
    bindTun();
    bindFirewall();
    bindUsers();
    bindToolWins();
    bindUpdate();
    toggleSidebar(pref('lb.sidebarHidden') === '1');
    renderTargetHistory();
    renderQuickKey();
    showStage(false);
    updateStatus();
    try {
      const info = await api().Info();
      $('version').textContent = info.version;
      $('open-config').title = info.config_dir;
    } catch (_) { /* optional */ }
    await loadSessions();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
