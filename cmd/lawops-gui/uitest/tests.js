// UI tests for the desktop frontend. scripts/uitest.ps1 runs them in
// headless Edge against the real index.html and app.js, with mock.js in
// place of Go. Tests run in order and share one page.
(() => {
  const T = window.__lb;
  const $ = (id) => document.getElementById(id);
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  async function until(fn, what) {
    for (let i = 0; i < 300; i++) {
      if (fn()) return;
      await sleep(10);
    }
    throw new Error('timed out waiting for ' + (typeof what === 'function' ? what() : what));
  }
  function eq(got, want, what) {
    const g = JSON.stringify(got);
    const w = JSON.stringify(want);
    if (g !== w) throw new Error(`${what}: got ${g}, want ${w}`);
  }
  function ok(v, what) {
    if (!v) throw new Error(what);
  }

  const calls = (name) => T.calls.filter((c) => c.name === name);
  const writes = (id) => calls('Write').filter((c) => c.args[0] === id).map((c) => c.args[1]).join('');
  const acked = (id) => calls('Ack').filter((c) => c.args[0] === id).reduce((n, c) => n + c.args[1], 0);
  const activeTerm = () => T.terms.find((t) => t.element && t.element.isConnected
    && t.element.parentElement.classList.contains('active'));

  function screenText(term) {
    const b = term.buffer.active;
    const lines = [];
    for (let i = 0; i < b.length; i++) lines.push(b.getLine(i).translateToString(true));
    return lines;
  }

  // keydown with a keyCode, which xterm reads and KeyboardEvent's
  // constructor cannot set.
  function key(target, init) {
    const ev = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init });
    Object.defineProperty(ev, 'keyCode', { get: () => init.keyCode || 0 });
    target.dispatchEvent(ev);
  }

  const rightClick = (el, extra) => el.dispatchEvent(new MouseEvent('contextmenu',
    { bubbles: true, cancelable: true, clientX: 100, clientY: 20, ...extra }));

  const tests = [];
  const test = (name, fn) => tests.push({ name, fn });

  test('welcome screen lists saved servers', async () => {
    await until(() => $('session-list').children.length === 2, 'session list');
    eq([...document.querySelectorAll('#session-list .session-name')].map((e) => e.textContent),
      ['alpha', 'beta'], 'names');
    eq([...document.querySelectorAll('#session-list .session-addr')].map((e) => e.textContent),
      ['root@10.10.0.11', 'admin@[fd00::25]:2222'], 'addresses');
    eq($('recent').children.length, 2, 'recent cards');
    eq($('version').textContent, 'vTEST', 'version');
    ok(!$('welcome').hidden, 'welcome screen visible');
  });

  test('quick connect shows the error from Go', async () => {
    $('welcome-input').value = '10.0.0.5';
    $('welcome-form').requestSubmit();
    await until(() => !$('welcome-error').hidden, 'error');
    eq($('welcome-error').textContent, 'Hãy nhập cả user, ví dụ root@10.0.0.5', 'error text');
    eq($('tabs').children.length, 0, 'tabs');
    eq(document.querySelectorAll('.term').length, 0, 'terminals left behind');
  });

  test('opening a server applies events sent before Connect returned', async () => {
    $('session-list').children[0].dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    await until(() => $('tabs').children.length === 1, 'tab');
    const id = T.lastTab;
    const tab = $('tabs').children[0];
    eq(calls('Connect').at(-1).args[0].session_id, 's1', 'connect request');
    ok(tab.querySelector('.dot').classList.contains('connecting'), 'connecting dot');
    await until(() => screenText(activeTerm()).some((l) => l.includes('Đang kết nối…')), 'early output');
    ok($('welcome').hidden, 'welcome screen hidden');

    T.emit('tab:state', {
      id, title: 'alpha', target: 'root@10.10.0.11', session_id: 's1', state: 'connected',
      host_key: 'ssh-ed25519 SHA256:abc', connected_at: Date.now(),
    });
    eq($('status-text').textContent, 'Đã kết nối · root@10.10.0.11', 'status');
    eq($('status-key').textContent, 'ssh-ed25519 SHA256:abc', 'host key');
    ok(tab.isConnected, 'tab element replaced instead of updated');
    ok(tab.querySelector('.dot').classList.contains('connected'), 'connected dot');
    eq(calls('WindowSetTitle').at(-1).args[0], 'alpha — LawOps', 'window title');
  });

  test('keystrokes reach Go one call at a time, in order', async () => {
    const id = T.lastTab;
    const term = activeTerm();
    const want = 'the quick brown fox jumps\r';
    for (const ch of want) {
      term.input(ch);
      if (Math.random() < 0.5) await sleep(1);
    }
    await until(() => writes(id) === want, () => 'input, have ' + JSON.stringify(writes(id)));
    eq(T.maxInflight, 1, 'Write calls in flight at once');
  });

  test('rendered output is acknowledged', async () => {
    const id = T.lastTab;
    T.data(id, 'x'.repeat(100000) + '\r\n');
    await until(() => acked(id) === T.emitted[id], () => `ack, have ${acked(id)} of ${T.emitted[id]}`);
  });

  test('host key prompt focuses Cancel; Esc rejects it', async () => {
    T.emit('prompt', {
      id: 'p1', tab_id: T.lastTab, kind: 'hostkey', title: 'Server lần đầu kết nối', message: 'm',
      host: '10.10.0.11', key_type: 'ssh-ed25519', fingerprint: 'SHA256:xyz', confirm: 'Tin tưởng và kết nối',
    });
    ok($('prompt-dialog').open, 'dialog open');
    ok(!$('prompt-fingerprint').hidden, 'fingerprint shown');
    eq($('fp-value').textContent, 'SHA256:xyz', 'fingerprint');
    eq($('prompt-ok').textContent, 'Tin tưởng và kết nối', 'confirm label');
    ok(document.activeElement === $('prompt-cancel'), 'Cancel focused');
    $('prompt-dialog').dispatchEvent(new Event('cancel', { cancelable: true }));
    ok(!$('prompt-dialog').open, 'dialog closed');
    eq(calls('AnswerPrompt').at(-1).args, ['p1', false, []], 'answer');
  });

  test('password prompt sends the typed value, then drops it', async () => {
    T.emit('prompt', {
      id: 'p2', tab_id: T.lastTab, kind: 'secret', title: 'Đăng nhập', message: 'Mật khẩu cho root@10.10.0.11',
      fields: [{ label: 'Mật khẩu', secret: true }], confirm: 'Đăng nhập',
    });
    const input = $('prompt-fields').querySelector('input');
    ok(input && input.type === 'password', 'password field');
    ok(document.activeElement === input, 'field focused');
    input.value = 'hunter2';
    $('prompt-form').requestSubmit();
    eq(calls('AnswerPrompt').at(-1).args, ['p2', true, ['hunter2']], 'answer');
    eq($('prompt-fields').children.length, 0, 'fields left in the DOM');
    ok(!$('prompt-dialog').open, 'dialog closed');
  });

  test('prompt:done withdraws an open prompt', async () => {
    const before = calls('AnswerPrompt').length;
    T.emit('prompt', {
      id: 'p3', tab_id: T.lastTab, kind: 'secret', title: 't', message: 'm',
      fields: [{ label: 'x', secret: true }],
    });
    ok($('prompt-dialog').open, 'dialog open');
    T.emit('prompt:done', 'p3');
    ok(!$('prompt-dialog').open, 'dialog closed');
    eq(calls('AnswerPrompt').length, before, 'answers sent');
  });

  test('multi-line paste asks first unless bracketed paste is on', async () => {
    const id = T.lastTab;
    const term = activeTerm();
    const el = document.querySelector('.term.active');
    T.clipboard = 'ls\nrm -rf /tmp/x\n';
    const before = writes(id).length;
    rightClick(el);
    await until(() => $('confirm-dialog').open, 'confirm dialog');
    $('confirm-dialog').close('cancel');
    await sleep(50);
    eq(writes(id).slice(before), '', 'written after Cancel');

    T.data(id, '\x1b[?2004h');
    await until(() => term.modes.bracketedPasteMode, 'bracketed paste mode');
    rightClick(el);
    await until(() => writes(id).includes('\x1b[201~'), 'bracketed paste');
    ok(!$('confirm-dialog').open, 'asked although bracketed paste is on');
    eq(writes(id).slice(before), '\x1b[200~ls\rrm -rf /tmp/x\r\x1b[201~', 'pasted');
    T.data(id, '\x1b[?2004l');
  });

  test('right click is left to a remote program that uses the mouse', async () => {
    const id = T.lastTab;
    const term = activeTerm();
    const el = document.querySelector('.term.active');
    T.data(id, '\x1b[?1000h');
    await until(() => term.modes.mouseTrackingMode !== 'none', 'mouse tracking');
    T.clipboard = 'pasted-text';
    rightClick(el);
    await sleep(50);
    ok(!writes(id).includes('pasted-text'), 'pasted while the program owns the mouse');
    rightClick(el, { shiftKey: true });
    await until(() => writes(id).includes('pasted-text'), 'Shift+right click paste');
    T.data(id, '\x1b[?1000l');
    await until(() => term.modes.mouseTrackingMode === 'none', 'mouse tracking off');
  });

  test('Ctrl+C copies a selection, otherwise sends ^C', async () => {
    const id = T.lastTab;
    const term = activeTerm();
    T.data(id, '\r\nhello world\r\n');
    await until(() => screenText(term).includes('hello world'), 'text on screen');
    const before = writes(id).length;
    term.select(0, screenText(term).lastIndexOf('hello world'), 5);
    ok(term.hasSelection(), 'selection');
    T.clipboard = ''; // before copy-on-select (150 ms) could fill it
    key(term.textarea, { key: 'c', code: 'KeyC', ctrlKey: true, keyCode: 67 });
    await until(() => !term.hasSelection(), 'selection cleared by the copy');
    eq(T.clipboard, 'hello', 'clipboard');
    eq($('toast').textContent, 'Đã copy', 'toast');
    await sleep(30);
    eq(writes(id).slice(before), '', 'sent while copying');

    key(term.textarea, { key: 'c', code: 'KeyC', ctrlKey: true, keyCode: 67 });
    await until(() => writes(id).length > before, '^C');
    eq(writes(id).slice(before), '\x03', 'sent');
  });

  test('session dialog saves and connects', async () => {
    $('new-session').click();
    ok($('session-dialog').open, 'dialog open');
    const f = $('session-form');
    const fld = (n) => f.elements.namedItem(n);
    fld('name').value = 'gamma';
    fld('host').value = 'h1';
    fld('port').value = '2200';
    fld('user').value = 'u1';
    f.querySelector('button[value="connect"]').click();
    await until(() => calls('SaveSession').length === 1, 'save');
    eq(calls('SaveSession')[0].args[0],
      { id: '', name: 'gamma', host: 'h1', port: 2200, user: 'u1', key_path: '', jump: '' }, 'saved');
    await until(() => $('session-list').children.length === 3, 'list refresh');
    ok(!$('session-dialog').open, 'dialog closed');
    await until(() => calls('Connect').some((c) => c.args[0].session_id === T.lastSaved), 'connect');
    await until(() => $('tabs').children.length === 2, 'second tab');
  });

  test('a quick-connect tab can be saved as a server', async () => {
    $('quick-input').value = 'root@[fd00::1]:2200';
    $('quick-form').requestSubmit();
    await until(() => $('tabs').children.length === 3, 'third tab');
    rightClick($('tabs').children[2]);
    const item = [...$('menu').querySelectorAll('button')].find((b) => b.textContent === 'Lưu thành server…');
    ok(item, 'menu item');
    item.click();
    ok($('session-dialog').open, 'dialog open');
    const f = $('session-form');
    eq(['host', 'port', 'user'].map((n) => f.elements.namedItem(n).value), ['fd00::1', '2200', 'root'], 'fields');
    $('session-dialog').close();
  });

  test('a tab\'s connection is edited, for the tab alone or its saved server too', async () => {
    const f = $('session-form');
    const fld = (n) => f.elements.namedItem(n);
    const edit = (i) => {
      rightClick($('tabs').children[i]);
      const item = [...$('menu').querySelectorAll('button')].find((b) => b.textContent === 'Sửa thông tin kết nối…');
      ok(item, 'menu item');
      item.click();
      ok($('session-dialog').open, 'dialog open');
    };
    const go = () => f.querySelector('#session-go').click();

    // A quick-connect tab: no name, nothing saved.
    edit(2);
    eq($('session-title').textContent, 'Sửa thông tin kết nối', 'title');
    ok($('session-name-row').hidden && $('session-save-row').hidden && $('session-save').hidden, 'only connection fields');
    eq($('session-go').textContent, 'Kết nối lại', 'button');
    ok(!$('session-live').hidden, 'says the connection will be reopened');
    eq(['host', 'port', 'user'].map((n) => fld(n).value), ['fd00::1', '2200', 'root'], 'filled from the tab');
    fld('host').value = '10.0.0.9';
    fld('user').value = 'admin';
    fld('key_path').value = 'C:\\k\\id';
    go();
    await until(() => calls('Retarget').length === 1, 'retarget');
    eq(calls('Retarget')[0].args[1], { target: 'admin@10.0.0.9:2200', key_path: 'C:\\k\\id' }, 'sent');
    await until(() => !$('session-dialog').open, 'dialog closed');
    await until(() => $('tabs').children[2].textContent.includes('admin@10.0.0.9:2200'), 'tab renamed');

    // A saved server's tab saves the change by default...
    const id = T.lastSaved;
    edit(1);
    ok(!$('session-name-row').hidden && !$('session-save-row').hidden && fld('save_too').checked, 'save offered');
    eq([fld('name').value, fld('host').value, fld('port').value], ['gamma', 'h1', '2200'], 'filled from the server');
    fld('port').value = '2201';
    go();
    await until(() => calls('Retarget').length === 2, 'retarget saved');
    await until(() => !$('session-dialog').open, 'dialog closed');
    eq(calls('SaveSession').at(-1).args[0], { id, name: 'gamma', host: 'h1', port: 2201, user: 'u1', key_path: '', jump: '' }, 'server saved');
    eq(calls('Retarget')[1].args[1], { session_id: id }, 'tab follows the server');

    // ...or changes only the tab.
    const saves = calls('SaveSession').length;
    edit(1);
    eq(fld('port').value, '2201', 'saved port shown');
    fld('save_too').click();
    ok($('session-name-row').hidden, 'no name for the tab alone');
    fld('user').value = 'other';
    go();
    await until(() => calls('Retarget').length === 3, 'retarget tab only');
    eq(calls('Retarget')[2].args[1], { target: 'other@h1:2201' }, 'sent');
    eq(calls('SaveSession').length, saves, 'server untouched');
    await until(() => $('tabs').children[1].textContent.includes('other@h1:2201'), 'tab renamed');
  });

  test('quick connect uses the chosen SSH key until it is cleared', async () => {
    const key = 'C:\\Users\\me\\.ssh\\prod_ed25519';
    const chips = () => ['quick-key', 'welcome-key'].map((id) => $(id));
    const lastConnect = () => calls('Connect').at(-1).args[0];
    const menuItem = (tab, label) => {
      rightClick(tab);
      return [...$('menu').querySelectorAll('button')].find((b) => b.textContent === label);
    };
    ok(chips().every((c) => c.hidden), 'no key chosen at first');

    T.pickResult = key;
    $('quick-key-pick').click();
    await until(() => !$('quick-key').hidden, 'chip');
    for (const c of chips()) {
      ok(!c.hidden, c.id + ' shown');
      eq(c.querySelector('.key-chip-name').textContent, 'prod_ed25519', c.id + ' name');
    }
    ok($('quick-key-pick').classList.contains('on') && $('welcome-key-pick').classList.contains('on'), 'buttons marked');
    ok(document.activeElement === $('quick-input'), 'focus back in the input');

    $('quick-input').value = 'u@h1';
    $('quick-form').requestSubmit();
    await until(() => $('tabs').children.length === 4, 'tab with key');
    eq([lastConnect().target, lastConnect().key_path], ['u@h1', key], 'connect request');
    ok(!$('quick-key').hidden, 'key still chosen after connecting');
    eq(localStorage.getItem('lb.quickKey'), key, 'remembered');

    // The tab keeps its key when duplicated or saved as a server.
    menuItem($('tabs').children[3], 'Nhân bản tab').click();
    await until(() => $('tabs').children.length === 5, 'duplicate');
    eq([lastConnect().target, lastConnect().key_path], ['u@h1', key], 'duplicate request');
    menuItem($('tabs').children[3], 'Lưu thành server…').click();
    eq($('session-form').elements.namedItem('key_path').value, key, 'saved server key');
    $('session-dialog').close();

    // Cancelling the file dialog keeps the key; the chip's × clears it.
    T.pickResult = '';
    $('welcome-key-pick').click();
    await until(() => calls('PickKeyFile').length === 2, 'second pick');
    await sleep(10);
    ok(!$('quick-key').hidden, 'kept after cancel');
    $('quick-key').querySelector('.key-chip-clear').click();
    ok(chips().every((c) => c.hidden), 'chips hidden after clearing');
    ok(!$('quick-key-pick').classList.contains('on'), 'button unmarked');
    eq(localStorage.getItem('lb.quickKey'), '', 'forgotten');
    $('quick-input').value = 'u@h2';
    $('quick-form').requestSubmit();
    await until(() => $('tabs').children.length === 6, 'tab without key');
    eq([lastConnect().target, 'key_path' in lastConnect()], ['u@h2', false], 'connect without key');
  });

  test('the Internet switch follows the active tab and calls Go', async () => {
    const id = T.lastTab;
    const btn = $('status-net');
    const tabEl = () => [...$('tabs').children].find((b) => b.classList.contains('active'));
    const menuLabels = () => {
      rightClick(tabEl());
      const labels = [...$('menu').querySelectorAll('button')].map((b) => b.textContent);
      return labels;
    };
    const state = (internet, st) => T.emit('tab:state', {
      id, title: 't', target: 'root@10.0.0.9', state: st || 'connected', connected_at: Date.now(), internet,
    });
    state({ state: '' });
    ok(!btn.hidden, 'shown for a connected tab');
    eq($('status-net-text').textContent, 'Internet: tắt', 'off text');
    ok(menuLabels().includes('Bật Internet cho server'), 'menu item to turn it on');
    key($('menu'), { key: 'Escape' });
    btn.click();
    eq(calls('InternetOn').at(-1).args, [id], 'InternetOn');

    state({ state: 'starting' });
    eq($('status-net-text').textContent, 'Đang bật Internet…', 'starting text');
    ok(!tabEl().querySelector('.tab-net').hidden, 'tab icon while starting');
    const end = new Date(2026, 0, 1, 18, 30).getTime();
    state({ state: 'on', until: end, applied: ['firewall', 'shell', 'apt'], domains: ['archive.ubuntu.com'] });
    eq($('status-net-text').textContent, 'Internet: bật · đến 18:30', 'on text');
    ok(btn.classList.contains('on'), 'on style');
    ok(btn.title.includes('archive.ubuntu.com'), 'allowed domains in the tooltip');
    const labels = menuLabels();
    ok(labels.includes('Tắt Internet') && !labels.some((l) => l.startsWith('Gỡ')), 'menu while on: ' + labels);
    [...$('menu').querySelectorAll('button')].find((b) => b.textContent === 'Tắt Internet').click();
    eq(calls('InternetOff').at(-1).args, [id], 'InternetOff');

    state({ state: 'stopping' });
    ok(btn.disabled, 'disabled while stopping');
    btn.click();
    eq(calls('InternetOff').length + calls('InternetOn').length, 2, 'no call while stopping');
    state({ state: '' });
    ok(tabEl().querySelector('.tab-net').hidden, 'tab icon gone');
    ok(!btn.disabled, 'enabled again');

    state({ state: '' }, 'closed');
    ok(btn.hidden, 'hidden for a closed tab');
    ok(!menuLabels().some((l) => l.includes('Internet')), 'no Internet item for a closed tab');
    key($('menu'), { key: 'Escape' });
  });

  test('uninstalling the guard asks first', async () => {
    const id = T.lastTab;
    T.emit('tab:state', { id, title: 't', target: 'root@10.0.0.9', state: 'connected', internet: { state: '' } });
    rightClick([...$('tabs').children].find((b) => b.classList.contains('active')));
    [...$('menu').querySelectorAll('button')].find((b) => b.textContent.startsWith('Gỡ proxy-guard')).click();
    await until(() => $('confirm-dialog').open, 'confirm dialog');
    ok($('confirm-message').textContent.includes('root@10.0.0.9'), 'names the server');
    $('confirm-dialog').close('cancel');
    await sleep(20);
    eq(calls('UninstallGuard').length, 0, 'not after Cancel');
    rightClick([...$('tabs').children].find((b) => b.classList.contains('active')));
    [...$('menu').querySelectorAll('button')].find((b) => b.textContent.startsWith('Gỡ proxy-guard')).click();
    await until(() => $('confirm-dialog').open, 'confirm dialog');
    $('confirm-dialog').close('ok');
    await until(() => calls('UninstallGuard').length === 1, 'UninstallGuard');
    eq(calls('UninstallGuard')[0].args, [id], 'args');
  });

  test('a yes/no prompt has no fields and focuses Cancel', async () => {
    T.emit('prompt', {
      id: 'p9', tab_id: T.lastTab, kind: 'confirm', title: 'Cài proxy-guard lên server?',
      message: 'm', note: 'n', confirm: 'Cài đặt',
    });
    ok($('prompt-dialog').open, 'dialog open');
    eq($('prompt-fields').children.length, 0, 'fields');
    ok(document.activeElement === $('prompt-cancel'), 'Cancel focused');
    eq($('prompt-ok').textContent, 'Cài đặt', 'confirm label');
    $('prompt-form').requestSubmit();
    eq(calls('AnswerPrompt').at(-1).args, ['p9', true, []], 'answer');
  });

  test('file browser lists, opens, downloads, uploads and deletes', async () => {
    const id = T.lastTab;
    T.emit('tab:state', { id, title: 'fs', target: 'me@files', state: 'connected', internet: { state: '' } });
    [...$('tabs').children].at(-1).click();
    ok($('files').hidden, 'panel starts closed');
    key(activeTerm().textarea, { key: 'E', code: 'KeyE', ctrlKey: true, shiftKey: true, keyCode: 69 });
    ok(!$('files').hidden, 'Ctrl+Shift+E opens it');
    ok($('side-servers').hidden && $('app').classList.contains('files-mode'), 'in place of the server list');
    ok($('side-tab-files').classList.contains('active'), 'File tab active');
    const rows = () => [...$('files-list').children];
    await until(() => rows().length === 3, 'listing');
    eq(calls('ListDir').at(-1).args, [id, ''], 'home first');
    eq($('files-path').value, '/home/me', 'path');
    eq(rows().map((r) => r.querySelector('.file-name span').textContent), ['logs', 'a.txt', 'b.tar.gz'], 'names');
    ok(rows()[0].classList.contains('dir'), 'folder row');
    eq(rows()[2].children[1].textContent, '5.0 MB', 'size');

    rows()[0].dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    await until(() => $('files-path').value === '/home/me/logs', 'into logs');
    ok(!$('files-msg').hidden && $('files-msg').textContent.includes('trống'), 'empty folder note');
    key($('files-list'), { key: 'Backspace', keyCode: 8 });
    await until(() => rows().length === 3, 'back up');
    eq($('files-path').value, '/home/me', 'path after Backspace');

    rows()[1].click();
    rows()[2].dispatchEvent(new MouseEvent('click', { bubbles: true, ctrlKey: true }));
    eq(rows().filter((r) => r.classList.contains('sel')).length, 2, 'two selected');
    const tool = (a) => $('files-tools').querySelector(`[data-act="${a}"]`);
    ok(tool('rename').disabled && !tool('download').disabled, 'rename needs exactly one');
    T.pickDir = 'D:\\dl';
    tool('download').click();
    await until(() => calls('Download').length === 1, 'Download');
    eq(calls('Download')[0].args, [id, ['/home/me/a.txt', '/home/me/b.tar.gz'], 'D:\\dl'], 'download args');
    await until(() => $('xfers').children.length === 1, 'transfer row');
    const row = () => $('xfers').children[0];
    eq(row().querySelector('button').textContent, 'Huỷ', 'cancel while running');
    const xf = { id: T.lastXfer, tab_id: id, kind: 'download', name: 'a.txt và 1 mục khác', dest: 'D:\\dl', total: 200, files: 0 };
    T.emit('files:transfer', { ...xf, done: 100, state: 'running' });
    eq(row().querySelector('.xfer-bar i').style.width, '50%', 'progress');
    row().querySelector('button').click();
    await until(() => calls('CancelTransfer').length === 1, 'CancelTransfer');
    eq(calls('CancelTransfer')[0].args, [T.lastXfer], 'cancel args');
    T.emit('files:transfer', { ...xf, done: 200, files: 2, state: 'done' });
    ok(row().querySelector('.xfer-info').textContent.startsWith('Xong · 2 file'), 'done: ' + row().textContent);
    T.emit('files:transfer', { ...xf, done: 150, state: 'running' });
    ok(row().classList.contains('done'), 'a late running report does not undo done');
    row().querySelector('button').click();
    await until(() => calls('OpenLocalFolder').length === 1, 'OpenLocalFolder');
    eq(calls('OpenLocalFolder')[0].args, ['D:\\dl'], 'open folder args');

    // Upload over an existing name asks first.
    T.pickFiles = ['C:\\x\\a.txt'];
    tool('upload').click();
    await until(() => $('confirm-dialog').open, 'overwrite question');
    ok($('confirm-message').textContent.includes('a.txt'), 'names the file');
    $('confirm-dialog').close('ok');
    await until(() => calls('Upload').length === 1, () => `Upload: ${calls('Upload').length} calls, ${calls('UploadConflicts').length} checks, dialog open ${$('confirm-dialog').open}, rv ${$('confirm-dialog').returnValue}, show ${$('confirm-dialog')._show}`);
    eq(calls('Upload')[0].args, [id, ['C:\\x\\a.txt'], '/home/me'], 'upload args');

    rows()[1].click();
    key($('files-list'), { key: 'Delete', keyCode: 46 });
    await until(() => $('confirm-dialog').open, 'delete question');
    $('confirm-dialog').close('ok');
    await until(() => calls('DeleteFiles').length === 1, () => `DeleteFiles: ${calls('DeleteFiles').length} calls, dialog open ${$('confirm-dialog').open}, rv ${$('confirm-dialog').returnValue}, msg ${$('confirm-message').textContent}`);
    eq(calls('DeleteFiles')[0].args, [id, ['/home/me/a.txt']], 'delete args');

    tool('mkdir').click();
    ok($('input-dialog').open, 'name asked');
    $('input-value').value = 'newdir';
    $('input-dialog').close('ok');
    await until(() => calls('MakeDir').length === 1, 'MakeDir');
    eq(calls('MakeDir')[0].args, [id, '/home/me/newdir'], 'mkdir args');
    await until(() => rows().some((r) => r.classList.contains('sel') && r.textContent.includes('newdir')), 'new folder selected');

    key($('files-list'), { key: 'E', code: 'KeyE', ctrlKey: true, shiftKey: true, keyCode: 69 });
    ok($('files').hidden, 'Ctrl+Shift+E closes it');
    ok(!$('side-servers').hidden, 'server list back');
    $('side-tab-files').click();
    ok(!$('files').hidden, 'File tab opens it');
    $('side-tab-servers').click();
    ok($('files').hidden, 'Server tab closes it');
  });

  test('network tool edits a card, makes a bond, previews, applies', async () => {
    const id = T.lastTab;
    T.emit('tab:state', { id, title: 'net', target: 'me@net', state: 'connected', internet: { state: '' } });
    [...$('tabs').children].at(-1).click();
    $('side-tab-tools').click();
    ok(!$('tools').hidden && $('side-servers').hidden && $('files').hidden, 'tools in place of the server list');
    ok(!$('tool-net').disabled, 'usable on a connected tab');
    $('tool-net').click();
    const item = (n) => $('net-list').querySelector(`[data-name="${n}"]`);
    await until(() => calls('NetOpen').length === 1 && item('eth2'), 'listing');
    eq(calls('NetOpen')[0].args, [id], 'open args');
    ok(!item('lo'), 'no loopback');
    ok(item('eth0').classList.contains('sel') && item('eth0').textContent.includes('SSH'), 'SSH card first');
    ok(item('eth1').textContent.includes('chưa cấu hình'), 'unconfigured card');
    ok($('net-apply').disabled, 'nothing to apply yet');
    ok($('net-edit').textContent.includes('optional'), 'kept keys shown');
    const ta = $('net-edit').querySelector('[data-f="addrs4"]');
    eq(ta.value, '10.0.0.5/24', 'address shown');
    ta.value = '10.0.0.6/24';
    ta.dispatchEvent(new Event('input'));
    ok(!$('net-apply').disabled && item('eth0').textContent.includes('đã sửa'), 'edited');

    $('net-dialog').querySelector('[data-add="bond"]').click();
    ok(item('bond0') && item('bond0').classList.contains('sel'), 'new bond selected');
    for (const n of ['eth1', 'eth2']) {
      const cb = $('net-edit').querySelector(`[data-member="${n}"]`);
      cb.checked = true;
      cb.dispatchEvent(new Event('change'));
    }
    ok(item('eth1').textContent.includes('thuộc bond0'), 'member tag');

    // 802.3ad options go when the mode changes to one that does not use them.
    const pick = (f, v) => {
      const s = $('net-edit').querySelector(`select[data-f="${f}"]`);
      ok(s, f + ' shown');
      s.value = v;
      s.dispatchEvent(new Event('change'));
    };
    const shown = (f) => !!$('net-edit').querySelector(`[data-f="${f}"]`);
    ok(!shown('bond_hash') && !shown('bond_lacp') && shown('bond_primary') && shown('bond_fail_over_mac'), 'active-backup fields');
    pick('bond_mode', '802.3ad');
    ok(!shown('bond_primary') && shown('bond_min_links') && $('net-edit').textContent.includes('LACP (port-channel)'), '802.3ad fields and help');
    pick('bond_hash', 'layer2+3');
    pick('bond_lacp', 'fast');
    pick('bond_mode', 'active-backup');
    ok(!shown('bond_hash') && !shown('bond_lacp'), '802.3ad fields gone');
    pick('bond_primary', 'eth2');

    // Shut down, then up again.
    pick('state', 'down');
    ok(item('bond0').textContent.includes('tắt') && $('net-edit').textContent.includes('không tự bật'), 'shown as shut down');
    pick('state', 'up');
    ok(!item('bond0').textContent.includes('tắt'), 'up again');

    $('net-apply').click();
    await until(() => $('net-review').open, 'preview');
    const want = calls('NetPreview')[0].args[1];
    eq(want.map((f) => f.name), ['eth0', 'bond0'], 'interfaces sent');
    eq(want[0].addrs, ['10.0.0.6/24'], 'new address');
    eq(want[1].members, ['eth1', 'eth2'], 'bond members');
    eq([want[1].bond_mode, want[1].bond_hash, want[1].bond_lacp, want[1].bond_primary, want[1].down], ['active-backup', '', '', 'eth2', false], 'bond settings');
    ok(!('_m4' in want[0]) && !('kept' in want[0]), 'only what Go takes');
    ok($('net-review-text').textContent.includes('+ b') && !$('net-review-warn').hidden, 'diff and warning');
    $('net-review').close('ok');
    await until(() => calls('NetApply').length === 1, 'NetApply');
    eq(calls('NetApply')[0].args[2], 'v1', 'version');
    await until(() => $('net-apply').disabled && !item('eth0').textContent.includes('đã sửa'), 'clean after apply');
    $('net-dialog').close();
    await until(() => calls('NetClose').length === 1, 'NetClose');
    $('side-tab-servers').click();
    ok(!$('side-servers').hidden && $('tools').hidden, 'server list back');
  });

  test('a card not in the configuration is edited in place, joining it on the first edit', async () => {
    $('side-tab-tools').click();
    $('tool-net').click();
    const item = (n) => $('net-list').querySelector(`[data-name="${n}"]`);
    await until(() => calls('NetOpen').length === 2 && item('eth1'), 'listing');
    item('eth1').click();
    const mode = $('net-edit').querySelector('select[data-f="m4"]');
    ok(mode, 'fields shown without a button');
    ok($('net-edit').textContent.includes('không có tín hiệu'), 'no carrier noted');
    eq(mode.value, 'off', 'no address now: IPv4 off');
    ok($('net-apply').disabled && item('eth1').textContent.includes('chưa cấu hình'), 'looking changes nothing');
    mode.value = 'dhcp';
    mode.dispatchEvent(new Event('change'));
    ok(!$('net-apply').disabled && item('eth1').textContent.includes('mới'), 'joined on the first edit');
    $('net-apply').click();
    await until(() => $('net-review').open, 'preview');
    const want = calls('NetPreview').at(-1).args[1];
    eq(want.map((f) => [f.name, f.dhcp4]), [['eth0', false], ['eth1', true]], 'sent');
    $('net-review').close('cancel');
    await sleep(20);
    $('net-dialog').close();
    await until(() => calls('NetClose').length === 2, 'NetClose');
    $('side-tab-servers').click();
  });

  test('server overview shows warnings, usage and failed services', async () => {
    const id = T.lastTab;
    T.health.now = Math.round(Date.now() / 1000) - 120; // server clock 2 minutes slow
    $('side-tab-tools').click();
    ok(!$('tool-health').disabled && !$('tool-svc').disabled, 'usable on a connected tab');
    $('tool-health').click();
    await until(() => $('health-dialog').open && $('health-body').querySelector('.hl-cards'), 'overview');
    eq(calls('Health')[0].args, [id], 'Health args');
    const body = $('health-body');
    const warns = [...body.querySelectorAll('.hl-warn')].map((w) => w.className + ' ' + w.textContent);
    eq(warns.length, 3, 'two from Go, the clock from here');
    ok(warns[0].startsWith('hl-warn err Ổ /') && /lệch 1[12]\d giây .*chậm/.test(warns[2]), 'warnings: ' + warns.join(' | '));
    ok(body.textContent.includes('1 ngày 2 giờ') && body.textContent.includes('Không có swap') && body.textContent.includes('/usr/sbin/mysqld'), 'figures');
    ok(body.querySelector('.hl-cards .hl-big.warn') && body.querySelector('td.num.err').textContent.startsWith('92%'), 'load above the CPUs in yellow, full disk in red');
    ok($('health-sub').textContent.includes('web01 · Ubuntu'), 'host in the title');

    // A failed service leads to the services tool, at that service.
    body.querySelector('[data-unit="nginx.service"]').click();
    // The overview stays open beside it; the services window comes on top.
    await until(() => $('health-dialog').open && $('svc-dialog').open && calls('SvcDetail').length === 1, 'services at nginx');
    ok(Number($('svc-dialog').style.zIndex) > Number($('health-dialog').style.zIndex), 'services window in front');
    eq(calls('SvcDetail')[0].args, [id, 'nginx.service'], 'detail of the failed one');
    $('svc-dialog').close();
    await until(() => calls('SvcClose').length === 1, 'SvcClose');
    $('health-dialog').close();
    $('side-tab-servers').click();
  });

  test('services tool lists, filters, shows the log, follows it and runs actions after asking', async () => {
    const id = T.lastTab;
    $('side-tab-tools').click();
    $('tool-svc').click();
    const item = (n) => $('svc-list').querySelector(`[data-name="${n}"]`);
    await until(() => calls('SvcOpen').length === 2 && item('ssh.service'), 'listing');
    ok($('svc-count').textContent === '4 service · 1 lỗi', 'count: ' + $('svc-count').textContent);
    $('svc-filter').value = 'failed';
    $('svc-filter').dispatchEvent(new Event('change'));
    ok(item('nginx.service') && !item('cron.service'), 'failed only');
    $('svc-filter').value = '';
    $('svc-filter').dispatchEvent(new Event('change'));
    $('svc-search').value = 'secure shell';
    $('svc-search').dispatchEvent(new Event('input'));
    ok(item('ssh.service') && !item('cron.service'), 'search reads descriptions');
    $('svc-search').value = '';
    $('svc-search').dispatchEvent(new Event('input'));

    item('redis.service').click();
    const main = $('svc-main');
    const act = (a) => main.querySelector(`[data-action="${a}"]`);
    await until(() => act('start') && $('svc-log') && $('svc-log').childElementCount === 3, 'detail and log');
    ok(act('enable') && !act('stop') && !act('disable'), 'stopped, disabled: start and enable');
    const log = $('svc-log');
    eq([...log.children].map((d) => d.className), ['', 'e', 'w'], 'error and warning lines marked');
    eq(calls('SvcLog').at(-1).args[1], { unit: 'redis.service', lines: 200, priority: '', since: '', cursor: '' }, 'log query');

    // Filters go to journalctl; the text filter stays here.
    const pick = (label, v) => {
      const s = main.querySelector(`select[aria-label="${label}"]`);
      s.value = v;
      s.dispatchEvent(new Event('change'));
    };
    pick('Mức log', 'err');
    pick('Khoảng thời gian', 'boot');
    await until(() => calls('SvcLog').at(-1).args[1].since === 'boot', 'since sent');
    eq(calls('SvcLog').at(-1).args[1].priority, 'err', 'priority sent');
    await until(() => $('svc-log').childElementCount === 3, 'reloaded');
    const find = main.querySelector('.svc-logfind');
    find.value = 'BIND';
    find.dispatchEvent(new Event('input'));
    eq($('svc-log').textContent, 'redis.service: error: bind failed', 'text filter');
    main.querySelector('#svc-copy').click();
    await until(() => T.clipboard === 'redis.service: error: bind failed', 'copied');
    main.querySelector('#svc-save').click();
    await until(() => calls('SaveText').length === 1, 'saved');
    ok(/^redis-\d{8}-\d{4}\.log$/.test(calls('SaveText')[0].args[0]) && calls('SaveText')[0].args[1] === 'redis.service: error: bind failed\n', 'save name and text');
    find.value = '';
    find.dispatchEvent(new Event('input'));

    // Following adds lines after the cursor.
    T.logMore.push('redis.service: ready');
    const fol = $('svc-follow');
    fol.checked = true;
    fol.dispatchEvent(new Event('change'));
    await until(() => $('svc-log').childElementCount === 4, 'followed line');
    eq(calls('SvcLog').at(-1).args[1].cursor.startsWith('c1'), true, 'read after the cursor');
    fol.checked = false;
    fol.dispatchEvent(new Event('change'));

    // An action asks first; cancelled, nothing runs.
    act('start').click();
    await until(() => $('confirm-dialog').open, 'confirm');
    $('confirm-dialog').close('cancel');
    await sleep(20);
    eq(calls('SvcAction').length, 0, 'nothing on cancel');
    act('start').click();
    await until(() => $('confirm-dialog').open, 'confirm again');
    $('confirm-dialog').close('ok');
    await until(() => calls('SvcAction').length === 1 && act('stop'), 'started');
    eq(calls('SvcAction')[0].args, [id, 'start', 'redis.service'], 'action args');
    ok(item('redis.service').querySelector('.dot.running') && $('svc-status').textContent.includes('Đã start'), 'list and status follow');

    // Stopping SSH warns of what it risks.
    item('ssh.service').click();
    await until(() => act('stop'), 'ssh detail');
    act('stop').click();
    await until(() => $('confirm-dialog').open, 'confirm ssh');
    ok($('confirm-message').textContent.includes('service SSH') && $('confirm-ok').classList.contains('btn-danger'), 'SSH risk said');
    $('confirm-dialog').close('cancel');
    await sleep(20);
    eq(calls('SvcAction').length, 1, 'ssh left alone');
    main.querySelector('[data-view="unit"]').click();
    ok(main.querySelector('.svc-unit').textContent.includes('ExecStart=/usr/sbin/ssh.service') && main.querySelector('.svc-logbar').hidden, 'unit file view');
    $('svc-dialog').close();
    await until(() => calls('SvcClose').length === 2, 'SvcClose');
    $('side-tab-servers').click();
  });

  test('services tool on a server without systemd: init named, no time filter, log file shown', async () => {
    T.svcInit = 'openrc';
    $('side-tab-tools').click();
    $('tool-svc').click();
    const item = (n) => $('svc-list').querySelector(`[data-name="${n}"]`);
    await until(() => calls('SvcOpen').length === 3 && item('cron.service'), 'listing');
    ok($('svc-sub').textContent.endsWith('· OpenRC'), 'init in the title: ' + $('svc-sub').textContent);
    item('cron.service').click();
    const main = $('svc-main');
    await until(() => main.querySelector('.svc-status') && $('svc-log') && $('svc-log').childElementCount === 3, 'detail and log');
    ok(!main.querySelector('select[aria-label="Khoảng thời gian"]') && main.querySelector('select[aria-label="Mức log"]'), 'no time filter without a journal');
    ok($('svc-source').textContent.includes('/var/log/messages'), 'log source: ' + $('svc-source').textContent);
    ok(main.querySelector('.svc-status').textContent.includes('status: active'), 'init status shown');
    $('svc-dialog').close();
    T.svcInit = 'systemd';
    await until(() => calls('SvcClose').length === 3, 'SvcClose');
    $('side-tab-servers').click();
  });

  test('disk tool shows the layout, grows an LV step by step, rescans a disk', async () => {
    const id = T.lastTab;
    $('side-tab-tools').click();
    ok(!$('tool-disk').disabled, 'usable on a connected tab');
    $('tool-disk').click();
    const item = (k) => $('disk-list').querySelector(`[data-key="${k}"]`);
    await until(() => $('disk-dialog').open && item('b:dm-0'), 'layout');
    eq(calls('DiskOpen')[0].args, [id], 'DiskOpen args');
    ok(item('b:sda') && item('b:sda3') && item('vg:ubuntu-vg') && item('x:fstab') && !item('b:loop0'), 'disks, the VG and fstab; snap loops hidden');
    ok(item('b:dm-0').classList.contains('sel'), 'opens at the device holding /');
    ok(item('b:sda3').textContent.includes('phía sau trống 10 GB') && item('b:dm-0').textContent.includes('92% đầy'), 'free space and a full / tagged');
    const main = $('disk-main');
    ok(main.textContent.includes('/dev/mapper/ubuntu--vg-ubuntu--lv') && main.querySelector('.dk-use .err') && main.textContent.includes('/ (ext4, defaults)'),
      'LV detail with usage and its fstab line: ' + main.textContent);

    // Grow it all: the plan comes from Go, shown before anything runs.
    $('disk-grow-open').click();
    await until(() => $('disk-grow').open && $('disk-grow-body').querySelectorAll('.dk-step').length === 4, 'plan');
    eq(calls('DiskPlan')[0].args, [id, 'dm-0', 0], 'plan everything');
    const body = $('disk-grow-body');
    ok(body.textContent.includes('growpart /dev/sda 3') && body.textContent.includes('khoảng 39 GB') && body.querySelector('.dk-note'), 'commands, the new size and notes');
    eq($('disk-grow-run').textContent, 'Chạy 4 lệnh', 'run button');
    eq(calls('DiskStep').length, 0, 'nothing ran yet');

    // A set amount plans again.
    body.querySelector('input[value="some"]').click();
    await until(() => !$('disk-grow-gib').disabled, 'amount field');
    $('disk-grow-gib').value = '2';
    $('disk-grow-gib').dispatchEvent(new Event('input'));
    key($('disk-grow-gib'), { key: 'Enter' });
    await until(() => calls('DiskPlan').length === 2 && $('disk-grow-body').querySelectorAll('.dk-step').length === 2, 'replanned');
    eq(calls('DiskPlan')[1].args, [id, 'dm-0', 2048], '2 GB in MiB');
    ok($('disk-grow').open, 'Enter did not close the dialog');

    // A failed step stops the plan.
    T.diskFailAt = 0;
    $('disk-grow-run').click();
    await until(() => $('disk-grow-run').textContent === 'Đóng', 'stopped');
    eq(calls('DiskStep').map((c) => c.args[2]), [0], 'only the failed step ran');
    const st = [...$('disk-grow-body').querySelectorAll('.dk-step')].map((s) => s.className);
    eq(st, ['dk-step fail', 'dk-step skip'], 'marks');
    ok($('disk-grow-body').textContent.includes('Insufficient free space') && $('disk-grow-status').classList.contains('err'), 'the error shown');
    await until(() => calls('DiskOpen').length === 2, 'layout read again');
    $('disk-grow-run').click();
    await until(() => !$('disk-grow').open, 'closed');

    // All of it, every step in order.
    T.diskFailAt = -1;
    $('disk-grow-open').click();
    await until(() => $('disk-grow').open && $('disk-grow-body').querySelectorAll('.dk-step').length === 4, 'plan again');
    const plan = calls('DiskPlan').at(-1);
    eq(plan.args[2], 0, 'a new dialog plans everything');
    $('disk-grow-run').click();
    await until(() => $('disk-grow-run').textContent === 'Đóng' && /^Xong/.test($('disk-grow-status').textContent), 'done');
    eq(calls('DiskStep').slice(1).map((c) => c.args[2]), [0, 1, 2, 3], 'steps in order');
    ok(calls('DiskStep').slice(1).every((c) => c.args[1] === T.diskPlan.id), 'of the plan shown');
    ok([...$('disk-grow-body').querySelectorAll('.dk-step')].every((s) => s.classList.contains('ok')), 'all ticked');
    $('disk-grow-run').click();
    await until(() => !$('disk-grow').open, 'closed');

    // No room: the reason, and nothing to run.
    item('b:sda2').click();
    $('disk-grow-open').click();
    await until(() => $('disk-grow-body').querySelector('.net-warn'), 'refused');
    ok($('disk-grow-body').textContent.includes('không còn chỗ trống') && $('disk-grow-run').disabled, 'reason, run off');
    $('disk-grow-cancel').click();
    await until(() => !$('disk-grow').open, 'cancelled');

    // A disk grown in the hypervisor: rescan.
    item('b:sda').click();
    await until(() => $('disk-rescan'), 'rescan button');
    $('disk-rescan').click();
    await until(() => calls('DiskRescan').length === 1 && $('disk-status').textContent.includes('40 GB → 50 GB'), 'rescanned');
    eq(calls('DiskRescan')[0].args, [id, 'sda'], 'DiskRescan args');
    $('disk-scan').click();
    await until(() => calls('DiskRescan').length === 2 && $('disk-status').textContent === 'Không thấy disk mới.', 'scanned');

    item('vg:ubuntu-vg').click();
    ok($('disk-main').textContent.includes('Physical volume') && $('disk-main').textContent.includes('ubuntu-lv'), 'VG view');
    $('disk-dialog').close();
    await until(() => calls('DiskClose').length === 1, 'DiskClose');
    $('side-tab-servers').click();
  });

  test('hostname and time tool shows the clock skew and makes checked changes', async () => {
    const id = T.lastTab;
    $('side-tab-tools').click();
    ok(!$('tool-time').disabled, 'usable on a connected tab');
    $('tool-time').click();
    await until(() => $('time-dialog').open && $('tm-skew'), 'state');
    eq(calls('TimeOpen')[0].args, [id], 'TimeOpen args');
    const body = $('time-body');
    ok($('tm-skew').textContent === 'chậm hơn máy này 5 phút' && $('tm-skew').classList.contains('warn'), 'skew: ' + $('tm-skew').textContent);
    ok(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$/.test($('tm-server').textContent), 'server clock ticks: ' + $('tm-server').textContent);
    ok(body.textContent.includes('cloud-init') && body.textContent.includes('2.pool.ntp.org') && $('tm-ntp-state').textContent.includes('chưa đồng bộ'), 'warnings and NTP');

    // Rename: checked here, asked, then done in Go.
    $('tm-name').value = 'bad_name';
    $('tm-rename').click();
    ok($('time-status').classList.contains('err') && !calls('TimeAction').length, 'bad name refused here');
    $('tm-name').value = 'app-02';
    key($('tm-name'), { key: 'Enter' });
    await until(() => $('confirm-dialog').open, 'asked');
    ok($('confirm-title').textContent.includes('web01') && $('confirm-title').textContent.includes('app-02'), 'names in the question');
    $('confirm-dialog').close('ok');
    await until(() => body.querySelector('.hl-big').textContent === 'app-02', 'renamed');
    eq(calls('TimeAction')[0].args, [id, { action: 'hostname', value: 'app-02' }], 'rename args');
    ok($('time-dialog').open && $('tm-out').textContent === 'done hostname' && $('tm-name').value === '', 'result shown, field cleared');

    // Time zone: quick button, then a typed one the server lacks.
    [...body.querySelectorAll('.tm-quick button')].find((b) => b.textContent === 'Asia/Ho_Chi_Minh').click();
    await until(() => calls('TimeAction').length === 2 && !$('time-reload').disabled, 'zone set');
    eq(calls('TimeAction')[1].args[1], { action: 'timezone', value: 'Asia/Ho_Chi_Minh' }, 'zone args');
    ok(body.textContent.includes('Asia/Ho_Chi_Minh'), 'new zone shown');
    $('tm-zone').value = 'Mars/Base';
    $('tm-setzone').click();
    ok($('time-status').textContent.includes('Mars/Base') && calls('TimeAction').length === 2, 'unknown zone refused here');

    // Clock from this computer.
    $('tm-clock').click();
    await until(() => $('confirm-dialog').open, 'clock asked');
    ok($('confirm-message').textContent.includes('đồng bộ giờ đang chạy'), 'NTP warning');
    $('confirm-dialog').close('ok');
    await until(() => $('tm-skew').textContent === 'khớp với máy này', 'clock set');

    // NTP servers, a failure, back to default, NTP off.
    $('tm-ntp-servers').value = '10.0.0.1, time.corp';
    $('tm-use-servers').click();
    await until(() => $('tm-servers').textContent.includes('server 10.0.0.1'), 'servers set');
    eq(calls('TimeAction').at(-1).args[1], { action: 'servers', servers: ['10.0.0.1', 'time.corp'] }, 'servers args');
    $('tm-ntp-servers').value = 'bad';
    key($('tm-ntp-servers'), { key: 'Enter' });
    await until(() => $('time-status').classList.contains('err') && $('tm-out').textContent.includes('chrony'), 'failure shown');
    ok($('tm-ntp-servers').value === 'bad', 'kept to fix');
    $('tm-default-servers').click();
    await until(() => $('tm-servers').textContent.includes('pool'), 'back to default');
    eq(calls('TimeAction').at(-1).args[1], { action: 'servers', servers: [] }, 'default args');
    $('tm-ntp').click();
    await until(() => $('tm-ntp-state').textContent === 'đang tắt' && !$('tm-sync'), 'NTP off');
    eq(calls('TimeAction').at(-1).args[1], { action: 'ntp', on: false }, 'ntp args');

    // A Proxmox node cannot be renamed here.
    T.time.pve = true;
    $('time-reload').click();
    await until(() => !$('tm-name') && $('time-body').textContent.includes('Proxmox'), 'Proxmox');
    $('time-dialog').close();
    await until(() => calls('TimeClose').length === 1, 'TimeClose');
    $('side-tab-servers').click();
  });

  test('SSH tunnels: saved ones start on connect, new ones start and save, stop asks when in use', async () => {
    T.tunnels.push(
      { id: 'tu-pg', session_id: 's2', name: 'pg', kind: 'local', port: 15432, host: '10.0.0.5', host_port: 5432, auto: true },
      { id: 'tu-sx', session_id: 's2', name: '', kind: 'socks', port: 1080, auto: false });
    $('side-tab-servers').click();
    const beta = [...$('session-list').children].find((r) => r.textContent.includes('beta'));
    beta.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    await until(() => calls('Connect').at(-1).args[0].session_id === 's2', 'connect beta');
    const id = T.lastTab;
    await sleep(10);
    T.emit('tab:state', { id, title: 'beta', target: 'admin@fd00::25', session_id: 's2', state: 'connected', internet: { state: '' } });
    await until(() => !$('status-tun').hidden, 'auto tunnel on');
    eq(calls('TunnelStart').map((c) => c.args), [[id, { id: 'tu-pg', name: 'pg', kind: 'local', port: 15432, host: '10.0.0.5', host_port: 5432 }]], 'only the auto one');
    eq($('status-tun-text').textContent, 'Tunnel: 1', 'status bar');
    T.emit('tab:state', { id, title: 'beta', target: 'admin@fd00::25', session_id: 's2', state: 'connected', internet: { state: '' } });
    await sleep(20);
    eq(calls('TunnelStart').length, 1, 'not again on the next state');

    $('status-tun').click();
    await until(() => $('tun-dialog').open && $('tun-saved').querySelectorAll('.tun-row').length === 2 && $('tun-running').querySelector('.tun-row'), 'dialog');
    ok($('tun-running').textContent.includes('127.0.0.1:15432') && $('tun-running').textContent.includes('→ 10.0.0.5:5432 · pg'), 'running row: ' + $('tun-running').textContent);
    const savedRow = (tid) => $('tun-saved').querySelector(`[data-id="${tid}"]`);
    ok(savedRow('tu-pg').textContent.includes('đang chạy') && savedRow('tu-sx').querySelector('[data-act="start"]'), 'saved rows');
    ok(!$('tun-saved-wrap').hidden && !$('tun-save-f').hidden && $('tun-auto').disabled, 'save options for a saved server');

    // A saved one by hand.
    savedRow('tu-sx').querySelector('[data-act="start"]').click();
    await until(() => $('tun-running').querySelectorAll('.tun-row').length === 2, 'socks on');
    eq(calls('TunnelStart').at(-1).args[1], { id: 'tu-sx', name: '', kind: 'socks', port: 1080, host: '', host_port: 0 }, 'socks spec');
    eq($('status-tun-text').textContent, 'Tunnel: 2', 'count');

    // New: checked here first.
    $('tun-kind').value = 'local';
    $('tun-kind').dispatchEvent(new Event('change'));
    $('tun-hostport').value = 'abc';
    $('tun-start').click();
    ok($('tun-status').classList.contains('err') && $('tun-status').textContent.includes('Cổng đích'), 'bad port');
    $('tun-hostport').value = '3306';
    $('tun-name').value = 'mysql';
    $('tun-save').click();
    ok(!$('tun-auto').disabled, 'auto offered once saving');
    $('tun-auto').click();
    $('tun-start').click();
    ok($('tun-status').textContent.includes('cổng cố định'), 'saved tunnels need a fixed port');
    $('tun-port').value = '13306';
    key($('tun-port'), { key: 'Enter' });
    await until(() => $('tun-running').querySelectorAll('.tun-row').length === 3, 'new on');
    eq(calls('SaveTunnel').at(-1).args[0], { session_id: 's2', auto: true, id: '', name: 'mysql', kind: 'local', port: 13306, host: '127.0.0.1', host_port: 3306 }, 'saved');
    const started = calls('TunnelStart').at(-1).args[1];
    ok(started.id && started.id === T.tunnels.at(-1).id && started.port === 13306, 'started as the saved one');
    ok($('tun-port').value === '' && $('tun-name').value === '', 'form cleared');
    await until(() => $('tun-saved').querySelectorAll('.tun-row').length === 3, 'saved list');

    // SOCKS on a port picked by Go, not saved.
    $('tun-save').click();
    $('tun-kind').value = 'socks';
    $('tun-kind').dispatchEvent(new Event('change'));
    ok([...document.querySelectorAll('#tun-form .tun-target')].every((e) => e.hidden), 'no target for SOCKS');
    $('tun-start').click();
    await until(() => $('tun-running').querySelectorAll('.tun-row').length === 4, 'socks 2 on');
    eq(calls('TunnelStart').at(-1).args[1], { id: '', name: '', kind: 'socks', port: 0, host: '', host_port: 0 }, 'free port');
    eq(calls('SaveTunnel').length, 1, 'not saved');

    // A port in use is reported.
    $('tun-port').value = '15432';
    $('tun-start').click();
    await until(() => $('tun-status').classList.contains('err') && $('tun-status').textContent.includes('15432'), 'busy port');

    // Stop: asks when connections are open.
    T.tunRunning[id].find((x) => x.id === 'tu-pg').conns = 2;
    await until(() => $('tun-running').textContent.includes('2 kết nối đang mở'), 'polled');
    $('tun-running').querySelector('[data-id="tu-pg"] [data-act="stop"]').click();
    await until(() => $('confirm-dialog').open, 'asked');
    $('confirm-dialog').close('ok');
    await until(() => !$('tun-running').querySelector('[data-id="tu-pg"]'), 'stopped');
    eq(calls('TunnelStop').at(-1).args, [id, 'tu-pg'], 'stop args');

    // Auto off, then delete a saved one.
    savedRow('tu-pg').querySelector('input[type="checkbox"]').click();
    await until(() => calls('SaveTunnel').length === 2, 'auto saved');
    eq(calls('SaveTunnel').at(-1).args[0].auto, false, 'auto off');
    savedRow('tu-sx').querySelector('[data-act="delete"]').click();
    await until(() => $('confirm-dialog').open, 'delete asked');
    $('confirm-dialog').close('ok');
    await until(() => !savedRow('tu-sx'), 'deleted');
    eq(calls('DeleteTunnel').at(-1).args, ['tu-sx'], 'delete args');

    $('tun-dialog').close();
    eq($('status-tun-text').textContent, 'Tunnel: 3', 'count after');
    $('side-tab-servers').click();
  });

  test('users tool lists accounts, guards the login user, manages keys, passwords, sudo, lock, create and delete', async () => {
    const id = T.lastTab;
    $('side-tab-tools').click();
    ok(!$('tool-users').disabled, 'usable on a connected tab');
    $('tool-users').click();
    const row = (n) => $('users-list').querySelector(`[data-user="${n}"]`);
    await until(() => $('users-dialog').open && row('admin'), 'list');
    eq(calls('UsersOpen')[0].args, [id], 'UsersOpen args');
    eq([...$('users-list').children].map((r) => r.dataset.user), ['admin', 'root', 'bob'], 'me first, system users hidden');
    $('users-sys').click();
    ok(row('daemon'), 'system users on request');
    $('users-sys').click();

    // The login user: shown, guarded.
    const main = $('users-main');
    ok(main.textContent.includes('bạn đang đăng nhập') && $('us-lock').disabled && $('us-unsudo').disabled && $('us-delete').disabled, 'login user guarded');
    ok(main.querySelector('[data-act="rmkey"]').disabled, 'its last key kept');

    // bob: warnings, keys.
    row('bob').click();
    ok(main.textContent.includes('StrictModes') && main.textContent.includes('không phải key') && main.textContent.includes('rsa 4096'), 'warnings and keys: ' + main.textContent);
    $('us-key').value = '-----BEGIN OPENSSH PRIVATE KEY-----';
    $('us-addkey').click();
    ok($('users-status').classList.contains('err') && !calls('UsersAction').length, 'private key refused here');
    $('us-key').value = 'ssh-ed25519 AAAAC3Nz bob@laptop';
    $('us-addkey').click();
    await until(() => main.querySelectorAll('.us-key').length === 2, 'key added');
    eq(calls('UsersAction')[0].args, [id, { action: 'addkey', user: 'bob', key: 'ssh-ed25519 AAAAC3Nz bob@laptop' }], 'addkey args');
    ok($('us-key').value === '' && $('us-out').textContent.includes('Đã thêm key'), 'cleared, result shown');
    main.querySelector('[data-fp="SHA256:bobkey"] [data-act="rmkey"]').click();
    await until(() => $('confirm-dialog').open, 'remove asked');
    $('confirm-dialog').close('ok');
    await until(() => !main.querySelector('[data-fp="SHA256:bobkey"]'), 'key removed');
    eq(calls('UsersAction').at(-1).args[1], { action: 'rmkey', user: 'bob', blob: 'AAAAbob' }, 'rmkey args');

    // Password: typed twice, sent once, gone from the fields.
    $('us-passwd').click();
    await until(() => $('users-pw').open, 'password dialog');
    $('up-pw').value = 'abc';
    $('up-pw2').value = 'abd';
    $('up-go').click();
    ok($('up-status').textContent.includes('không khớp') && $('users-pw').open, 'mismatch');
    $('up-pw').value = $('up-pw2').value = 'weak';
    key($('up-pw2'), { key: 'Enter' });
    await until(() => $('users-status').classList.contains('err'), 'refused by the server');
    ok($('us-out').textContent.includes('BAD PASSWORD'), 'reason shown');
    $('us-passwd').click();
    await until(() => $('users-pw').open, 'password dialog again');
    ok($('up-pw').value === '', 'fields empty again');
    $('up-pw').value = $('up-pw2').value = 'G00d pass';
    $('up-expire').click();
    $('up-go').click();
    await until(() => !$('users-pw').open && /xong/.test($('users-status').textContent), 'password set');
    eq(calls('UsersAction').at(-1).args[1], { action: 'password', user: 'bob', password: 'G00d pass', expire: true }, 'password args');
    ok($('up-pw').value === '' && $('up-pw2').value === '', 'not left in the fields');

    // sudo, lock, unlock.
    $('us-sudo').click();
    await until(() => $('confirm-dialog').open, 'sudo asked');
    ok($('confirm-message').textContent.includes('nhóm sudo'), 'says how');
    $('confirm-dialog').close('ok');
    await until(() => $('us-unsudo'), 'sudo on');
    $('us-lock').click();
    await until(() => $('confirm-dialog').open, 'lock asked');
    $('confirm-dialog').close('ok');
    await until(() => $('us-unlock') && row('bob').textContent.includes('đã khoá'), 'locked');
    $('us-unlock').click();
    await until(() => $('us-lock'), 'unlocked');
    eq(calls('UsersAction').slice(-3).map((c) => c.args[1].action), ['sudo', 'lock', 'unlock'], 'actions');

    // Create.
    $('users-new').click();
    await until(() => $('users-create').open, 'create dialog');
    eq($('uc-shell').value, '/bin/bash', 'bash by default');
    ok(![...$('uc-shell').options].some((o) => o.value.includes('nologin')), 'no nologin shells');
    $('uc-name').value = 'Eve';
    $('uc-go').click();
    ok($('uc-status').textContent.includes('chữ thường') && $('users-create').open, 'bad name');
    $('uc-name').value = 'eve';
    $('uc-gecos').value = 'Eve Ops';
    $('uc-sudo').click();
    $('uc-key').value = 'ssh-ed25519 AAAAC3Nz eve@pc';
    $('uc-pw').value = $('uc-pw2').value = 'Eve pass 1';
    key($('uc-pw2'), { key: 'Enter' });
    await until(() => row('eve') && row('eve').classList.contains('sel'), 'created and selected');
    eq(calls('UsersAction').at(-1).args[1], { action: 'create', new: { name: 'eve', gecos: 'Eve Ops', shell: '/bin/bash', sudo: true, key: 'ssh-ed25519 AAAAC3Nz eve@pc' }, password: 'Eve pass 1', expire: false }, 'create args');
    ok($('uc-pw').value === '', 'password field cleared');

    // Delete: the name typed again.
    $('us-delete').click();
    await until(() => $('users-del').open, 'delete dialog');
    ok($('ud-go').disabled, 'off until the name is typed');
    $('ud-name').value = 'ev';
    $('ud-name').dispatchEvent(new Event('input'));
    ok($('ud-go').disabled, 'still off');
    $('ud-name').value = 'eve';
    $('ud-name').dispatchEvent(new Event('input'));
    $('ud-home').click();
    $('ud-go').click();
    await until(() => !row('eve'), 'deleted');
    eq(calls('UsersAction').at(-1).args[1], { action: 'delete', user: 'eve', confirm: 'eve', remove_home: true }, 'delete args');
    ok(row('admin').classList.contains('sel'), 'back to the login user');

    $('users-dialog').close();
    await until(() => calls('UsersClose').length === 1, 'UsersClose');
    $('side-tab-servers').click();
  });

  test('a folder refused for lack of permission opens as root after sudo', async () => {
    const id = T.lastTab;
    $('side-tab-files').click();
    const rows = () => [...$('files-list').children];
    await until(() => rows().length > 0, 'listing');
    ok(!$('files-root').classList.contains('on'), 'starts as the login user');
    $('files-path').value = '/root';
    $('files-path-form').requestSubmit();
    await until(() => calls('FilesSudo').length === 1, 'FilesSudo after the refusal');
    eq(calls('FilesSudo')[0].args, [id], 'sudo args');
    await until(() => $('files-path').value === '/root' && rows().length === 1, '/root listed');
    ok($('files-root').classList.contains('on'), 'root button on');
    $('files-root').click();
    await until(() => calls('FilesUser').length === 1, 'FilesUser');
    await until(() => !$('files-root').classList.contains('on'), 'back to the login user');
    await until(() => $('files-path').value === '/home/me', 'home, since /root is closed to the login user');
    eq(calls('FilesSudo').length, 1, 'no second sudo');
    $('side-tab-servers').click();
  });

  test('with many tabs open, the active terminal is the one under the mouse', async () => {
    const btns = [...$('tabs').children];
    ok(btns.length >= 3, 'needs three open tabs, have ' + btns.length);
    const was = btns.find((b) => b.classList.contains('active'));
    for (const b of [...btns, was]) {
      b.click();
      const pane = document.querySelector('.pane.active');
      const r = activeTerm().element.getBoundingClientRect();
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      ok(hit && pane.contains(hit), `tab ${b.textContent}: the point hits ${hit && (hit.className || hit.tagName)} in another pane`);
      const others = [...document.querySelectorAll('.pane')].filter((p) => p !== pane);
      ok(others.every((p) => getComputedStyle(p).display === 'none'), 'other panes not displayed (xterm pauses drawing them)');
    }

    // Output that reaches a hidden tab is there, fitted, when it is shown.
    btns[0].click();
    const id = T.lastTab;
    T.data(id, 'while-hidden-1\r\nwhile-hidden-2\r\n');
    await until(() => acked(id) === T.emitted[id], 'hidden tab acknowledges its output');
    btns.at(-1).click();
    await until(() => screenText(activeTerm()).some((l) => l.includes('while-hidden-2')), 'output written while hidden');
    await sleep(50);
    const t = activeTerm();
    ok(t.cols > 20 && t.rows > 5, `shown tab fitted, ${t.cols}x${t.rows}`);
    was.click();
  });

  test('multi mode types into every ticked, connected tab', async () => {
    // Name every open tab after its id, all connected.
    const last = Number(T.lastTab.slice(3));
    for (let k = 1; k <= last; k++) {
      T.emit('tab:state', { id: 'tab' + k, title: 'm' + k, target: 'u@h' + k, state: 'connected', internet: { state: '' } });
    }
    const btns = [...$('tabs').children];
    const ids = btns.map((b) => 'tab' + b.querySelector('.tab-title').textContent.slice(1));
    ok(ids.length >= 3, 'needs three open tabs, have ' + ids.length);
    const [a, b, c] = ids;
    T.emit('tab:state', { id: c, title: 'm' + c.slice(3), target: 'u@h', state: 'closed', internet: { state: '' } });
    btns[0].click();
    ok($('multi-bar').hidden, 'bar hidden while off');
    ok(btns.every((x) => x.querySelector('.tab-multi').hidden), 'no checkboxes while off');

    key(activeTerm().textarea, { key: 'M', code: 'KeyM', ctrlKey: true, shiftKey: true, keyCode: 77 });
    ok(!$('multi-bar').hidden, 'bar shown');
    ok($('app').classList.contains('multi-on'), 'warning outline');
    ok($('stage').classList.contains('grid'), 'panes tiled');
    eq($('stage').style.gridTemplateColumns, `repeat(${Math.ceil(Math.sqrt(ids.length))}, minmax(0px, 1fr))`, 'grid columns');
    const heads = [...document.querySelectorAll('.pane-head .pane-title')].map((x) => x.textContent);
    ok(ids.every((x) => heads.includes('m' + x.slice(3))), 'pane titles ' + heads);
    ok([...document.querySelectorAll('.pane')].filter((p) => p.classList.contains('ticked')).length === ids.length - 1, 'ticked panes marked');
    ok(btns[0].querySelector('.tab-multi').checked && btns[1].querySelector('.tab-multi').checked, 'connected tabs ticked');
    ok(!btns[2].querySelector('.tab-multi').checked, 'closed tab not ticked');
    ok($('multi-text').textContent.includes(`${ids.length - 1} máy`), 'count: ' + $('multi-text').textContent);

    const before = Object.fromEntries(ids.map((id) => [id, writes(id)]));
    const typed = (id) => writes(id).slice(before[id].length);
    activeTerm().input('uptime\r');
    await until(() => typed(a) === 'uptime\r' && typed(b) === 'uptime\r', () => `broadcast, have ${typed(a)}|${typed(b)}`);
    await sleep(30);
    eq(typed(c), '', 'closed tab (Enter would reconnect it)');

    // Untick b: it stops getting keys.
    const box = btns[1].querySelector('.tab-multi');
    box.checked = false;
    box.dispatchEvent(new Event('change'));
    ok(!btns[1].classList.contains('in-multi'), 'unticked tab unmarked');
    activeTerm().input('w');
    await until(() => typed(a) === 'uptime\rw', 'a gets w');
    await sleep(30);
    eq(typed(b), 'uptime\r', 'unticked tab');

    $('multi-off').click();
    ok($('multi-bar').hidden && !$('app').classList.contains('multi-on'), 'off');
    ok(!$('stage').classList.contains('grid'), 'one terminal again');
    activeTerm().input('z');
    await until(() => typed(a) === 'uptime\rwz', 'a gets z');
    await sleep(30);
    eq([typed(b), typed(c)], ['uptime\r', ''], 'others after multi mode is off');
  });

  test('run tool runs a saved script on ticked servers and shows each one\'s output', async () => {
    const btns = [...$('tabs').children];
    const ids = btns.map((b) => 'tab' + b.querySelector('.tab-title').textContent.slice(1));
    ok(ids.length >= 3, 'needs three tabs');
    const [a, b, c] = ids;
    T.emit('tab:state', { id: c, title: 'm' + c.slice(3), target: 'u@h', state: 'closed', internet: { state: '' } });
    btns[0].click();
    $('side-tab-tools').click();
    ok(!$('tool-run').disabled, 'run tool usable');
    $('tool-run').click();
    await until(() => $('run-dialog').open && $('run-scripts').querySelector('[data-id="sc1"]'), 'dialog with saved scripts');
    const ticks = () => [...$('run-targets').querySelectorAll('input')].filter((x) => x.checked).map((x) => x.dataset.tab);
    eq(ticks(), [a], 'the active tab ticked');
    ok(![...$('run-targets').querySelectorAll('input')].some((x) => x.dataset.tab === c), 'closed tab not listed');
    $('run-scripts').querySelector('[data-id="sc1"]').click();
    eq($('run-script').value, 'df -h /', 'saved script loaded');
    $('run-all').click();
    eq(ticks(), ids.filter((x) => x !== c), 'all connected ticked');

    $('run-go').click();
    await until(() => $('confirm-dialog').open, 'asked before running on many');
    ok($('confirm-message').textContent.includes(`${ids.length - 1} server`), 'count said');
    $('confirm-dialog').close('ok');
    await until(() => calls('RunStart').length === 1 && !$('run-stop').hidden, 'RunStart');
    eq(calls('RunStart')[0].args[0], { tabs: ids.filter((x) => x !== c), script: 'df -h /', sudo: false }, 'run request');
    ok($('run-script').readOnly && $('run-go').hidden, 'locked while running');
    const res = (id) => $('run-results').querySelector(`[data-tab="${id}"]`);
    await until(() => res(a) && res(a).querySelector('pre').textContent === 'early green\n', () => 'early output, have ' + (res(a) && res(a).querySelector('pre').textContent));

    T.emit('run:out', 'run1', b, 'copy 10%\rcopy 50%\rcopy 100%\nnext\n');
    T.emit('run:out', 'other', b, 'not this run\n');
    T.emit('run:end', 'run1', a, { status: 'ok', code: 0, ms: 1200 });
    T.emit('run:end', 'run1', b, { status: 'failed', code: 2, ms: 300 });
    await until(() => res(b).classList.contains('failed') && res(a).classList.contains('ok'), 'ends shown');
    await until(() => res(b).querySelector('pre').textContent === 'copy 100%\nnext\n', () => 'progress line, have ' + JSON.stringify(res(b).querySelector('pre').textContent));
    ok(res(b).querySelector('.run-state').textContent.startsWith('Lỗi (mã 2)'), 'exit code shown: ' + res(b).querySelector('.run-state').textContent);
    for (const id of ids.slice(2).filter((x) => x !== c)) T.emit('run:end', 'run1', id, { status: 'error', code: -1, error: 'mất kết nối tới server', ms: 5 });
    T.emit('run:done', 'run1');
    await until(() => !$('run-go').hidden && $('run-stop').hidden, 'done');
    ok($('run-status').classList.contains('err') && /không thành công/.test($('run-status').textContent), 'summary: ' + $('run-status').textContent);
    $('run-only-bad').click();
    await until(() => res(a).hidden && !res(b).hidden, 'only failures shown');
    $('run-only-bad').click();

    $('run-export').click();
    await until(() => calls('SaveText').length >= 1 && calls('SaveText').at(-1).args[0].startsWith('ket-qua-'), 'export');
    const text = calls('SaveText').at(-1).args[1];
    ok(text.includes('# df -h /') && text.includes('===== m' + a.slice(3)) && text.includes('copy 100%'), 'export text');

    // Save under a new name, then delete the old one.
    $('run-script').value = 'uptime';
    $('run-sudo').checked = true;
    $('run-save').click();
    await until(() => $('input-dialog').open, 'name asked');
    $('input-value').value = 'load';
    $('input-dialog').close('ok');
    await until(() => calls('SaveScript').length === 1, 'SaveScript');
    eq(calls('SaveScript')[0].args[0], { id: '', name: 'load', body: 'uptime', sudo: true }, 'saved');
    await until(() => $('run-scripts').querySelector('[data-id="sc2"]'), 'listed');
    $('run-scripts').querySelector('[data-id="sc1"] .run-del').click();
    await until(() => $('confirm-dialog').open, 'delete asked');
    $('confirm-dialog').close('ok');
    await until(() => calls('DeleteScript').length === 1 && !$('run-scripts').querySelector('[data-id="sc1"]'), 'deleted');

    // A single server without sudo runs without asking; closing while it
    // runs asks, then stops it.
    $('run-all').click();
    [...$('run-targets').querySelectorAll('input')].find((x) => x.dataset.tab === a).click();
    $('run-sudo').checked = false;
    $('run-go').click();
    await until(() => calls('RunStart').length === 2 && !$('run-stop').hidden, 'second run');
    eq(calls('RunStart')[1].args[0].tabs, [a], 'one server');
    $('run-dialog').querySelector('button[value="close"]').click();
    await until(() => $('confirm-dialog').open, 'close asks');
    $('confirm-dialog').close('ok');
    await until(() => calls('RunStop').length === 1 && !$('run-dialog').open, 'stopped and closed');
    eq(calls('RunStop')[0].args, ['run2'], 'RunStop args');
    T.emit('run:done', 'run2');
    $('side-tab-servers').click();
  });

  test('network checks run from the active tab\'s server and keep a history', async () => {
    const first = $('tabs').children[0];
    first.click();
    const id = 'tab' + first.querySelector('.tab-title').textContent.slice(1);
    $('side-tab-tools').click();
    ok(!$('tool-nc').disabled, 'usable');
    $('tool-nc').click();
    await until(() => $('nc-dialog').open, 'dialog');
    eq($('nc-kinds').children.length, 7, 'kinds');
    ok(!$('nc-host-f').hidden && $('nc-ports-f').hidden && $('nc-url-f').hidden && $('nc-sudo-f').hidden, 'ping wants a host only');
    ok(document.activeElement === $('nc-host'), 'focus in the host field');
    $('nc-host').value = 'db01';
    $('nc-host').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
    await until(() => calls('NetCheckStart').length === 1, 'started by Enter');
    ok($('nc-dialog').open, 'Enter did not close the dialog');
    eq(calls('NetCheckStart')[0].args, [id, { kind: 'ping', target: 'db01' }, false], 'ping args');
    const blocks = () => [...$('nc-results').children];
    await until(() => blocks().length === 1 && blocks()[0].querySelector('pre').textContent === '== early\n', 'early output kept');
    T.emit('run:out', 'nc1', id, '4 packets transmitted, 4 received\n');
    T.emit('run:end', 'nc1', id, { status: 'ok', code: 0, ms: 3100 });
    T.emit('run:done', 'nc1');
    await until(() => blocks()[0].classList.contains('ok') && !$('nc-go').hidden, 'ping done');
    ok(blocks()[0].textContent.includes('Ping db01'), 'labelled');

    $('nc-kinds').querySelector('[data-kind="tcp"]').click();
    ok(!$('nc-ports-f').hidden, 'tcp wants ports');
    $('nc-go').click();
    ok($('nc-status').classList.contains('err') && $('nc-status').textContent.includes('cổng'), 'ports asked for');
    $('nc-ports').value = '22,443';
    $('nc-go').click();
    await until(() => calls('NetCheckStart').length === 2 && blocks().length === 2, 'tcp started');
    eq(calls('NetCheckStart')[1].args[1], { kind: 'tcp', target: 'db01', ports: '22,443' }, 'tcp args');
    ok(blocks()[0].textContent.includes('db01 : 22,443') && blocks()[1].classList.contains('shut'), 'newest on top, older folded');
    T.emit('run:end', 'nc2', id, { status: 'failed', code: 1, ms: 5000 });
    T.emit('run:done', 'nc2');
    await until(() => blocks()[0].classList.contains('failed') && $('nc-status').classList.contains('err'), 'tcp failed');

    $('nc-kinds').querySelector('[data-kind="listen"]').click();
    ok($('nc-host-f').hidden && !$('nc-sudo-f').hidden, 'listen: sudo, no host');
    $('nc-sudo').checked = true;
    $('nc-go').click();
    await until(() => calls('NetCheckStart').length === 3 && !$('nc-stop').hidden, 'listen running');
    eq(calls('NetCheckStart')[2].args.slice(1), [{ kind: 'listen' }, true], 'listen with sudo');
    $('nc-dialog').querySelector('button[value="close"]').click();
    await until(() => !$('nc-dialog').open && calls('RunStop').some((c) => c.args[0] === 'nc3'), 'closing stops it');
    T.emit('run:done', 'nc3');
    $('side-tab-servers').click();
  });

  test('firewall tool lists rules, refuses cutting SSH, applies a port under rollback, keeps and undoes', async () => {
    $('side-tab-tools').click();
    ok(!$('tool-fw').disabled, 'usable on a connected tab');
    $('tool-fw').click();
    const rows = () => [...$('fw-main').querySelectorAll('#fw-rules tbody tr')];
    await until(() => $('fw-dialog').open && rows().length === 2, 'rules');
    const id = calls('FwOpen')[0].args[0];
    ok(id && calls('FwOpen')[0].args.length === 1, 'FwOpen on the active tab');
    const main = $('fw-main');
    ok(main.textContent.includes('ufw') && main.textContent.includes('Đang bật') && main.textContent.includes('10.0.0.5 → cổng 22'), 'state and the SSH connection');
    ok(main.textContent.includes('Do docker quản lý') && main.querySelector('details.fw-raw'), 'managed chains and the raw listing');
    eq($('fw-policy').value, 'deny', 'policy');

    // Blocking the connection's own address: Go refuses, nothing to apply.
    $('fw-op').value = 'deny-source';
    $('fw-op').dispatchEvent(new Event('change'));
    $('fw-source').value = '10.0.0.5';
    $('fw-source').dispatchEvent(new Event('input'));
    $('fw-add').click();
    await until(() => $('fw-status').classList.contains('err'), 'refused');
    ok($('fw-status').textContent.includes('SSH') && !$('fw-review').open, 'reason shown, no review');

    // Open a port: plan shown first, then applied, then waiting.
    $('fw-op').value = 'allow-port';
    $('fw-op').dispatchEvent(new Event('change'));
    $('fw-source').value = '';
    $('fw-source').dispatchEvent(new Event('input'));
    $('fw-ports').value = '8443';
    $('fw-ports').dispatchEvent(new Event('input'));
    $('fw-add').click();
    await until(() => $('fw-review').open, 'review');
    eq(calls('FwPlan').at(-1).args[1], { op: 'allow-port', ports: '8443', proto: 'tcp', source: '', comment: '', zone: '' }, 'the change');
    ok($('fw-review-body').textContent.includes('ufw allow 8443/tcp') && $('fw-review-body').textContent.includes('60 giây'), 'commands and the rollback');
    eq(calls('FwApply').length, 0, 'nothing ran yet');
    $('fw-review-ok').click();
    await until(() => $('fw-keep') && rows().length === 3, 'applied, waiting');
    eq(calls('FwApply')[0].args, [id, T.fwPlan.id], 'the plan shown');
    ok(/\d+ giây/.test($('fw-left').textContent) && $('fw-add').disabled, 'countdown; no other change meanwhile');
    const esc = new Event('cancel', { cancelable: true });
    $('fw-dialog').dispatchEvent(esc);
    ok(esc.defaultPrevented, 'Esc does not close it while a change waits');
    $('fw-keep').click();
    await until(() => calls('FwKeep').length === 1 && !$('fw-keep'), 'kept');
    ok($('fw-status').textContent === 'Đã giữ thay đổi.' && !$('fw-add').disabled, 'kept, editable again');

    // Delete it, then undo at once.
    const del = rows()[2].querySelector('.fw-del');
    del.click();
    await until(() => $('fw-review').open, 'delete review');
    eq(calls('FwPlan').at(-1).args[1], { op: 'delete', rule: 'ufw|allow 8443/tcp' }, 'delete by ID');
    $('fw-review-ok').click();
    await until(() => $('fw-revert'), 'waiting again');
    $('fw-revert').click();
    await until(() => calls('FwRevert').length === 1 && !$('fw-revert'), 'undone');
    eq($('fw-status').textContent, 'Đã hoàn tác về như trước.', 'undone message');

    // Cancelling a review runs nothing.
    $('fw-policy').value = 'reject';
    $('fw-policy-set').click();
    await until(() => $('fw-review').open, 'policy review');
    eq(calls('FwPlan').at(-1).args[1], { op: 'policy', policy: 'reject' }, 'policy change');
    const applied = calls('FwApply').length;
    $('fw-review-cancel').click();
    await until(() => !$('fw-review').open, 'cancelled');
    eq(calls('FwApply').length, applied, 'nothing applied');

    $('fw-dialog').close();
    await until(() => calls('FwClose').length === 1, 'FwClose');
    $('side-tab-servers').click();
  });

  test('tools open as floating windows, several at once: front, drag, minimise, Esc, move to another server, close with the tab', async () => {
    const connectTo = async (target, title) => {
      $('side-tab-servers').click();
      $('quick-input').value = target;
      $('quick-form').requestSubmit();
      await until(() => calls('Connect').length && calls('Connect').at(-1).args[0].target === target, 'connect ' + target);
      const id = T.lastTab;
      T.emit('tab:state', { id, title, target, state: 'connected', internet: { state: '' } });
      await sleep(10);
      return id;
    };
    const tabBtn = (title) => [...$('tabs').children].find((t) => t.textContent.includes(title));
    const a = await connectTo('ops@w1', 'w1');
    const b = await connectTo('ops@w2', 'w2');
    const z = (id) => Number($(id).style.zIndex);
    const dock = () => [...$('tool-dock').children];
    const nT = calls('TimeOpen').length;
    const nU = calls('UsersOpen').length;

    $('side-tab-tools').click();
    $('tool-time').click();
    await until(() => $('time-dialog').open && calls('TimeOpen').length === nT + 1, 'time window');
    $('tool-users').click();
    await until(() => $('users-dialog').open && calls('UsersOpen').length === nU + 1, 'users window');
    ok($('time-dialog').open && !document.querySelector('dialog:modal'), 'both open, neither modal');
    ok(z('users-dialog') > z('time-dialog'), 'the last opened in front');
    eq(dock().map((x) => x.dataset.win), ['time-dialog', 'users-dialog'], 'dock');
    ok(dock()[1].classList.contains('top') && dock()[1].textContent.includes('w2'), 'dock: front one marked, server named');

    // A click brings a window to the front.
    $('time-body').dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
    ok(z('time-dialog') > z('users-dialog'), 'clicked one in front');

    // Dragged by its title bar.
    const head = $('time-dialog').querySelector('.dialog-head');
    const r0 = { left: Number($('time-dialog').dataset.x), top: Number($('time-dialog').dataset.y) };
    head.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, button: 0, pointerId: 7, clientX: r0.left + 300, clientY: r0.top + 10 }));
    head.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 7, clientX: r0.left + 260, clientY: r0.top - 10 }));
    head.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 7 }));
    const r1 = { left: parseFloat($('time-dialog').style.left), top: parseFloat($('time-dialog').style.top) };
    eq([Math.round(r1.left - r0.left), Math.round(r1.top - r0.top)], [-40, -20], 'moved with the pointer');

    // Minimised to the dock and back.
    $('users-dialog').querySelector('.win-min').click();
    ok($('users-dialog').open && $('users-dialog').classList.contains('min'), 'minimised, still open');
    ok(dock()[1].classList.contains('min'), 'dock shows it minimised');
    dock()[1].click();
    ok(!$('users-dialog').classList.contains('min') && z('users-dialog') > z('time-dialog'), 'restored in front');

    // The same tool again only comes to the front.
    $('tool-time').click();
    await sleep(20);
    eq(calls('TimeOpen').length, nT + 1, 'not opened again');
    ok(z('time-dialog') > z('users-dialog'), 'brought forward');

    // Esc closes the window it is pressed in; the other stays.
    const nUC = calls('UsersClose').length;
    const nTC = calls('TimeClose').length;
    key($('users-dialog').querySelector('input'), { key: 'Escape', code: 'Escape', keyCode: 27 });
    await until(() => !$('users-dialog').open && calls('UsersClose').length === nUC + 1, 'Esc closed the users window');
    ok($('time-dialog').open && calls('TimeClose').length === nTC, 'time window untouched');

    // From another server's tab: asks, then moves the window there.
    tabBtn('w1').click();
    $('side-tab-tools').click();
    $('tool-time').click();
    await until(() => $('confirm-dialog').open, 'asks to move');
    ok(/ops@w2.*ops@w1/.test($('confirm-message').textContent), 'names both servers: ' + $('confirm-message').textContent);
    $('confirm-dialog').close('ok');
    await until(() => calls('TimeOpen').length === nT + 2 && calls('TimeClose').length === nTC + 1, 'moved');
    eq(calls('TimeClose').at(-1).args, [b], 'closed for w2');
    eq(calls('TimeOpen').at(-1).args, [a], 'opened for w1');
    eq($('time-dialog').dataset.tab, a, 'now for w1');

    // Closing a tab closes its tool windows.
    key(activeTerm().textarea, { key: 'W', code: 'KeyW', ctrlKey: true, shiftKey: true, keyCode: 87 });
    await until(() => !$('time-dialog').open, 'closed with its tab');
    eq(dock().length, 0, 'dock empty');
    tabBtn('w2').click();
    await sleep(10);
    key(activeTerm().textarea, { key: 'W', code: 'KeyW', ctrlKey: true, shiftKey: true, keyCode: 87 });
    await until(() => !tabBtn('w2'), 'w2 closed');
  });

  test('a tool window pops out into a window of its own, keeps working, docks back, closes with its window', async () => {
    $('side-tab-servers').click();
    $('quick-input').value = 'ops@p1';
    $('quick-form').requestSubmit();
    await until(() => calls('Connect').length && calls('Connect').at(-1).args[0].target === 'ops@p1', 'connect');
    const id = T.lastTab;
    T.emit('tab:state', { id, title: 'p1', target: 'ops@p1', state: 'connected', internet: { state: '' } });
    await sleep(10);
    const dockItem = (win) => [...$('tool-dock').children].find((x) => x.dataset.win === win);
    const u = $('users-dialog');
    const t = $('time-dialog');
    $('side-tab-tools').click();
    $('tool-users').click();
    await until(() => u.open && u.querySelector('#users-list').children.length, 'users window');
    $('tool-time').click();
    await until(() => t.open && t.querySelector('input'), 'time window');

    // Out: the dialog moves into a popup, styled, with the icons.
    u.querySelector('.win-out').click();
    const doc = u.ownerDocument;
    ok(doc !== document && u.open && u.classList.contains('popped'), 'moved into a window of its own');
    const w = doc.defaultView;
    ok(doc.title.includes('User & SSH key') && doc.title.includes('ops@p1'), 'window title: ' + doc.title);
    await until(() => w.getComputedStyle(u).position === 'fixed', 'styles copied');
    ok(doc.querySelector('symbol#i-x'), 'icons copied');
    ok(doc.getElementById('users-create'), 'its own dialogs went with it');
    ok(dockItem('users-dialog').classList.contains('out'), 'dock marks it');
    ok(t.ownerDocument === document && t.open, 'the other tool stays in the app');

    // Its code still runs: reload calls Go, its dialog opens in that window.
    const nU = calls('UsersOpen').length;
    u.querySelector('#users-reload').click();
    await until(() => calls('UsersOpen').length === nU + 1, 'reload from the popped window');
    await until(() => !u.querySelector('#users-new').disabled, 'loaded');
    u.querySelector('#users-new').click();
    const c = doc.getElementById('users-create');
    ok(c.open && c.matches(':modal') && c.ownerDocument === doc, 'create dialog shown in the popped window');
    c.close();
    await sleep(10);

    // Back into the app: in place, still open; the popup goes.
    u.querySelector('.win-in').click();
    ok(u.ownerDocument === document && u.open && !u.classList.contains('popped'), 'docked back, still open');
    ok($('users-create'), 'its dialogs back too');
    await until(() => w.closed, 'popup closed');
    ok(!dockItem('users-dialog').classList.contains('out'), 'dock: in the app again');

    // Closing the popped window from its title bar closes the tool.
    u.querySelector('.win-out').click();
    const w2 = u.ownerDocument.defaultView;
    const nUC = calls('UsersClose').length;
    w2.close();
    await until(() => !u.open && calls('UsersClose').length === nUC + 1, 'closed with its window');
    ok(u.ownerDocument === document && !u.classList.contains('popped'), 'element back in the app');
    ok($('users-create') && $('toast') && $('confirm-dialog'), 'nothing left behind');

    // Dragged so that it sticks out of the app's window: it pops out at
    // once, without letting go, and follows the pointer.
    const th = t.querySelector('.dialog-head');
    const tx = Number(t.dataset.x);
    const ty = Number(t.dataset.y);
    const tw = t.offsetWidth;
    const room = innerWidth - (tx + tw); // to the right edge
    th.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, button: 0, pointerId: 9, clientX: tx + 200, clientY: ty + 10 }));
    th.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 9, buttons: 1, clientX: tx + 200 + room - 2, clientY: ty + 10 }));
    ok(t.ownerDocument === document && Math.round(Number(t.dataset.x)) === Math.round(tx + room - 2), 'still inside: just moves');
    th.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 9, buttons: 1, clientX: tx + 200 + room + 20, clientY: ty + 10 }));
    ok(t.ownerDocument !== document && t.classList.contains('popped'), 'sticking out: popped out at once');
    dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 9, buttons: 1, screenX: 300, screenY: 200 }));
    dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 9 }));
    ok(t.classList.contains('popped') && t.open, 'still out once let go');
    t.querySelector('.win-in').click();
    ok(t.ownerDocument === document && t.open, 'docked back');

    // Esc in a popped window closes it like in the app.
    t.querySelector('.win-out').click();
    const w3 = t.ownerDocument.defaultView;
    const nTC = calls('TimeClose').length;
    key(t.querySelector('input'), { key: 'Escape', code: 'Escape', keyCode: 27 });
    await until(() => !t.open && calls('TimeClose').length === nTC + 1, 'Esc closed it');
    await until(() => w3.closed, 'and its window');
    ok(t.ownerDocument === document, 'time window back in the app');

    key(activeTerm().textarea, { key: 'W', code: 'KeyW', ctrlKey: true, shiftKey: true, keyCode: 87 });
    await until(() => ![...$('tabs').children].some((x) => x.textContent.includes('p1')), 'tab closed');
  });

  test('the version label checks for a newer release: portable opens the page, installed downloads and installs', async () => {
    // A development build checks nothing.
    $('version').click();
    await until(() => /build thử/.test($('toast').textContent), 'dev build toast');
    ok(!$('update-dialog').open, 'no dialog for a development build');
    T.update = { current: 'v0.1.0', latest: '0.1.0', newer: false, installed: true, can_update: true };
    $('version').click();
    await until(() => /mới nhất \(0\.1\.0\)/.test($('toast').textContent), 'up to date toast');
    ok(!$('update-dialog').open, 'no dialog when up to date');

    // A portable copy is sent to the download page.
    const page = 'https://github.com/lawless0910/LawOps/releases/tag/v0.2.0';
    T.update = { current: 'v0.1.0', latest: '0.2.0', newer: true, notes: '## Mới\n- **Tunnel** nhanh hơn\n- Sửa lỗi `ssh`', page, installed: false, can_update: false };
    $('version').click();
    await until(() => $('update-dialog').open, 'update dialog (portable)');
    ok($('version').classList.contains('has-update'), 'version label marked');
    eq($('update-sub').textContent, 'Bản 0.2.0, bạn đang dùng 0.1.0.', 'versions');
    eq($('update-notes').textContent, 'Mới\n- Tunnel nhanh hơn\n- Sửa lỗi ssh', 'release notes shown without Markdown marks');
    ok(/portable/.test($('update-warn').textContent), 'portable explained');
    eq($('update-go').textContent, 'Mở trang tải về', 'portable button');
    $('update-go').click();
    await until(() => !$('update-dialog').open, 'closed after opening the page');
    eq(calls('OpenReleasePage').at(-1).args, [page], 'page opened');

    // "Bỏ qua bản này" remembers the version (automatic checks stay quiet).
    T.update = { ...T.update, installed: true, can_update: true };
    $('version').click();
    await until(() => $('update-dialog').open, 'update dialog (installed)');
    $('update-skip').click();
    ok(!$('update-dialog').open, 'skip closes');
    eq(localStorage.getItem('lo.skipUpdate'), '0.2.0', 'skipped version remembered');

    // An installed copy updates itself; a failure can be retried.
    $('version').click();
    await until(() => $('update-dialog').open, 'a manual check shows a skipped version');
    eq($('update-go').textContent, 'Cập nhật ngay', 'update button');
    ok(/phiên SSH mở/.test($('update-warn').textContent) && !$('update-warn').hidden, 'open sessions warned');
    T.updateFail = 'the downloaded installer is damaged';
    $('update-go').click();
    await until(() => /Không cập nhật được: .*damaged/.test($('update-status').textContent), 'failure shown');
    ok(!$('update-go').disabled && $('update-progress').hidden, 'can retry');
    T.updateFail = '';
    $('update-go').click();
    await until(() => /tự mở lại/.test($('update-status').textContent), 'installing');
    eq($('update-bar').style.width, '100%', 'progress bar full');
    ok($('update-go').disabled && $('update-later').disabled && $('update-skip').disabled, 'buttons locked while Setup runs');
    const esc = new Event('cancel', { cancelable: true });
    $('update-dialog').dispatchEvent(esc);
    ok(esc.defaultPrevented, 'Esc does not close it while updating');
    eq(calls('UpdateInstall').length, 2, 'install calls');
    $('update-dialog').close(); // the real app quits here
    localStorage.removeItem('lo.skipUpdate');
  });

  test('terminals on screen draw with WebGL, six at most, and fall back when the GPU context is lost', async () => {
    const gl = (t) => !!t.element.querySelector('.xterm-screen canvas') && !t.element.querySelector('.xterm-rows');
    const glCount = () => T.terms.filter((t) => t.element && t.element.isConnected && gl(t)).length;
    const btns = [...$('tabs').children];
    ok(btns.length > 6, 'needs more tabs than WebGL contexts, have ' + btns.length);
    const was = btns.find((b) => b.classList.contains('active'));
    for (const b of [...btns, was]) {
      b.click();
      await until(() => gl(activeTerm()), () => `tab ${b.textContent} to draw with WebGL (${glCount()} do, grid ${$('stage').classList.contains('grid')})`);
      ok(glCount() <= 6, `${glCount()} terminals draw with WebGL, the most is 6`);
    }
    // A context the GPU does not give back leaves the DOM renderer, with
    // the text still there; showing the tab again tries WebGL again.
    const t = activeTerm();
    const before = screenText(t).join('\n');
    const ctx = [...t.element.querySelectorAll('.xterm-screen canvas')].map((c) => c.getContext('webgl2')).find(Boolean);
    ctx.getExtension('WEBGL_lose_context').loseContext();
    await sleep(3500); // xterm waits 3 s for the context to come back
    await until(() => !gl(t) && t.element.querySelector('.xterm-rows'), 'DOM renderer after the context is lost');
    eq(screenText(t).join('\n'), before, 'text after the context is lost');
    btns.find((b) => b !== was).click();
    was.click();
    await until(() => gl(activeTerm()), 'WebGL again when the tab is shown');
  });

  test('Ctrl+Shift+W closes tabs, then the welcome screen returns', async () => {
    const ids = [];
    while ($('tabs').children.length) {
      const n = $('tabs').children.length;
      key(activeTerm().textarea, { key: 'W', code: 'KeyW', ctrlKey: true, shiftKey: true, keyCode: 87 });
      await sleep(30);
      eq($('tabs').children.length, n - 1, 'tabs after one Ctrl+Shift+W');
      ids.push(calls('CloseTab').at(-1).args[0]);
    }
    eq(ids.length, 7, 'tabs closed');
    ok(!$('welcome').hidden, 'welcome screen visible');
    eq($('status-text').textContent, 'Chưa có phiên nào', 'status');
    eq(document.querySelectorAll('.term').length, 0, 'terminals left behind');
    // Late events for a closed tab are dropped.
    T.emit('tab:state', { id: ids[0], title: 'x', target: 'y', state: 'closed' });
    T.data(ids[0], 'late');
    await sleep(30);
    eq($('tabs').children.length, 0, 'tabs after late events');
  });

  test('a long key file name is cut short, not widening the welcome screen', async () => {
    const w = $('welcome');
    ok(!w.hidden, 'welcome screen visible');
    T.pickResult = 'C:\\keys\\' + 'k'.repeat(300);
    $('welcome-key-pick').click();
    await until(() => !$('welcome-key').hidden, 'chip');
    const name = $('welcome-key').querySelector('.key-chip-name');
    ok(name.scrollWidth > name.clientWidth, 'name cut short');
    ok(w.scrollWidth <= w.clientWidth, `welcome screen ${w.scrollWidth}px wide, room for ${w.clientWidth}px`);
    $('welcome-key').querySelector('.key-chip-clear').click();
    ok($('welcome-key').hidden, 'cleared');
    ok(document.activeElement === $('welcome-input'), 'focus in the welcome input');
  });

  async function run() {
    const results = [];
    for (const t of tests) {
      try {
        await t.fn();
        results.push({ name: t.name, ok: true });
      } catch (e) {
        results.push({ name: t.name, ok: false, err: String((e && e.message) || e) });
      }
    }
    const out = document.createElement('pre');
    out.id = 'uitest-results';
    // ASCII only, so the console encoding of the runner cannot mangle it.
    out.textContent = JSON.stringify(results)
      .replace(/[\u007f-￿]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'));
    document.body.append(out);
  }

  window.addEventListener('error', (e) => {
    const out = document.createElement('pre');
    out.id = 'uitest-page-error';
    out.textContent = String(e.message);
    document.body.append(out);
  });
  document.addEventListener('DOMContentLoaded', () => setTimeout(run, 50));
})();
