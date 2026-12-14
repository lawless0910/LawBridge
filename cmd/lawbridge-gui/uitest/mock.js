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
    pickFiles: [], // what the upload dialog returns
    pickDir: '', // what the download folder dialog returns
    asRoot: false, // FilesSudo was called; /root opens only then
    net: { // what NetOpen returns
      os: 'Ubuntu 24.04 LTS', backend: 'netplan', backend_name: 'netplan', ssh_addr: '10.0.0.5', ssh_iface: 'eth0', version: 'v1', notes: [],
      links: [
        { name: 'lo', kind: 'loopback', mac: '', state: 'unknown', carrier: true, speed: 0, mtu: 65536, master: '', addrs: [] },
        { name: 'eth0', kind: 'ethernet', mac: '00:00:00:00:00:01', state: 'up', carrier: true, speed: 1000, mtu: 1500, master: '', addrs: ['10.0.0.5/24'] },
        { name: 'eth1', kind: 'ethernet', mac: '00:00:00:00:00:02', state: 'down', carrier: false, speed: 0, mtu: 1500, master: '', addrs: [] },
        { name: 'eth2', kind: 'ethernet', mac: '00:00:00:00:00:03', state: 'up', carrier: true, speed: 10000, mtu: 1500, master: '', addrs: null },
      ],
      ifaces: [{ name: 'eth0', kind: 'ethernet', dhcp4: false, dhcp6: false, addrs: ['10.0.0.5/24'], gateway4: '10.0.0.1', gateway6: '', dns: ['1.1.1.1'], search: null, mtu: 0, routes: null,
        members: null, bond_mode: '', bond_miimon: 0, bond_lacp: '', bond_hash: '', bond_primary: '', vlan_link: '', vlan_id: 0, stp: false, kept: ['optional'] }],
    },
    fs: {
      '/home/me': [
        { name: 'logs', dir: true, link: false, size: 0, mode: 'drwxr-xr-x', mtime: 1765000000000 },
        { name: 'a.txt', dir: false, link: false, size: 2048, mode: '-rw-r--r--', mtime: 1765000000000 },
        { name: 'b.tar.gz', dir: false, link: false, size: 5 << 20, mode: '-rw-r--r--', mtime: 1765000000000 },
      ],
      '/home/me/logs': [],
      '/root': [{ name: 'secret', dir: false, link: false, size: 10, mode: '-rw-------', mtime: 1765000000000 }],
      '/home': [{ name: 'me', dir: true, link: false, size: 0, mode: 'drwxr-xr-x', mtime: 1765000000000 }],
    },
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
    Retarget: async (id, req) => {
      record('Retarget', id, req);
      if (req.target !== undefined && !req.target.includes('@')) throw 'hãy nhập cả user, ví dụ root@10.0.0.5';
      const s = T.sessions.find((x) => x.id === req.session_id);
      const st = {
        id,
        title: s ? s.name : req.target,
        target: s ? `${s.user}@${s.host}` : req.target,
        session_id: req.session_id || '',
        state: 'connecting',
      };
      T.emit('tab:state', { ...st });
      return st;
    },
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

    // File browser: T.fs maps a folder to its entries.
    ListDir: async (id, p) => {
      record('ListDir', id, p);
      const path = p === '' ? '/home/me' : p.replace(/\/[^/]+\/\.\.$/, '') || '/';
      if (!T.fs[path]) throw `${path} không tồn tại`;
      if (path === '/root' && !T.asRoot) throw 'Không có quyền mở /root';
      return { path, entries: T.fs[path].slice(), root: T.asRoot };
    },
    MakeDir: async (id, p) => {
      record('MakeDir', id, p);
      const i = p.lastIndexOf('/');
      T.fs[p.slice(0, i) || '/'].unshift({ name: p.slice(i + 1), dir: true, link: false, size: 0, mode: 'drwxr-xr-x', mtime: Date.now() });
      T.fs[p] = [];
    },
    NewFile: async (...a) => record('NewFile', ...a),
    RenameFile: async (...a) => record('RenameFile', ...a),
    DeleteFiles: async (...a) => record('DeleteFiles', ...a),
    UploadConflicts: async (id, local, dir) => {
      record('UploadConflicts', id, local, dir);
      const names = new Set((T.fs[dir] || []).map((e) => e.name));
      return local.map((l) => l.split(/[\\/]/).pop()).filter((n) => names.has(n));
    },
    Upload: async (id, local, dir) => {
      record('Upload', id, local, dir);
      return { id: 'x' + (++n), tab_id: id, kind: 'upload', name: local[0], dest: dir, done: 0, total: 100, files: 0, state: 'running' };
    },
    Download: async (id, remote, dir) => {
      record('Download', id, remote, dir);
      T.lastXfer = 'x' + (++n);
      return { id: T.lastXfer, tab_id: id, kind: 'download', name: remote[0], dest: dir, done: 0, total: 100, files: 0, state: 'running' };
    },
    FilesSudo: async (id) => {
      record('FilesSudo', id);
      T.asRoot = true;
    },
    FilesUser: async (id) => {
      record('FilesUser', id);
      T.asRoot = false;
    },
    NetOpen: async (id) => {
      record('NetOpen', id);
      return JSON.parse(JSON.stringify(T.net));
    },
    NetPreview: async (id, want) => {
      record('NetPreview', id, want);
      return { text: 'Sửa file /etc/netplan/50.yaml\n- a\n+ b', warnings: ['Thay đổi này đụng tới eth0'] };
    },
    NetApply: async (id, want, version) => {
      record('NetApply', id, want, version);
      return { info: { ...JSON.parse(JSON.stringify(T.net)), version: 'v2', ifaces: want }, output: 'NETCFG-OK', lost: false };
    },
    NetClose: async (...a) => record('NetClose', ...a),
    CancelTransfer: async (...a) => record('CancelTransfer', ...a),
    PickUploadFiles: async () => T.pickFiles,
    PickUploadFolder: async () => '',
    PickDownloadDir: async (last) => {
      record('PickDownloadDir', last);
      return T.pickDir;
    },
    OpenLocalFolder: async (...a) => record('OpenLocalFolder', ...a),
  } } };
})();
