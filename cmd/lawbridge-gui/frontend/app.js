// LawBridge desktop UI. Talks to Go through window.go.main.App (bound
// methods returning Promises) and window.runtime events. No build step.
(() => {
  'use strict';

  const api = () => window.go.main.App;
  const rt = () => window.runtime;
  const $ = (id) => document.getElementById(id);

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

  let toastTimer = 0;
  function toast(msg, isError) {
    const t = $('toast');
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

  function openSessionDialog(sess, prefill) {
    editing = sess || null;
    const f = $('session-form');
    const fld = (n) => f.elements.namedItem(n);
    const v = sess || prefill || {};
    $('session-title').textContent = sess ? 'Sửa server' : 'Thêm server';
    fld('name').value = v.name || '';
    fld('host').value = v.host || '';
    fld('port').value = v.port && v.port !== 22 ? String(v.port) : '';
    fld('user').value = v.user || '';
    fld('key_path').value = v.key_path || '';
    fld('jump').value = v.jump || '';
    $('session-error').hidden = true;
    $('session-dialog').showModal();
    (v.host ? fld('name') : fld('host')).focus();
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
    try {
      const saved = await api().SaveSession({
        id: editing ? editing.id : '',
        name: fld('name').value.trim(),
        host,
        port,
        user,
        key_path: fld('key_path').value.trim(),
        jump: fld('jump').value.trim(),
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
    for (const t of $('stage').querySelectorAll('.term')) t.classList.toggle('active', t === el);
  }

  async function openTab(req) {
    const el = h('div', { class: 'term' });
    $('stage').append(el);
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
      el.remove();
      if (S.tabs.has(S.active)) activate(S.active);
      else showStage(S.tabs.size > 0);
      throw e;
    }
    const tab = {
      id: st.id, req, state: st, el, term, fit,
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
    renderTabs();
    if (S.active === s.id) updateStatus();
  }

  function activate(id) {
    const tab = S.tabs.get(id);
    if (!tab) return;
    S.active = id;
    showTerm(tab.el);
    showStage(true);
    renderTabs();
    tab.btn.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    updateStatus();
    requestAnimationFrame(() => {
      fitTab(tab);
      if (S.active === id && !document.querySelector('dialog[open]')) tab.term.focus();
    });
  }

  function fitTab(tab) {
    try { tab.fit.fit(); } catch (_) { /* not measurable */ }
  }

  function closeTab(id) {
    const tab = S.tabs.get(id);
    if (!tab) return;
    const idx = S.order.indexOf(id);
    S.tabs.delete(id);
    S.order.splice(idx, 1);
    S.closed.add(id);
    S.early.delete(id);
    S.prompts = S.prompts.filter((p) => p.tab_id !== id);
    clearTimeout(tab.ackTimer);
    clearTimeout(tab.resizeTimer);
    clearTimeout(tab.copyTimer);
    tab.queue.length = 0;
    api().CloseTab(id).catch(() => {});
    tab.term.dispose();
    tab.el.remove();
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
    if (!s.session_id) {
      items.push({
        label: 'Lưu thành server…',
        run: () => openSessionDialog(null, { ...splitTarget(s.target), name: '', key_path: tab.req.key_path || '' }),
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
    }
    renderMulti();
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
    d.showModal();
    return closed(d).then((rv) => rv === 'ok');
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
    updateUptime();
    const title = tab ? `${s.title} — LawBridge` : 'LawBridge';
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
    $('status-uptime').textContent = text;
    $('status-uptime').title = text ? 'Thời gian kết nối' : '';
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
      if (document.querySelector('dialog[open]')) return;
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
      document.body.textContent = 'LawBridge: không tải được thành phần giao diện.';
      return;
    }
    rt().EventsOn('tab:state', onTabState);
    rt().EventsOn('term:data', onData);
    rt().EventsOn('prompt', onPrompt);
    rt().EventsOn('prompt:done', withdrawPrompt);
    bindUI();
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
