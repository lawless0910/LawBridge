// Stand-in for the Go side (Wails bindings and runtime) in the UI tests run
// by scripts/uitest.ps1. Records every call and lets tests emit events.
// Not part of the app: it lives outside frontend/, which is embedded.
(() => {
  const handlers = {};
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const b64 = (s) => {
    let bin = '';
    for (const b of new TextEncoder().encode(s)) bin += String.fromCharCode(b);
    return btoa(bin);
  };

  const T = {
    calls: [], // { name, args }
    terms: [], // every xterm Terminal the app creates
    clipboard: '',
    emitted: {}, // tab id -> bytes sent as term:data
    inflight: 0,
    maxInflight: 0,
    lastTab: '',
    lastSaved: '',
    pickResult: '', // what the key file dialog returns ('' = cancelled)
    sessions: [
      { id: 's1', name: 'alpha', host: '10.10.0.11', port: 22, user: 'root', key_path: '' },
      { id: 's2', name: 'beta', host: 'fd00::25', port: 2222, user: 'admin', key_path: '' },
    ],
    emit(name, ...args) {
      (handlers[name] || []).forEach((f) => f(...args));
    },
    data(id, s) {
      T.emitted[id] = (T.emitted[id] || 0) + new TextEncoder().encode(s).length;
      T.emit('term:data', id, b64(s));
    },
  };
  window.__lb = T;
  const record = (name, ...args) => T.calls.push({ name, args });

  // xterm's UMD bundle assigns globalThis.Terminal; wrap it to keep instances.
  let Wrapped;
  Object.defineProperty(window, 'Terminal', {
    configurable: true,
    get: () => Wrapped,
    set(Real) {
      Wrapped = class extends Real {
        constructor(o) {
          super(o);
          T.terms.push(this);
        }
      };
    },
  });

  window.runtime = {
    EventsOn(name, cb) {
      (handlers[name] = handlers[name] || []).push(cb);
      return () => {};
    },
    ClipboardGetText: async () => T.clipboard,
    ClipboardSetText: async (t) => {
      T.clipboard = t;
      return true;
    },
    WindowSetTitle: (t) => record('WindowSetTitle', t),
  };

  let n = 0;
  window.go = { main: { App: {
    Info: async () => ({ version: 'vTEST', config_dir: 'C:\\cfg' }),
    ListSessions: async () => T.sessions.slice().sort((a, b) => a.name.localeCompare(b.name)),
    SaveSession: async (s) => {
      record('SaveSession', s);
      const saved = { ...s, id: s.id || 'saved' + (++n), port: s.port || 22, name: s.name || `${s.user}@${s.host}` };
      T.sessions = T.sessions.filter((x) => x.id !== saved.id).concat(saved);
      T.lastSaved = saved.id;
      return saved;
    },
    DeleteSession: async (id) => {
      record('DeleteSession', id);
      T.sessions = T.sessions.filter((x) => x.id !== id);
    },
    Connect: async (req) => {
      record('Connect', req);
      // Same message as desktop.Manager.Connect.
      if (req.target !== undefined && !req.target.includes('@')) throw 'hãy nhập cả user, ví dụ root@10.0.0.5';
      const s = T.sessions.find((x) => x.id === req.session_id);
      const id = 'tab' + (++n);
      const st = {
        id,
        title: s ? s.name : req.target,
        target: s ? `${s.user}@${s.host}` : req.target,
        session_id: req.session_id || '',
        state: 'connecting',
      };
      T.lastTab = id;
      // As with Wails, events emitted during the Go call reach the page
      // before the call's result does.
      T.emit('tab:state', { ...st });
      T.data(id, 'Đang kết nối…\r\n');
      return st;
    },
    Reconnect: async (...a) => record('Reconnect', ...a),
    // Wails runs bound calls concurrently; a random delay makes any
    // unserialized writes arrive out of order.
    Write: async (id, data) => {
      T.inflight++;
      T.maxInflight = Math.max(T.maxInflight, T.inflight);
      await sleep(Math.random() * 8);
      record('Write', id, data);
      T.inflight--;
    },
    WriteBinary: async (...a) => record('WriteBinary', ...a),
    Resize: async (...a) => record('Resize', ...a),
    Ack: async (...a) => record('Ack', ...a),
    CloseTab: async (...a) => record('CloseTab', ...a),
    AnswerPrompt: async (...a) => record('AnswerPrompt', ...a),
    PickKeyFile: async () => {
      record('PickKeyFile');
      return T.pickResult;
    },
    OpenConfigDir: async () => {},
    InternetOn: async (...a) => record('InternetOn', ...a),
    InternetOff: async (...a) => record('InternetOff', ...a),
    UninstallGuard: async (...a) => record('UninstallGuard', ...a),
  } } };
})();
