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
    update: { current: 'vTEST', dev: true }, // what UpdateCheck returns
    updateFail: '', // UpdateInstall fails with this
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
    health: {
      host: 'web01', os: 'Ubuntu 24.04 LTS', kernel: '6.8.0', uptime: 93784, load: [3.5, 2.5, 1.0], cpus: 2, cpu_model: 'Xeon', cpu_use: 37.4,
      mem_total: 8 * 2 ** 30, mem_available: 2 * 2 ** 30, swap_total: 0, swap_free: 0,
      disks: [{ mount: '/', device: '/dev/sda2', type: 'ext4', size: 100e9, used: 92e9, avail: 8e9, inodes_pct: 5 }],
      top_cpu: [{ pid: 812, user: 'mysql', cpu: 55.5, mem: 20.1, rss: 800 << 20, cmd: '/usr/sbin/mysqld' }], top_mem: null,
      failed: [{ name: 'nginx.service', description: 'Web server' }],
      timezone: 'Asia/Ho_Chi_Minh', time_synced: true, ntp: true, time_known: true, now: 0, reboot_required: false, sessions: 2,
      warnings: [{ level: 'err', text: 'Ổ / đã dùng 92% (còn 7.5 GB)' }, { level: 'err', text: '1 service lỗi: nginx.service' }],
    },
    services: [
      { name: 'cron.service', description: 'Regular background program processing daemon', load: 'loaded', active: 'active', sub: 'running', enabled: 'enabled' },
      { name: 'nginx.service', description: 'Web server', load: 'loaded', active: 'failed', sub: 'failed', enabled: 'enabled' },
      { name: 'redis.service', description: '', load: 'loaded', active: 'inactive', sub: 'dead', enabled: 'disabled' },
      { name: 'ssh.service', description: 'OpenBSD Secure Shell server', load: 'loaded', active: 'active', sub: 'running', enabled: 'enabled' },
    ],
    svcInit: 'systemd',
    states: {}, // tab id -> last tab:state emitted
    scripts: [{ id: 'sc1', name: 'disk', body: 'df -h /', sudo: false }],
    logMore: [], // what the next SvcLog with a cursor returns
    users: { // what UsersOpen returns: logged in as admin
      me: 'admin', sudo_ok: true, sudo_group: 'sudo', sudo_dir: true, busybox: false,
      sshd: { known: true, root_login: 'without-password', password: 'no', pubkey: 'yes', use_pam: 'yes' },
      shells: ['/bin/sh', '/bin/bash', '/usr/sbin/nologin'], tools: ['useradd', 'usermod', 'userdel', 'chpasswd', 'chage', 'gpasswd'],
      users: [
        { name: 'root', uid: 0, gid: 0, home: '/root', shell: '/bin/bash', groups: ['root'], password: 'set', expired: false, sudo: 'root', keys: [], system: false, login: true, me: false },
        { name: 'daemon', uid: 1, gid: 1, home: '/usr/sbin', shell: '/usr/sbin/nologin', groups: ['daemon'], password: 'none', expired: false, sudo: '', keys: [], system: true, login: false, me: false },
        { name: 'admin', uid: 1000, gid: 1000, gecos: 'Admin', home: '/home/admin', shell: '/bin/bash', groups: ['admin', 'sudo'], password: 'set', expired: false, sudo: 'group:sudo',
          last: 'pts/0 10.0.0.1 Tue Dec 16 10:00:00 +0700 2025', keys: [{ type: 'ssh-ed25519', fingerprint: 'SHA256:adminkey', comment: 'me@laptop', blob: 'AAAAadmin' }], system: false, login: true, me: true },
        { name: 'bob', uid: 1001, gid: 1001, home: '/home/bob', shell: '/bin/bash', groups: ['bob'], password: 'none', expired: false, sudo: '',
          keys: [{ type: 'ssh-rsa', bits: 4096, fingerprint: 'SHA256:bobkey', comment: 'bob@pc', blob: 'AAAAbob' }, { bad: 'not a key' }],
          perm: ['~/.ssh có quyền 775: nhóm hoặc người khác ghi được'], system: false, login: true, me: false },
      ],
    },
    tunnels: [], // saved tunnels
    tunRunning: {}, // tab id -> running tunnels
    time: { // what TimeOpen returns: a server 5 minutes slow with chrony running
      init: 'systemd', hostname: 'web01', static: 'web01', fqdn: 'web01.corp.local', hosts: ['127.0.1.1 web01.corp.local web01'],
      timezone: 'Etc/UTC', now: Math.floor(Date.now() / 1000) - 300, local: '', skew: -300,
      ntp_kind: 'chrony', ntp_service: 'chronyd', ntp_running: true, ntp_enabled: 'enabled', synced: 'no',
      servers: ['/etc/chrony.conf: pool 2.pool.ntp.org iburst'], sync_detail: 'Leap status     : Not synchronised',
      pve: false, cloud_init: 'cloudinit', zones: ['Asia/Ho_Chi_Minh', 'Asia/Tokyo', 'Etc/UTC', 'UTC'], tools: ['hostnamectl', 'timedatectl', 'chronyc'],
    },
    disk: { // what DiskOpen returns: a VM disk with / on LVM, grown in the hypervisor
      os: 'ubuntu debian', lvm: true, version: 'v1', mdstat: '', tools: ['growpart', 'resize2fs', 'pvresize', 'lvextend'],
      blocks: [
        { name: 'sda', path: '/dev/sda', kind: 'disk', size: 40 * 2 ** 30, holders: ['sda1', 'sda2', 'sda3'], ro: false, rotational: false, model: 'QEMU HARDDISK', rescan: 'scsi', pt_type: 'gpt', free_end: 10 * 2 ** 30 },
        { name: 'sda1', path: '/dev/sda1', kind: 'part', size: 512 * 2 ** 20, parent: 'sda', number: 1, start: 2 ** 20, fs_type: 'vfat', mounts: ['/boot/efi'], fs_size: 511 * 2 ** 20, fs_used: 6 * 2 ** 20, fs_avail: 505 * 2 ** 20 },
        { name: 'sda2', path: '/dev/sda2', kind: 'part', size: 2 ** 30, parent: 'sda', number: 2, start: 513 * 2 ** 20, fs_type: 'ext4', uuid: 'b00t', mounts: ['/boot'], fs_size: 0.9 * 2 ** 30, fs_used: 0.2 * 2 ** 30, fs_avail: 0.7 * 2 ** 30 },
        { name: 'sda3', path: '/dev/sda3', kind: 'part', size: 28.5 * 2 ** 30, parent: 'sda', number: 3, start: 1537 * 2 ** 20, fs_type: 'LVM2_member', vg: 'ubuntu-vg', holders: ['dm-0'], free_after: 10 * 2 ** 30 },
        { name: 'loop0', path: '/dev/loop0', kind: 'loop', size: 64 * 2 ** 20, ro: true, fs_type: 'squashfs', mounts: ['/snap/core22/1'], rescan: 'loop' },
        { name: 'dm-0', path: '/dev/mapper/ubuntu--vg-ubuntu--lv', kind: 'lvm', size: 28.5 * 2 ** 30, slaves: ['sda3'], dm_name: 'ubuntu--vg-ubuntu--lv', dm_type: 'LVM', vg: 'ubuntu-vg', lv: 'ubuntu-lv',
          fs_type: 'ext4', uuid: 'r00t', mounts: ['/'], fs_size: 28 * 2 ** 30, fs_used: 25.75 * 2 ** 30, fs_avail: 2.25 * 2 ** 30 },
      ],
      vgs: [{ name: 'ubuntu-vg', size: 28.5 * 2 ** 30, free: 0, extent: 4 * 2 ** 20, attr: 'wz--n-',
        pvs: [{ block: 'sda3', path: '/dev/sda3', vg: 'ubuntu-vg', size: 28.5 * 2 ** 30, free: 0, dev_size: 28.5 * 2 ** 30 + 2 ** 20, pe_start: 2 ** 20 }],
        lvs: [{ name: 'ubuntu-lv', vg: 'ubuntu-vg', size: 28.5 * 2 ** 30, attr: '-wi-ao----', segtype: 'linear', block: 'dm-0' }] }],
      fstab: [{ spec: '/dev/disk/by-uuid/r00t', mount: '/', type: 'ext4', options: 'defaults' }, { spec: 'UUID=b00t', mount: '/boot', type: 'ext4', options: 'defaults' }],
    },
    diskFailAt: -1, // the step DiskStep fails
    fw: { // what FwOpen returns: ufw on, deny by default
      backend: 'ufw', available: ['ufw', 'iptables'], enabled: true, policy: 'deny', ssh_port: 22, ssh_client: '10.0.0.5', os: 'ubuntu', version: 'v1',
      rules: [
        { id: 'ufw|allow 22/tcp', dir: 'in', action: 'allow', proto: 'tcp', ports: '22', text: 'ufw allow 22/tcp' },
        { id: 'ufw|deny from 1.2.3.4', dir: 'in', action: 'deny', source: '1.2.3.4', text: 'ufw deny from 1.2.3.4' },
      ],
      managed: [{ by: 'docker', chains: ['iptables DOCKER'] }], raw: [{ title: 'ufw status verbose', text: 'Status: active' }], notes: [], persist: 'ufw lưu quy tắc của nó.',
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
      if (name === 'tab:state') T.states[args[0].id] = args[0];
      (handlers[name] || []).forEach((f) => f(...args));
    },
    data(id, s) {
      T.emitted[id] = (T.emitted[id] || 0) + new TextEncoder().encode(s).length;
      T.emit('term:data', id, b64(s));
    },
  };
  window.__lb = T;
  // Headless Edge runs without a GPU; let the app use software WebGL so
  // that its WebGL renderer is tested too.
  window.__lbSoftwareGL = true;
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
    UpdateCheck: async () => { record('UpdateCheck'); return { ...T.update }; },
    UpdateInstall: async () => {
      record('UpdateInstall');
      if (T.updateFail) throw new Error(T.updateFail);
      T.emit('update:progress', 5 * 1048576, 10 * 1048576);
      T.emit('update:progress', 10 * 1048576, 10 * 1048576);
    },
    OpenReleasePage: async (url) => record('OpenReleasePage', url),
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
    Health: async (id) => {
      record('Health', id);
      return JSON.parse(JSON.stringify(T.health));
    },
    SvcOpen: async (id) => {
      record('SvcOpen', id);
      return { init: T.svcInit, journal: T.svcInit === 'systemd', services: JSON.parse(JSON.stringify(T.services)) };
    },
    SvcDetail: async (id, unit) => {
      record('SvcDetail', id, unit);
      const s = T.services.find((x) => x.name === unit);
      if (!s) throw new Error('không đọc được service');
      return { ...s, path: '/usr/lib/systemd/system/' + unit, pid: s.active === 'active' ? 812 : 0, since: 'Mon 2026-12-14 08:00:01 +07',
        memory: 50 << 20, tasks: 3, restarts: 0, result: s.active === 'failed' ? 'exit-code' : 'success', unit: '[Service]\nExecStart=/usr/sbin/' + unit, init: T.svcInit, status: T.svcInit === 'systemd' ? '' : ' * status: ' + s.active };
    },
    SvcLog: async (id, q) => {
      record('SvcLog', id, q);
      if (q.cursor) return { lines: T.logMore.splice(0), cursor: q.cursor + '+' };
      return { source: T.svcInit === 'systemd' ? 'journal' : '/var/log/messages (lines naming ' + q.unit + ')', lines: [`${q.unit}: started`, `${q.unit}: error: bind failed`, `${q.unit}: warning: slow`], cursor: 'c1' };
    },
    SvcAction: async (id, action, unit) => {
      record('SvcAction', id, action, unit);
      const s = T.services.find((x) => x.name === unit);
      if (action === 'start' || action === 'restart') Object.assign(s, { active: 'active', sub: 'running' });
      if (action === 'stop') Object.assign(s, { active: 'inactive', sub: 'dead' });
      return { ok: true, output: '', detail: { ...s, path: '', pid: 812, since: '', memory: -1, tasks: -1, restarts: 0, result: 'success', unit: '' } };
    },
    SvcClose: async (...a) => record('SvcClose', ...a),
    RunStart: async (req) => {
      record('RunStart', req);
      const id = 'run' + T.calls.filter((c) => c.name === 'RunStart').length;
      // Output can beat RunStart's answer: the UI must keep it.
      T.emit('run:out', id, req.tabs[0], 'early \x1b[32mgreen\x1b[0m\n');
      const tabs = T.states;
      return { id, targets: req.tabs.map((t) => ({ tab: t, title: tabs[t] ? tabs[t].title : t, target: tabs[t] ? tabs[t].target : '' })) };
    },
    RunStop: async (...a) => record('RunStop', ...a),
    NetCheckStart: async (id, req, sudo) => {
      record('NetCheckStart', id, req, sudo);
      const run = 'nc' + T.calls.filter((c) => c.name === 'NetCheckStart').length;
      T.emit('run:out', run, id, '\n== early\n');
      return { id: run, targets: [{ tab: id, title: '', target: '' }] };
    },
    ListScripts: async () => JSON.parse(JSON.stringify(T.scripts)),
    SaveScript: async (s) => {
      record('SaveScript', s);
      const i = T.scripts.findIndex((x) => x.id === s.id);
      const saved = { ...s, id: s.id || 'sc' + (T.scripts.length + 1) };
      if (i >= 0) T.scripts[i] = saved; else T.scripts.push(saved);
      return saved;
    },
    DeleteScript: async (id) => {
      record('DeleteScript', id);
      T.scripts = T.scripts.filter((x) => x.id !== id);
    },
    DiskOpen: async (id) => {
      record('DiskOpen', id);
      return JSON.parse(JSON.stringify(T.disk));
    },
    DiskRescan: async (id, name) => {
      record('DiskRescan', id, name);
      const b = T.disk.blocks.find((x) => x.name === name);
      if (b) b.size += 10 * 2 ** 30;
      return JSON.parse(JSON.stringify(T.disk));
    },
    DiskPlan: async (id, target, mib) => {
      record('DiskPlan', id, target, mib);
      if (target !== 'dm-0') throw new Error('/dev/' + target + ': không còn chỗ trống để nới');
      const lv = 'ubuntu-vg/ubuntu-lv';
      const steps = mib ? [] : [{ kind: 'growpart', title: 'Nới phân vùng /dev/sda3', cmd: 'growpart /dev/sda 3' }, { kind: 'pvresize', title: 'Nới PV /dev/sda3', cmd: 'pvresize /dev/sda3' }];
      steps.push({ kind: 'lvextend', title: 'Nới LV', cmd: mib ? `lvextend -L +${mib}m ${lv}` : 'lvextend -l +100%FREE ' + lv },
        { kind: 'growfs', title: 'Nới filesystem ext4 (/)', cmd: 'resize2fs /dev/mapper/ubuntu--vg-ubuntu--lv' });
      T.diskPlan = { id: 'p' + (++n), target, what: 'LV ' + lv, steps, notes: mib ? [] : ['VG còn trống 0 B: nới PV trước.'], size: 28.5 * 2 ** 30,
        gain: mib ? mib * 2 ** 20 : 10 * 2 ** 30, max: 10 * 2 ** 30, amount: true, version: 'v1' };
      return JSON.parse(JSON.stringify(T.diskPlan));
    },
    DiskStep: async (id, plan, i) => {
      record('DiskStep', id, plan, i);
      await sleep(5);
      if (i === T.diskFailAt) return { ok: false, output: 'Insufficient free space', last: true };
      return { ok: true, output: 'done ' + T.diskPlan.steps[i].kind, last: i === T.diskPlan.steps.length - 1 };
    },
    DiskClose: async (...a) => record('DiskClose', ...a),
    TimeOpen: async (id) => {
      record('TimeOpen', id);
      return JSON.parse(JSON.stringify(T.time));
    },
    TimeAction: async (id, c) => {
      record('TimeAction', id, c);
      await sleep(5);
      const x = T.time;
      if (c.action === 'hostname') {
        if (x.pve) throw new Error('đây là node Proxmox VE');
        x.hostname = x.static = c.value;
        x.hosts = ['127.0.1.1 ' + c.value];
      }
      if (c.action === 'timezone') x.timezone = c.value;
      if (c.action === 'ntp') x.ntp_running = c.on;
      if (c.action === 'clock') x.skew = 0;
      if (c.action === 'servers') {
        if (c.servers.includes('bad')) return { ok: false, output: 'Không thấy file cấu hình chrony.', state: JSON.parse(JSON.stringify(x)) };
        x.servers = c.servers.length ? c.servers.map((s) => '/etc/chrony.conf: server ' + s + ' iburst') : ['/etc/chrony.conf: pool 2.pool.ntp.org iburst'];
      }
      return { ok: true, output: 'done ' + c.action, state: JSON.parse(JSON.stringify(x)) };
    },
    TimeClose: async (...a) => record('TimeClose', ...a),
    ListTunnels: async (sid) => {
      record('ListTunnels', sid);
      return JSON.parse(JSON.stringify(T.tunnels.filter((t) => t.session_id === sid).sort((a, b) => a.port - b.port)));
    },
    SaveTunnel: async (t) => {
      record('SaveTunnel', JSON.parse(JSON.stringify(t)));
      if (T.tunnels.some((x) => x.id !== t.id && x.session_id === t.session_id && x.port === t.port)) throw new Error(`server này đã có tunnel ở cổng ${t.port}`);
      const saved = Object.assign({}, t, { id: t.id || 'tu' + (++n) });
      const i = T.tunnels.findIndex((x) => x.id === saved.id);
      if (i >= 0) T.tunnels[i] = saved; else T.tunnels.push(saved);
      return JSON.parse(JSON.stringify(saved));
    },
    DeleteTunnel: async (id) => {
      record('DeleteTunnel', id);
      T.tunnels = T.tunnels.filter((x) => x.id !== id);
    },
    TunnelStart: async (tab, s) => {
      record('TunnelStart', tab, JSON.parse(JSON.stringify(s)));
      const l = T.tunRunning[tab] || (T.tunRunning[tab] = []);
      if (s.port && l.some((x) => x.port === s.port)) throw new Error(`không mở được cổng ${s.port} trên máy này`);
      const x = Object.assign({}, s, { id: s.id || 'rt' + (++n), conns: 0, total: 0, in: 0, out: 0, failed: 0, last_error: '', since: Date.now() });
      x.port = s.port || 50000 + n;
      x.addr = '127.0.0.1:' + x.port;
      l.push(x);
      return JSON.parse(JSON.stringify(x));
    },
    TunnelStop: async (tab, id) => {
      record('TunnelStop', tab, id);
      T.tunRunning[tab] = (T.tunRunning[tab] || []).filter((x) => x.id !== id);
    },
    TunnelList: async (tab) => JSON.parse(JSON.stringify(T.tunRunning[tab] || [])),
    UsersOpen: async (id) => {
      record('UsersOpen', id);
      return JSON.parse(JSON.stringify(T.users));
    },
    UsersAction: async (id, c) => {
      record('UsersAction', id, JSON.parse(JSON.stringify(c)));
      await sleep(5);
      const x = T.users;
      const u = x.users.find((v) => v.name === (c.user || (c.new && c.new.name)));
      const res = (ok, output) => ({ ok, output, state: JSON.parse(JSON.stringify(x)) });
      switch (c.action) {
        case 'addkey':
          u.keys.push({ type: 'ssh-ed25519', fingerprint: 'SHA256:new' + u.keys.length, comment: c.key.split(' ')[2] || '', blob: 'AAAAnew' + u.keys.length });
          return res(true, 'Đã thêm key cho ' + u.name + '.');
        case 'rmkey':
          u.keys = u.keys.filter((k) => k.blob !== c.blob);
          return res(true, 'Đã xoá key.');
        case 'password':
          if (c.password === 'weak') return res(false, 'BAD PASSWORD: The password is shorter than 8 characters');
          u.password = 'set';
          return res(true, 'Đã đặt mật khẩu cho ' + u.name + '.');
        case 'lock': u.expired = true; return res(true, 'Đã khoá.');
        case 'unlock': u.expired = false; return res(true, 'Đã mở khoá.');
        case 'sudo': u.sudo = c.on ? 'group:sudo' : ''; return res(true, 'ok');
        case 'delete':
          x.users = x.users.filter((v) => v.name !== c.user);
          return res(true, 'Đã xoá user ' + c.user + '.');
        case 'create':
          x.users.push({ name: c.new.name, uid: 1003, gid: 1003, gecos: c.new.gecos, home: '/home/' + c.new.name, shell: c.new.shell, groups: [c.new.name],
            password: c.password ? 'set' : 'none', expired: false, sudo: c.new.sudo ? 'group:sudo' : '', keys: [], system: false, login: true, me: false });
          return res(true, 'Đã tạo user ' + c.new.name + '.');
      }
      throw new Error('không rõ thao tác');
    },
    UsersClose: async (...a) => record('UsersClose', ...a),
    // The firewall tool: ufw on, a change pending once applied.
    FwOpen: async (id) => {
      record('FwOpen', id);
      return JSON.parse(JSON.stringify(T.fw));
    },
    FwPlan: async (id, c) => {
      record('FwPlan', id, c);
      if (c.op === 'deny-source' && c.source === '10.0.0.5') throw new Error('thay đổi này sẽ chặn chính kết nối SSH đang dùng (10.0.0.5 → cổng 22), nên không làm');
      const cmd = c.op === 'delete' ? 'ufw delete ' + c.rule.slice(4) : `ufw allow ${c.ports}/${c.proto}`;
      T.fwPlan = { id: 'fp' + (++n), summary: c.op === 'delete' ? 'Xoá quy tắc' : 'Mở cổng ' + c.ports, commands: [cmd], notes: [], persist: 'ufw lưu quy tắc của nó.', save: [], seconds: 60 };
      return JSON.parse(JSON.stringify(T.fwPlan));
    },
    FwApply: async (id, plan) => {
      record('FwApply', id, plan);
      await sleep(5);
      T.fw.rules.push({ id: 'ufw|allow 8443/tcp', dir: 'in', action: 'allow', proto: 'tcp', ports: '8443', text: 'ufw allow 8443/tcp' });
      T.fw.pending_dir = '/run/fw-rollback.Ab12Cd';
      T.fw.deadline = Date.now() + 60000;
      return { view: JSON.parse(JSON.stringify(T.fw)), output: 'Rule added', lost: false };
    },
    FwKeep: async (id) => {
      record('FwKeep', id);
      T.fw.pending_dir = '';
      T.fw.deadline = 0;
      return { view: JSON.parse(JSON.stringify(T.fw)), reverted: false, output: '@@kept' };
    },
    FwRevert: async (id) => {
      record('FwRevert', id);
      T.fw.pending_dir = '';
      T.fw.deadline = 0;
      T.fw.rules.pop();
      return { view: JSON.parse(JSON.stringify(T.fw)), reverted: true, output: '@@reverted' };
    },
    FwClose: async (...a) => record('FwClose', ...a),
    SaveText: async (name, text) => {
      record('SaveText', name, text);
      return 'C:\\Users\\me\\Downloads\\' + name;
    },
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
