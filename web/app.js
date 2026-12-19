'use strict';

// Remove the one-use login credential before loading the user's workspace.
let login = new URLSearchParams(location.hash.slice(1)).get('token');
const requestedDesktop = new URLSearchParams(location.hash.slice(1)).get('desktop');
if (login !== null) history.replaceState(null, '', location.pathname + location.search);
const qs = (selector) => document.querySelector(selector);
const main = qs('#main');
const dialog = qs('#modal');
const sidebar = qs('#sidebar');
const shell = qs('#shell');
const smallScreen = matchMedia('(max-width: 760px)');
const accessKey = 'meadowvm.session';
let accessToken = '', state, connected = false, loggedOut = false, authenticating = true;
let pendingCreation = null;
let quickNetwork = 'nat';
let viewKey, actionBusy = false, pollTask, logTask, toastTimer, eventsRequest;
let term = '', filter = '', asideRendered = '';

function readStorage(kind, key) {
  try {
    return globalThis[kind].getItem(key);
  } catch {
    return null;
  }
}
function writeStorage(kind, key, value) {
  try {
    if (value) globalThis[kind].setItem(key, value);
    else globalThis[kind].removeItem(key);
  } catch { /* Private browsing can limit storage. Keep this tab usable. */ }
}
function theme(mode) {
  if (!['light', 'dark'].includes(mode)) mode = 'system';
  document.documentElement.dataset.appearance = mode;
  document.querySelectorAll('[data-theme]').forEach((b) => {
    b.setAttribute('aria-pressed', String(b.dataset.theme === mode));
  });
}
theme(readStorage('localStorage', 'meadowvm.theme'));
function setPanel(open) {
  shell.classList.toggle('collapsed', !open);
  sidebar.inert = !open;
  qs('#stage').inert = open && smallScreen.matches;
  qs('#expand').setAttribute('aria-expanded', String(open));
  if (!smallScreen.matches) writeStorage('localStorage', 'meadowvm.collapse', open ? '' : '1');
}
function resetPanel() {
  setPanel(!smallScreen.matches && !readStorage('localStorage', 'meadowvm.collapse'));
}
resetPanel();
smallScreen.addEventListener('change', resetPanel);

function el(tag, cls, ...children) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  for (const child of children) if (child != null && child !== false) n.append(child);
  return n;
}
const div = (cls, ...c) => el('div', cls, ...c);
const span = (cls, ...c) => el('span', cls, ...c);
const sub = (...c) => el('p', 'muted', ...c);
const title = (...c) => el('h2', null, ...c);
function icon(name) {
  if (!name) return null;
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', 'icon');
  svg.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(svg.namespaceURI, 'use');
  use.setAttribute('href', '#i-' + name);
  svg.append(use);
  return svg;
}
function button(action, text, glyph, cls = '', id = '') {
  const b = el('button', cls || 'btn', icon(glyph), text);
  b.type = 'button';
  b.dataset.action = action;
  if (id) b.dataset.id = id;
  return b;
}
function link(href, cls, ...c) {
  const a = el('a', cls, ...c);
  a.href = href;
  return a;
}
function note(...children) {
  return div('note', icon('alert'), div('', ...children));
}
function status(text, kind) {
  return span('status ' + kind, text);
}
function toast(message, error = false) {
  const t = qs('#toast');
  t.hidden = false;
  t.className = error ? 'bad' : '';
  t.replaceChildren(icon(error ? 'alert' : 'check'), span('', message));
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    t.hidden = true;
  }, error ? 6500 : 2900);
}
const format = (n) => Number(n).toLocaleString('zh-CN', { maximumFractionDigits: 2 });
function bytes(n) {
  if (typeof n !== 'number' || !Number.isFinite(n) || n < 0) return '—';
  const k = n ? Math.min(4, Math.max(0, Math.floor(Math.log2(n) / 10))) : 0;
  return format(n / (1024 ** k)) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][k];
}
const mem = (n) => bytes(n * 1024 * 1024);
const gib = (n) => bytes(n * (1024 ** 3));
function date(s) {
  const d = new Date(s);
  return !s || d.getUTCFullYear() < 2 || isNaN(d.getTime())
    ? '—'
    : d.toLocaleString('zh-CN', { hour12: false });
}
const os = (v) => ({ darwin: 'macOS', linux: 'Linux' })[v] || v;
const accel = (v) => ({ hvf: 'Apple HVF', kvm: 'KVM', tcg: 'TCG 软件模拟' })[v?.toLowerCase()] || v || '不可用';
const getVM = (id) => state?.instances.find((v) => v.id === id);
const getImage = (id) => state?.images.find((i) => i.id === id);
const getMedia = (id) => state?.media.find((i) => i.id === id);
const graphical = (v) => !!(v?.desktop || v?.iso);
const waitingSSH = (v) => !v.iso && v.status === 'running' && !v.ready;
const encoded = encodeURIComponent;
const hrefVM = (v, tab = '') => '#vm/' + encoded(v.id) + (tab ? '/' + tab : '');
const apiVM = (v) => '/api/instances/' + encoded(v.id);
function route() {
  const [, id, tab] = location.hash.split('/');
  if (location.hash.startsWith('#vm/') && id) return { page: 'vm', id, tab: tab || 'overview' };
  return {
    page: ({
      '#images': 'images',
      '#agents': 'agents',
      '#host': 'host',
      '#volumes': 'volumes',
      '#backups': 'backups',
      '#events': 'events',
    })[location.hash] ||
      'home',
  };
}
function setupLabel(v) {
  switch (v.setup) {
    case 'ready':
      return v.status === 'running' ? '桌面已就绪' : '桌面已安装';
    case 'installing':
      return '正在安装桌面';
    case 'error':
      return '桌面安装失败';
    default:
      return v.status === 'stopped' ? '开机后继续准备桌面' : '等待桌面安装';
  }
}
function setupPanel(v, tab) {
  const box = div('setup-panel');
  box.setAttribute('role', 'status');
  updateSetupPanel(box, v, tab);
  return box;
}
function updateSetupPanel(box, v, tab) {
  if (!box || !v.workstation) return;
  const key = JSON.stringify([v.status, v.setup, v.setupMessage, actionBusy]);
  if (box.dataset.key === key) return;
  box.dataset.key = key;
  const waiting = !['ready', 'error'].includes(v.setup);
  box.className = 'setup-panel setup-' + (waiting ? 'waiting' : v.setup);
  const info = div('setup-info', el('strong', '', setupLabel(v)));
  const actions = div('actions');
  if (v.setupMessage) info.append(sub(v.setupMessage));
  if (waiting) {
    info.append(el(
      'small',
      '',
      v.setup === 'installing'
        ? '安装期间强制关机会中断安装。'
        : '首次安装由宿主机从 Alpine 官方源下载桌面软件。',
    ));
  }
  if (v.status === 'running' && v.setup === 'error') {
    actions.append(enabled(vmButton(v, 'retry-setup', '重试安装', 'refresh', 'btn compact'), !actionBusy));
  }
  if (tab !== 'log' && v.setup !== 'ready') {
    actions.append(link(hrefVM(v, 'log'), 'text-link', '串口日志', icon('right')));
  }
  if (tab === 'log') actions.append(link(hrefVM(v, 'desktop'), 'text-link', '查看桌面', icon('right')));
  box.replaceChildren(icon(waiting ? 'clock' : v.setup === 'ready' ? 'check' : 'alert'), info, actions);
}
function powerButtons(v) {
  const busy = v.workstation && v.setup === 'installing';
  for (const b of main.querySelectorAll('.heading [data-mutate]')) {
    b.disabled = actionBusy || busy || (['start', 'start-online'].includes(b.dataset.action) && !!state.host.problem);
    b.title = busy ? '请等待桌面安装完成。' : '';
  }
}
function vmTone(v) {
  if (v.workstation && v.status === 'running') {
    return v.setup === 'error' ? 'error' : v.setup === 'ready' ? 'running' : 'starting';
  }
  return waitingSSH(v) ? 'starting' : v.status;
}

function vmLabel(v) {
  if (v.workstation && v.status === 'running') return setupLabel(v);
  if (waitingSSH(v)) return '等待 SSH';
  return ({
    running: '运行中',
    starting: '启动中',
    creating: '创建中',
    stopping: '关机中',
    stopped: '已关机',
    restarting: '重启中',
    error: '异常',
    snapshotting: '快照处理中',
    'backing-up': '备份中',
    uploading: '挂载中',
    restoring: '还原中',
    deleting: '删除中',
  })[v.status] || v.status;
}
const vmStatus = (v) => status(vmLabel(v), vmTone(v));
function imageName(v) {
  return getImage(v.imageId)?.name || getMedia(v.imageId)?.name || v.imageId;
}
function command(text) {
  const b = button('copy', '复制', 'copy', 'btn compact');
  return div('command', el('code', '', text), b);
}

async function api(path, body, method = 'GET', timeout = method === 'GET' ? 9000 : 90000) {
  const headers = { 'Accept': 'application/json' };
  if (accessToken && path !== '/api/session') headers.Authorization = 'Bearer ' + accessToken;
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    if (state?.csrf) headers['X-MeadowVM-CSRF'] = state.csrf;
  }
  let response;
  try {
    response = await fetch(path, {
      method,
      headers,
      credentials: 'omit',
      redirect: 'error',
      cache: 'no-store',
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(timeout),
    });
  } catch (error) {
    throw new Error(
      error.name === 'TimeoutError' ? '请求超时，请刷新查看最新状态。' : '无法连接 MeadowVM，请检查本机服务。',
    );
  }
  if (response.status === 401) {
    logout();
    throw new Error('登录已过期。');
  }
  const text = await response.text();
  let json = {};
  if (text) {
    try {
      json = JSON.parse(text);
    } catch {
      throw new Error('服务响应异常（HTTP ' + response.status + '）');
    }
  }
  if (!response.ok) throw new Error(json.error || '请求失败（HTTP ' + response.status + '）');
  return json;
}
function logout() {
  const wasRemote = state?.remote;
  batchUI.reset();
  quickNetwork = 'nat';
  globalThis.Fleet?.clear();
  globalThis.AgentHub?.clear();
  globalThis.MeadowUI?.clear();
  closeDesktop();
  loggedOut = true;
  connected = false;
  state = null;
  accessToken = '';
  writeStorage('sessionStorage', accessKey, null);
  if (dialog.open) dialog.close();
  qs('#recent').hidden = true;
  qs('#recent-list').replaceChildren();
  qs('#nav').inert = true;
  for (const n of qs('#nav').children) {
    n.classList.remove('active');
    n.removeAttribute('aria-current');
  }
  if (smallScreen.matches) setPanel(false);
  qs('#notice').hidden = true;
  qs('#nav-create').disabled = true;
  qs('#connection').textContent = '未登录';
  qs('#connection').className = 'status';
  qs('#nav-count').textContent = '';
  qs('#parent').hidden = true;
  qs('#title').textContent = wasRemote ? '远端控制台' : '本机控制台';
  qs('#host-name').textContent = '本机';
  qs('#host-system').textContent = '未登录';
  main.replaceChildren(
    div(
      'center login',
      icon('lock'),
      title(wasRemote ? '远端会话已结束' : '请从本机打开控制台'),
      wasRemote
        ? sub('请回到原来的本机控制台，在「宿主机」中重新打开远端。')
        : sub('在运行 MeadowVM 的电脑上打开终端，执行下面的命令重新登录。'),
      !wasRemote && command('meadowvm open'),
    ),
  );
}
async function start() {
  if (login !== null) {
    try {
      const result = await api('/api/session', { token: login }, 'POST');
      if (!result.accessToken) throw new Error('没有收到访问凭证');
      accessToken = result.accessToken;
      writeStorage('sessionStorage', accessKey, accessToken);
      if (/^v-[a-f0-9]{12}$/.test(requestedDesktop || '')) {
        history.replaceState(
          null,
          '',
          location.pathname + location.search + '#vm/' + requestedDesktop + '/desktop',
        );
      }
    } catch (e) {
      logout();
      toast(e.message, true);
      return;
    } finally {
      login = null;
    }
  } else accessToken = readStorage('sessionStorage', accessKey) || '';
  authenticating = false;
  await refresh();
}
function refresh(manual = false) {
  if (loggedOut || authenticating) return Promise.resolve();
  if (pollTask) return pollTask;
  if (manual) qs('#refresh').classList.add('syncing');
  pollTask = api('/api/state').then((data) => {
    if (loggedOut) return;
    if (!data.host || !data.csrf) throw new Error('本机服务返回的数据不完整。');
    data.instances = (data.instances || []).slice().sort((a, b) =>
      new Date(b.createdAt) - new Date(a.createdAt)
    );
    data.images = data.images || [];
    data.media = data.media || [];
    data.volumes = data.volumes || [];
    data.backups = data.backups || [];
    state = data;
    connected = true;
    qs('#refresh').title = '上次同步 ' + new Date().toLocaleTimeString('zh-CN');
    render();
    if (manual) {
      syncMac(true);
      globalThis.AgentHub?.refresh();
      if (route().page === 'host') globalThis.Fleet?.reload();
      refreshEvents();
      toast('已同步最新状态');
    }
  }).catch((e) => {
    if (loggedOut) return;
    connected = false;
    remote?.drop?.sync();
    batchUI.sync();
    globalThis.MeadowUI?.sync();
    globalThis.AgentHub?.sync();
    qs('#nav-create').disabled = true;
    qs('#connection').className = 'status error';
    qs('#connection').textContent = '连接中断';
    qs('#notice').hidden = false;
    qs('#notice').replaceChildren(note(e.message, ' 正在自动重连。'));
    if (!state) {
      main.replaceChildren(
        div('center', title('暂时无法连接本机'), button('refresh', '重试', 'refresh', 'btn')),
      );
    }
  }).finally(() => {
    pollTask = null;
    qs('#refresh').classList.remove('syncing');
  });
  return pollTask;
}
function render() {
  if (!state || !connected) return;
  globalThis.MeadowUI?.sync();
  globalThis.AgentHub?.sync();
  syncMac();
  const { host, images, instances, media } = state;
  const r = route(), actual = getVM(r.id);
  batchUI.sync();
  if (pendingCreation && (Date.now() >= pendingCreation.expires || getVM(pendingCreation.vm.id))) {
    pendingCreation = null;
  }
  const vm = actual || (pendingCreation?.vm.id === r.id ? pendingCreation?.vm : null);
  globalThis.Fleet?.sync(r.page);
  const navPage = r.page === 'vm' ? 'home' : r.page;
  qs('#title').textContent = r.page === 'vm' ? (vm?.name || '云主机详情') : ({
    home: '云主机',
    images: '镜像库',
    host: '宿主机',
    volumes: '云盘',
    backups: '备份',
    events: '事件日志',
    agents: 'Agent 接入',
  })[r.page];
  document.title = (state.remote ? '远端 · ' + host.name + ' · ' : '') + qs('#title').textContent + ' · MeadowVM';
  qs('#parent').hidden = r.page !== 'vm';
  qs('#host-name').textContent = host.name || '本机';
  qs('#host-name').title = host.name || '';
  qs('#host-system').textContent = [os(host.os), host.arch].filter(Boolean).join(' · ');
  qs('#nav-count').textContent = instances.length || '';
  qs('#nav-create').disabled = actionBusy || !!host.problem || !(usableImages().length || media.length);
  qs('#connection').textContent = host.problem ? '环境异常' : state.remote ? '远端在线' : '本机在线';
  qs('#connection').className = 'status ' + (host.problem ? 'error' : 'ready');
  qs('#notice').hidden = !host.problem || r.page === 'host';
  qs('#notice').replaceChildren();
  if (!qs('#notice').hidden) {
    qs('#notice').append(note(host.problem, ' ', link('#host', 'text-link', '查看环境')));
  }
  for (const n of qs('#nav').children) {
    const active = n.hash === '#' + navPage;
    n.classList.toggle('active', active);
    if (active) n.setAttribute('aria-current', r.page === 'vm' ? 'location' : 'page');
    else n.removeAttribute('aria-current');
  }
  const nextAside = JSON.stringify([r.id, instances.map((v) => [v.id, v.status, v.name, v.ready, v.setup])]);
  if (nextAside !== asideRendered) {
    asideRendered = nextAside;
    qs('#recent').hidden = !instances.length;
    qs('#recent-list').replaceChildren(
      ...instances.slice(0, 12).map((v) => {
        const a = link(
          hrefVM(v),
          v.id === r.id ? 'active' : '',
          span('dot ' + vmTone(v)),
          span('ellipsis', v.name),
        );
        a.title = v.name + ' · ' + vmLabel(v);
        return a;
      }),
    );
  }
  updateCreateDialog();
  // A remote display owns a live socket, held keys, focus and fullscreen state.
  // Inventory polls must never detach it just because free disk space changed.
  const desktopTab = r.page === 'vm' && r.tab === 'desktop' && graphical(vm);
  if (remote && (!desktopTab || remote.id !== vm?.id || vm?.status !== 'running' ||
      remote.createdAt !== vm.createdAt || remote.peer !== !!state.remote || remote.host !== host.name ||
      remote.csrf !== state.csrf)) {
    closeDesktop();
    viewKey = null;
  }
  if (desktopTab && remote && remote.id === vm.id && vm.status === 'running') {
    remote.drop.sync();
    const current = main.querySelector('.heading .status');
    if (current && current.textContent !== vmLabel(vm)) current.replaceWith(vmStatus(vm));
    updateSetupPanel(qs('.setup-panel'), vm, 'desktop');
    powerButtons(vm);
    return;
  }
  if (r.page === 'agents') {
    viewKey = null;
    if (globalThis.AgentHub) globalThis.AgentHub.mount();
    else main.replaceChildren(div('waiting', '正在加载接入中心…'));
    return;
  }
  const nextKey = JSON.stringify([
    r,
    state.remote,
    host,
    images,
    media,
    instances,
    state.volumes,
    state.backups,
    pendingCreation?.vm.id,
    actionBusy,
  ]);
  if (viewKey === nextKey) return;
  viewKey = nextKey;
  const focus = document.activeElement;
  const inSearch = focus?.id === 'query', start = inSearch ? focus.selectionStart : 0;
  const currentLog = qs('#log');
  const content = r.page === 'home'
    ? home()
    : r.page === 'images'
    ? library()
    : r.page === 'host'
    ? hostInfo()
    : r.page === 'volumes'
    ? volumes()
    : r.page === 'backups'
    ? backups()
    : r.page === 'events'
    ? events()
    : detail(vm, r.tab, currentLog);
  main.replaceChildren(content);
  if (r.page === 'home') {
    batchUI.sync();
    if (!dialog.open && focus?.matches?.('[data-batch-vm],#batch-all,[data-batch-operation]')) {
      const next = [...main.querySelectorAll('[data-batch-vm],#batch-all,[data-batch-operation]')]
        .find(n => n.dataset.batchVm===focus.dataset.batchVm && n.id===focus.id && n.dataset.batchOperation===focus.dataset.batchOperation);
      next?.focus({preventScroll:true});
    }
  }
  if (r.page === 'images' && scrollWindows) {
    scrollWindows = false;
    qs('#os-windows')?.scrollIntoView({ block: 'start' });
  }
  if (desktopTab && vm.status === 'running' && qs('#desktop-screen')) mountDesktop(vm);
  if (inSearch && qs('#query')) {
    const input = qs('#query');
    input.focus({ preventScroll: true });
    input.setSelectionRange(start, start);
  }
  for (const b of main.querySelectorAll('button[data-mutate]')) b.disabled = b.disabled || actionBusy;
  if (vm) powerButtons(vm);
  if (qs('#log') && !currentLog) refreshLog();
  if (r.page === 'events') refreshEvents();
}

function stats() {
  const { host, instances } = state;
  const running = instances.filter((v) => ['running', 'starting', 'stopping', 'restarting'].includes(v.status));
  const allocated = (key) => running.reduce((n, v) => n + v[key], 0);
  const item = (glyph, name, value, detail) =>
    div(
      'stat',
      div('stat-title', icon(glyph), name),
      div('stat-value', el('strong', '', value), span('', detail)),
    );
  const cpu = allocated('cpus'), ram = allocated('memoryMiB');
  return div(
    'stats',
    item(
      'vm',
      '运行中',
      String(instances.filter((v) => v.status === 'running').length),
      ' / ' + instances.length + ' 台',
    ),
    item('chip', '已分配 vCPU', String(cpu), ' / ' + host.cpus + ' 核'),
    item('ram', '已分配内存', ram ? mem(ram) : '0', ' / ' + mem(host.memoryMiB)),
    item('disk', state.remote ? '远端可用空间' : '本机可用空间', gib(host.freeDiskGiB), ''),
  );
}
function enabled(b, ok, reason = '') {
  b.disabled = !ok;
  if (!ok) b.title = reason;
  return b;
}
function mutate(b) {
  b.dataset.mutate = '1';
  return b;
}
// Batch decisions are bound to the IDs the user can see. Selection and
// unconfirmed previews never persist. Only the service owns execution.
const batchUI = (() => {
  const max = 32;
  const labels = new Map([
    ['start', '启动'],
    ['stop', '正常关机'],
    ['restart', '重启'],
  ]);
  const stages = {
    eligible: ['将执行', 'ready'],
    skipped: ['跳过', ''],
    queued: ['排队中', ''],
    running: ['执行中', 'starting'],
    succeeded: ['成功', 'ready'],
    failed: ['失败', 'error'],
  };
  const checked = new Set(),
    folded = new Map(),
    history = new Map(),
    scroll = new Map();
  const marker = 'meadowvm.batch-history';
  let selecting = false,
    looking = false,
    revision = 0,
    currentPreview;
  let loaded = false,
    loading = false,
    timer,
    unavailable = false;
  const online = () => !!state && connected && !loggedOut && !document.hidden;
  const validId = (id) => typeof id === 'string' && /^[a-zA-Z0-9_-]{1,128}$/.test(id);
  const active = () => route().page === 'home';
  const count = (job, status) => job.items.filter((i) => i.status === status).length;
  const selected = () => state.instances.filter((v) => matches(v) && checked.has(v.id));
  function matches(v) {
    const text = [v.name, imageName(v), v.sshPort, v.id].join(' ').toLowerCase();
    return (
      text.includes(term.trim().toLowerCase()) &&
      (!filter ||
        v.status === filter ||
        (filter === 'busy' && !['running', 'stopped', 'error'].includes(v.status)))
    );
  }
  function changeMode(on, ids = []) {
    revision++;
    looking = false;
    selecting = on;
    checked.clear();
    for (const id of ids) checked.add(id);
    viewKey = null;
  }
  function invalidate(reason) {
    if (!currentPreview) return;
    const { node, expire } = currentPreview;
    clearTimeout(expire);
    currentPreview = null;
    if (reason && node.isConnected && dialog.open) {
      dialog.querySelector('[type=submit]').disabled = true;
      formError(reason);
    }
  }
  function empty() {
    if (selecting) changeMode(false);
  }
  function reset() {
    changeMode(false);
    invalidate();
    clearTimeout(timer);
    history.clear();
    scroll.clear();
    folded.clear();
    loaded = false;
    writeStorage('sessionStorage', marker, null);
  }
  function navigate() {
    if (!active()) {
      changeMode(false);
      invalidate();
    }
  }
  function checkBox(text) {
    const box = el('input', 'batch-checkbox');
    box.type = 'checkbox';
    box.setAttribute('aria-label', text);
    return box;
  }
  function selectable(v) {
    const box = checkBox('选择 ' + v.name);
    box.dataset.batchVm = v.id;
    box.addEventListener('change', () => {
      if (box.checked && checked.size < max) checked.add(v.id);
      else checked.delete(v.id);
      revision++;
      updateBar();
    });
    return el(
      'label',
      'row instance batch-choice',
      div(
        'identity',
        box,
        div('row-title', el('strong', 'ellipsis', v.name), span('muted ellipsis', imageName(v))),
      ),
      div(
        'row-spec',
        span('', v.cpus + ' 核 · ' + mem(v.memoryMiB)),
        span('muted', gib(v.diskGiB) + ' 系统盘'),
      ),
      vmStatus(v),
      v.shutdownPending && el('small', 'batch-caution', '关机待处理，请退出多选后检查。'),
      !v.shutdownPending && v.error && el('small', 'batch-caution', v.error),
    );
  }
  function updateBar(container = main) {
    const all = container.querySelector('#batch-all');
    if (!all) return;
    const boxes = [...container.querySelectorAll('[data-batch-vm]')];
    const n = checked.size;
    all.checked = n > 0 && n === boxes.length;
    all.indeterminate = n > 0 && n !== boxes.length;
    all.disabled = !boxes.length || boxes.length > max || looking || actionBusy;
    for (const b of boxes) {
      b.checked = checked.has(b.dataset.batchVm);
      b.disabled = looking || actionBusy || (!b.checked && n >= max);
    }
    container.querySelector('.batch-count').textContent = '已选 ' + n + ' / ' + boxes.length + ' 台';
    container.querySelector('.batch-all-label').textContent =
      boxes.length > max ? '最多选 32 台' : '全选当前结果';
    all.parentElement.title =
      boxes.length > max ? '先筛选到 32 台以内，即可全选。' : '只选择当前显示的云主机';
    for (const b of container.querySelectorAll('[data-batch-operation]')) {
      b.disabled = !n || looking || actionBusy || !connected;
    }
    const clear = container.querySelector('[data-action=batch-clear]');
    clear.hidden = !n;
    clear.disabled = looking || actionBusy;
  }
  function rows(container, matches) {
    const visible = new Set(matches.map((v) => v.id));
    for (const id of checked) {
      if (!visible.has(id)) {
        checked.delete(id);
        revision++;
      }
    }
    const list = div('batch-rows', ...matches.map((v) => (selecting ? selectable(v) : instanceRow(v))));
    if (!matches.length)
      list.append(
        div('center no-match', '没有匹配的云主机', button('reset-filter', '清除筛选', null, 'plain')),
      );
    if (!selecting) {
      container.replaceChildren(list);
      return;
    }
    const all = checkBox('全选当前结果');
    all.id = 'batch-all';
    all.addEventListener('change', () => {
      checked.clear();
      if (all.checked && matches.length <= max) for (const v of matches) checked.add(v.id);
      revision++;
      updateBar(container);
    });
    const controls = div('actions batch-actions');
    for (const [action, label] of labels) {
      const btn = button(
        'batch-' + action,
        label,
        { start: 'play', stop: 'stop', restart: 'refresh' }[action],
        'btn compact',
      );
      btn.dataset.batchOperation = action;
      btn.onclick = () => preview(action);
      controls.append(btn);
    }
    const clear = button('batch-clear', '清空', null, 'text-link');
    clear.onclick = () => {
      checked.clear();
      revision++;
      updateBar(container);
    };
    const bar = div(
      'batch-bar',
      div('batch-pick', el('label', '', all, span('batch-all-label')), span('batch-count'), clear),
      controls,
    );
    bar.setAttribute('role', 'group');
    bar.setAttribute('aria-label', '批量操作');
    container.replaceChildren(bar, list);
    updateBar(container);
  }
  function toggle() {
    const b = button(
      'batch-mode',
      selecting ? '退出多选' : '批量操作',
      selecting ? 'close' : 'check',
      'btn batch-mode',
    );
    b.setAttribute('aria-pressed', String(selecting));
    b.onclick = () => {
      changeMode(!selecting);
      render();
      qs('[data-action=batch-mode]')?.focus({ preventScroll: true });
    };
    return b;
  }
  function valid(job, preview = false) {
    if (
      !validId(job?.id) ||
      !labels.has(job.action) ||
      !Array.isArray(job.items) ||
      !job.items.length ||
      job.items.length > max
    )
      return false;
    const allowed = preview
      ? ['eligible', 'skipped']
      : ['queued', 'running', 'succeeded', 'failed', 'skipped'];
    const names = new Set();
    for (const item of job.items) {
      if (
        !validId(item?.id) ||
        names.has(item.id) ||
        typeof item.name !== 'string' ||
        !allowed.includes(item.status)
      )
        return false;
      names.add(item.id);
    }
    return preview ? Number.isFinite(Date.parse(job.expiresAt)) : typeof job.done === 'boolean';
  }
  function itemRows(job) {
    const list = div('batch-items');
    list.tabIndex = 0;
    list.setAttribute('aria-label', '逐台处理说明');
    if (!job.items.some((i) => i.status === 'eligible')) {
      list.addEventListener('scroll', () => {
        if (list.isConnected) scroll.set(job.id, list.scrollTop);
      });
    }
    for (const item of job.items) {
      const [label, tone] = stages[item.status];
      const row = div(
        'batch-item',
        div('batch-vm', el('strong', '', item.name), item.message && el('small', '', String(item.message))),
        status(label, tone),
      );
      row.dataset.batchItem = item.id;
      row.dataset.stage = item.status;
      list.append(row);
    }
    return list;
  }
  // Fingerprint only fields that affect the decision; changing disk usage
  // and SSH readiness should not invalidate an otherwise identical preview.
  function selectionKey() {
    return JSON.stringify(
      selected().map((v) => [
        v.id,
        v.name,
        v.status,
        v.setup,
        v.shutdownPending,
        v.setupStopAvailable,
        v.mediaAttached,
        v.error,
      ]),
    );
  }
  function validatePreview() {
    if (!currentPreview || actionBusy) return;
    if (!connected || !active() || !selecting || selectionKey() !== currentPreview.key)
      invalidate('所选主机或连接状态已变化，请重新预览。');
  }
  async function preview(action) {
    if (!online() || !active() || !selecting || actionBusy || looking || dialog.open || !labels.has(action))
      return;
    const targets = selected();
    if (!targets.length || targets.length > max) return;
    const ids = targets.map((v) => v.id),
      key = selectionKey(),
      stamp = revision;
    looking = true;
    updateBar();
    try {
      const plan = await api('/api/batches/preview', { action, ids }, 'POST');
      if (
        !online() ||
        !active() ||
        dialog.open ||
        !selecting ||
        stamp !== revision ||
        key !== selectionKey()
      ) {
        if (!loggedOut) toast('选择或主机状态已变化，请重新预览。', true);
        return;
      }
      if (
        !valid(plan, true) ||
        plan.action !== action ||
        plan.items.length !== targets.length ||
        !plan.items.every((i) => targets.some((v) => v.id === i.id && v.name === i.name))
      ) {
        toast('预览与所选主机不一致，已停止。', true);
        return;
      }
      const protectedItem = plan.items.find((item) => {
        const v = getVM(item.id);
        return (
          item.status === 'eligible' &&
          (v.shutdownPending ||
            v.setupStopAvailable ||
            v.mediaAttached ||
            v.error ||
            ['installing','waiting','error'].includes(v.setup) ||
            v.status === 'error' ||
            v.status !== (action === 'start' ? 'stopped' : 'running'))
        );
      });
      if (protectedItem) {
        toast('主机需要单独处理，请刷新后再试。', true);
        return;
      }
      const n = count(plan, 'eligible'),
        skipped = plan.items.length - n;
      const text = labels.get(action);
      const node = div(
        'batch-preview',
        div(
          'batch-summary',
          el('strong', '', '将' + text + ' ' + n + ' 台'),
          span('muted', '跳过 ' + skipped + ' 台'),
        ),
        itemRows(plan),
        n > 0 &&
          action !== 'start' &&
          sub('请先保存工作。只请求正常关机，不强制断电，也不会退出 Windows 安装程序。'),
        !n && sub('本次没有符合条件的主机。可返回列表调整选择。'),
      );
      node.dataset.batchPreview = plan.id;
      const save = () => {
        if (actionBusy || currentPreview?.node !== node || !dialog.open || !node.isConnected) return;
        validatePreview();
        if (!currentPreview || !n) return;
        if (!online() || Date.parse(plan.expiresAt) <= Date.now()) {
          invalidate('预览已失效，请重新选择操作。');
          return;
        }
        invalidate();
        submit(plan);
      };
      showForm('批量' + text, node, n ? '确认' + text + ' ' + n + ' 台' : '没有可执行项', save);
      const submitter = dialog.querySelector('[type=submit]');
      const rows = node.querySelector('.batch-items');
      if (rows.scrollHeight > rows.clientHeight + 1) {
        node
          .querySelector('.batch-summary')
          .append(el('small', '', '共 ' + plan.items.length + ' 台，可滚动查看'));
      }
      submitter.disabled = !n;
      const expire = setTimeout(
        () => {
          if (currentPreview?.node === node) invalidate('预览已过期，请重新选择操作。');
        },
        Math.max(0, Date.parse(plan.expiresAt) - Date.now()),
      );
      currentPreview = { node, expire, key };
      if (!n) dialog.querySelector('.modal-foot [data-action=cancel]').focus();
    } catch (e) {
      if (!loggedOut) toast(e.message, true);
    } finally {
      looking = false;
      updateBar();
    }
  }
  async function submit(plan) {
    actionBusy = true;
    for (const b of dialog.querySelectorAll('button')) b.disabled = true;
    dialog.querySelector('[type=submit]').textContent = '正在提交…';
    writeStorage('sessionStorage', marker, '1');
    try {
      const result = await api('/api/batches/confirm', { id: plan.id }, 'POST');
      if (loggedOut) return;
      if (
        !valid(result) ||
        result.id !== plan.id ||
        result.action !== plan.action ||
        result.items.length !== plan.items.length ||
        result.items.some((i) => !plan.items.some((p) => p.id === i.id))
      )
        throw new Error('未能核对批量操作回执。');
      remember(result, true);
      changeMode(false);
      toast(result.done ? '批量操作已结束，可逐台查看结果。' : '批量操作已提交，可逐台查看进度。');
    } catch (e) {
      if (!loggedOut) {
        loaded = false;
        toast(e.message + ' 请核对批量记录，不会自动重发。', true);
      }
    } finally {
      actionBusy = false;
      if (!loggedOut) {
        dialog.close();
        render();
        sync();
        refresh();
      }
    }
  }
  function remember(job, open = false) {
    const prev = history.get(job.id);
    if (prev?.done && !job.done) return;
    history.set(job.id, job);
    if (!folded.has(job.id)) folded.set(job.id, job.done && !open);
  }
  function retry(job) {
    if (!active() || !online() || actionBusy || !job.done) return;
    const ids = job.items
      .filter((i) => i.status === 'failed' && getVM(i.id)?.name === i.name)
      .map((i) => i.id);
    if (!ids.length) {
      toast('失败的主机已不在列表中。', true);
      return;
    }
    term = filter = '';
    changeMode(true, ids);
    folded.set(job.id, true);
    render();
    qs('.batch-bar')?.scrollIntoView({ block: 'nearest' });
    toast('已重新选中 ' + ids.length + ' 台失败主机，选择操作后会重新预览。');
  }
  function card(job) {
    const done = count(job, 'succeeded'),
      failed = count(job, 'failed'),
      skipped = count(job, 'skipped');
    const detail = el('details', 'batch-card');
    detail.dataset.batchId = job.id;
    detail.open = !folded.get(job.id);
    detail.ontoggle = () => {
      if (detail.isConnected) folded.set(job.id, !detail.open);
    };
    const summary = el(
      'summary',
      'batch-head',
      icon('right'),
      el('strong', '', '批量' + labels.get(job.action)),
      status(job.done ? '已结束' : '进行中', job.done ? (failed ? 'error' : 'ready') : 'starting'),
      span('batch-tally', '成功 ' + done + ' · 失败 ' + failed + ' · 跳过 ' + skipped),
    );
    const meter = div('batch-meter');
    meter.setAttribute('role', 'progressbar');
    meter.setAttribute('aria-label', '已处理的主机数量');
    meter.setAttribute('aria-valuenow', String(done + failed + skipped));
    meter.setAttribute('aria-valuemin', '0');
    meter.setAttribute('aria-valuemax', String(job.items.length));
    for (const item of job.items) {
      const part = span('batch-segment batch-' + item.status);
      part.title = item.name + ' · ' + stages[item.status][0];
      meter.append(part);
    }
    detail.append(summary, meter, itemRows(job));
    if (job.done && failed) {
      const b = button('batch-retry', '重选失败主机', 'refresh', 'btn compact');
      b.dataset.batchRetry = job.id;
      b.disabled = actionBusy || !connected;
      b.onclick = () => retry(job);
      detail.append(b);
    }
    return detail;
  }
  function paint() {
    const box = qs('#batch-report');
    if (!box) return;
    const ordered = [...history.values()].reverse();
    const jobs = ordered.filter((j, i) => !j.done || i < 3);
    const key = JSON.stringify([jobs, unavailable, actionBusy, connected]);
    if (box.batchKey === key) return;
    box.batchKey = key;
    box.hidden = !jobs.length && !unavailable;
    box.replaceChildren();
    if (unavailable) box.append(note('暂时无法读取批量进度，正在重试。'));
    for (const job of jobs) {
      const row = card(job);
      box.append(row);
      if (scroll.has(job.id) && row.open) row.querySelector('.batch-items').scrollTop = scroll.get(job.id);
    }
  }
  function report() {
    const node = div('batch-report');
    node.id = 'batch-report';
    node.hidden = true;
    return node;
  }
  async function load() {
    if (!online() || loading) return;
    const running = [...history.values()].filter((j) => !j.done);
    if (loaded && !running.length) return;
    loading = true;
    clearTimeout(timer);
    timer = null;
    try {
      if (!loaded) {
        const result = await api('/api/batches');
        if (loggedOut) return;
        for (const j of [...(result.batches || [])].reverse())
          if (valid(j) && !history.has(j.id)) remember(j);
        loaded = true;
      } else {
        for (const task of running) {
          const job = await api('/api/batches/' + encoded(task.id));
          if (loggedOut) return;
          if (!valid(job) || job.id !== task.id || job.action !== task.action)
            throw new Error('批量回执无效');
          const wasRunning = !history.get(task.id)?.done;
          remember(job);
          if (job.done && wasRunning) {
            toast(
              '批量' +
                labels.get(job.action) +
                '已结束，成功 ' +
                count(job, 'succeeded') +
                ' 台，失败 ' +
                count(job, 'failed') +
                ' 台。',
              !!count(job, 'failed'),
            );
            refresh();
          }
        }
      }
      unavailable = false;
    } catch {
      if (!loggedOut) unavailable = true;
    } finally {
      loading = false;
      paint();
      if (online() && (unavailable || [...history.values()].some((j) => !j.done)))
        timer = setTimeout(load, unavailable ? 5000 : 1600);
    }
  }
  function sync() {
    paint();
    validatePreview();
    updateBar();
    if (!online()) return;
    if (
      !loaded &&
      active() &&
      (selecting || state.instances.length >= 2 || readStorage('sessionStorage', marker))
    )
      load();
    else if (!timer && [...history.values()].some((j) => !j.done)) load();
  }
  function wake() {
    clearTimeout(timer);
    timer = null;
    sync();
  }
  dialog.addEventListener('close', () => {
    if (!dialog.open) invalidate();
  });
  document.addEventListener('visibilitychange', wake);
  return {
    matches,
    rows,
    toggle,
    report,
    navigate,
    sync,
    reset,
    wake,
    empty,
    escape() {
      if (selecting && active() && !dialog.open) {
        changeMode(false);
        render();
        return true;
      }
      return false;
    },
  };
})();

function home() {
  const { host, instances } = state;
  const images = usableImages();
  if (!instances.length) {
    batchUI.empty();
    const alpine = usableImage(workstationImage);
    const server = images[0];
    const createDesktop = enabled(
      button('quick-desktop', '创建 Linux 桌面', 'auto', 'btn primary'),
      !actionBusy,
    );
    const createServer = enabled(
      button('quick-create', '命令行服务器', 'terminal', alpine ? 'btn' : 'btn primary'),
      !actionBusy,
    );
    const linkISO = link('#images', 'btn', icon('cd'), 'Windows / ISO');
    linkISO.addEventListener('click', () => {
      scrollWindows = true;
    });
    const native = button('open-mac', 'macOS 实验环境', 'auto', 'text-link custom-create');
    native.id = 'home-mac';
    native.hidden = !!state.remote || !macState?.available || !!macFailure;
    const hero = div(
      'center hero',
      qs('#art').content.cloneNode(true),
      title('创建第一台云主机'),
      alpine ? sub('推荐轻量 Linux 桌面，打开浏览器就能用。') : server
        ? sub(
          server.name + ' · 1 核 · ' + mem(Math.max(1024, server.minMemoryMiB || 0)) + ' 内存 · ' +
            Math.max(8, server.minDiskGiB || 2) + ' GiB 系统盘',
        )
        : sub('导入本机 ISO 文件即可安装系统。'),
      !host.problem && server && networkChoice(true),
      host.problem
        ? div('actions', link('#host', 'btn primary', '检查运行环境', icon('arrow')))
        : div('actions quick-actions', alpine && createDesktop, server && createServer, linkISO),
      alpine
        ? el(
          'small',
          'hero-help',
          alpine.name + ' · 2 核 · ' + mem(Math.max(1536, alpine.minMemoryMiB || 0)) + ' 内存 · ' +
            gib(Math.max(8, alpine.minDiskGiB || 0)) + ' 系统盘',
        )
        : server && el('small', 'hero-help', '默认创建命令行服务器。图形系统可用 ISO 安装。'),
      alpine && el('small', 'hero-install', '首次安装由宿主机从 Alpine 官方源下载桌面软件。'),
      div(
        'actions quick-links',
        (server || installers().length > 0) && !host.problem &&
          enabled(button('create', '自定义配置', 'adjust', 'text-link custom-create'), !actionBusy),
        native,
      ),
    );
    return div('page empty-page', batchUI.report(),hero, stats());
  }
  const search = el('input');
  search.type = 'search';
  search.placeholder = '搜索云主机';
  search.id = 'query';
  search.setAttribute('aria-label', '按主机名称、系统或端口搜索');
  search.title = '按 / 搜索云主机';
  search.value = term;
  const select = el('select');
  select.id = 'filter';
  select.setAttribute('aria-label', '按状态筛选');
  for (
    const [key, label] of Object.entries({
      '': '全部状态',
      running: '运行中',
      stopped: '已关机',
      busy: '处理中',
      error: '异常',
    })
  ) {
    select.add(new Option(label, key));
  }
  select.value = filter;
  const list = div('list');
  const update = () => {
    term = search.value;
    filter = select.value;
    batchUI.rows(list, instances.filter(batchUI.matches));
  };
  search.addEventListener('input', update);
  select.addEventListener('change', update);
  update();
  return div(
    'page batch-home',
    stats(),
    batchUI.report(),
    div(
      'list-tools',
      div('search', icon('find'), search),
      select,
      batchUI.toggle(),
      macState?.available && !macFailure && button('open-mac', 'macOS', 'auto', 'btn compact'),
      enabled(
        button('create', '新建云主机', 'plus', 'btn primary'),
        !host.problem && (images.length || installers().length) && !actionBusy,
      ),
    ),
    list,
  );
}
function vmButton(v, action, label, glyph, cls = 'btn') {
  return mutate(button(action, label, glyph, cls, v.id));
}
function shutdownHelp(v, inDesktop = false) {
  const actions = div('actions');
  if (graphical(v) && !inDesktop) actions.append(link(hrefVM(v, 'desktop'), 'btn compact', icon('auto'), '查看桌面'));
  if (v.setupStopAvailable) actions.append(vmButton(v, 'stop-setup', '退出安装并关机', 'stop', 'btn compact'));
  else actions.append(vmButton(v, 'stop', '重试关机', 'stop', 'btn compact'));
  actions.append(vmButton(v, 'force-stop', '强制关机…', 'stop', 'btn compact danger'));
  const guide = v.windows && v.mediaAttached
    ? '安装程序可能忽略电源按钮。请先检查桌面，正在安装或更新时请继续等待。'
    : v.windows ? '请在 Windows 开始菜单中关机。若正在更新，请等待更新完成。'
    : '请检查系统是否正在保存工作或等待确认。';
  return div('shutdown-help',
    div('row-title', el('strong', '', v.error), sub(guide)), actions);
}
function instanceRow(v) {
  const img = getImage(v.imageId);
  const row = div(
    'row instance',
    link(
      hrefVM(v),
      'identity',
      div('glyph', icon(graphical(v) ? 'auto' : 'box')),
      div(
        'row-title',
        el('strong', 'ellipsis', v.name),
        span('muted ellipsis', (v.workstation ? '轻量桌面 · ' : '') + imageName(v)),
      ),
    ),
    div('row-spec', span('', v.cpus + ' 核 · ' + mem(v.memoryMiB)), span('muted', gib(v.diskGiB) + ' 系统盘')),
    vmStatus(v),
  );
  let primary;
  if (v.status === 'stopped' || v.status === 'error') {
    primary = enabled(vmButton(v, 'start', '启动', 'play', 'btn compact'), !state.host.problem);
  } else if (graphical(v)) {
    primary = link(hrefVM(v, 'desktop'), 'btn compact', icon('auto'), '桌面');
  } else if (v.ready && v.status === 'running') {
    primary = link(hrefVM(v, 'ssh'), 'btn compact', icon('terminal'), '连接');
  } else primary = link(hrefVM(v, 'log'), 'btn compact', icon('terminal'), '日志');
  const open = link(hrefVM(v), 'icon-button row-more', icon('right'));
  open.setAttribute('aria-label', '查看 ' + v.name + ' 详情');
  open.title = '查看详情';
  row.append(div('actions row-actions', primary, open));
  if (v.status === 'creating' && imageInFlight(img)) row.append(imageProgress(img));
  if (v.error) row.append(v.shutdownPending && v.status === 'running' ? shutdownHelp(v) : div('inline-error', v.error));
  if (v.workstation && v.setup === 'error') {
    row.append(div('inline-error', v.setupMessage || '桌面安装中断，可到桌面页重试。'));
  }
  return row;
}
function imageProgress(i) {
  const bar = el('progress');
  const n = Number(i.downloaded) || 0, max = Number(i.size) || 0;
  const verifying = i.status === 'verifying' || (max > 0 && n >= max);
  if (max > 0 && !verifying) {
    bar.max = max;
    bar.value = Math.min(max, n);
  }
  bar.setAttribute('aria-label', '镜像处理进度');
  const percent = max ? ' / ' + bytes(max) + ' · ' + Math.min(100, Math.floor(100 * n / max)) + '%' : '';
  return div(
    'progress',
    span(
      'muted',
      verifying
        ? '正在验证 SHA-256…'
        : (i.status === 'importing' ? '正在导入 · ' : '下载中 · ') + bytes(n) + percent,
    ),
    bar,
  );
}
const imageInFlight = (i) => ['downloading', 'verifying', 'importing'].includes(i?.status);
const usableImages = () => state.images.filter((i) => !i.deprecated);
const usableImage = (id) => usableImages().find((i) => i.id === id);
const supportLabel = (i) => ({ tested: '已测试', preview: '预览', legacy: '历史版本' })[i.support] || '未标注';
function imageStatus(i) {
  return status(
    ({
      missing: '未下载',
      ready: '已就绪',
      error: '处理失败',
      downloading: '下载中',
      verifying: '校验中',
      importing: '导入中',
    })[i.status] || i.status,
    i.status,
  );
}
function official(source, label) {
  if (typeof source !== 'string' || !/^https:\/\//i.test(source)) return null;
  try {
    const u = new URL(source);
    if (u.protocol !== 'https:' || u.username || u.password) return null;
    const a = link(u.href, 'text-link', label, icon('arrow'));
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    return a;
  } catch {
    return null;
  }
}
const expandedImages = new Set();
let scrollWindows = false;
let imageTerm = '', imageFamily = '';
function imageRow(i) {
  const busy = imageInFlight(i);
  const cache = i.cached === true || Number(i.cachedBytes) > 0 || i.status === 'ready';
  const used = Number(i.references) > 0;
  const actions = div('actions');
  if (!i.deprecated) {
    if (!cache && (i.status === 'missing' || i.status === 'error')) {
      actions.append(
        mutate(
          button('download', i.status === 'error' ? '重新下载' : '下载镜像', 'download', 'btn compact', i.id),
        ),
      );
    }
    if (i.status !== 'error') {
      actions.append(
        enabled(
          button('create', '创建主机', 'plus', 'btn compact', i.id),
          !state.host.problem && !actionBusy && !busy,
        ),
      );
    }
  }
  const tags = div(
    'image-tags',
    el('strong', '', i.name),
    span('support ' + (i.support === 'tested' ? 'tested' : ''), supportLabel(i)),
    i.deprecated ? span('support retired', '已停用') : null,
  );
  const references = i.references == null ? '引用未知' : used ? i.references + ' 台引用' : '未引用';
  const storage = i.cachedBytes == null ? '' : ('占用 ' + bytes(i.cachedBytes));
  const detail = el('details', 'image-editor', el('summary', '', '版本与维护'));
  detail.open = expandedImages.has(i.id);
  detail.addEventListener('toggle', () => {
    if (detail.isConnected) {
      if (detail.open) expandedImages.add(i.id);
      else expandedImages.delete(i.id);
    }
  });
  const picker = el('input');
  picker.type = 'file';
  picker.accept = '.qcow2,.img';
  picker.hidden = true;
  const load = button('local-image', '导入本地文件', 'disk', 'btn compact', i.id);
  load.addEventListener('click', () => picker.click());
  picker.addEventListener('change', () => {
    selectMedia(picker.files[0], null, i);
    picker.value = '';
  });
  const inspect = enabled(
    mutate(button('verify-image', '重新校验', 'shield', 'btn compact', i.id)),
    !busy && cache && !actionBusy,
  );
  const remove = enabled(
    mutate(button('delete-image', '移除缓存', 'trash', 'btn compact danger', i.id)),
    !busy && cache && !actionBusy && i.references === 0,
    used ? '仍有关联云主机，请先解除引用。' : '只允许移除未引用的缓存。',
  );
  const panel = div(
    'image-properties',
    pairs(
      ['版本标识', i.id],
      ['发布日期', i.published],
      ['最低内存', i.minMemoryMiB ? mem(i.minMemoryMiB) : '—'],
      ['最小系统盘', i.minDiskGiB ? gib(i.minDiskGiB) : '—'],
      ['登录用户', i.user],
      ['上次校验', date(i.verifiedAt)],
    ),
    div(
      'line',
      div(
        'actions',
        !i.deprecated && !cache && enabled(load, !busy && !actionBusy),
        picker,
        cache && inspect,
        cache && remove,
      ),
      official(i.source, '官方来源'),
    ),
  );
  if (i.deprecated) panel.append(sub('此版本已停用，仅供已有实例维护。'));
  else if (!cache) {
    panel.append(sub('只接受指定版本的本地 QCOW2 文件，文件长度和 SHA-256 必须与目录记录完全一致。'));
  }
  if (used) panel.append(sub('缓存仍被引用，请保留该文件。'));
  detail.append(panel);
  return div(
    'catalog-row',
    div(
      'catalog-head',
      div(
        'identity',
        div('glyph', icon('image')),
        div(
          'row-title',
          tags,
          span('muted', [i.arch, i.size ? bytes(i.size) : '', references, storage].filter(Boolean).join(' · ')),
        ),
      ),
      imageStatus(i),
      actions,
    ),
    busy && imageProgress(i),
    i.error && div('inline-error', i.error),
    i.error && cache && sub(used
      ? '请保留原文件，核对可信备份。有引用时不会自动覆盖。'
      : '请在「版本与维护」中重新校验。若文件已损坏，可先移除缓存，再下载或导入。'),
    detail,
  );
}
function removeImage(id) {
  const item = getImage(id);
  if (!item || item.references !== 0 || imageInFlight(item)) return;
  showForm(
    '移除「' + item.name + '」缓存？',
    sub('将删除本机缓存的系统镜像，不会删除原始下载来源或现有云主机。'),
    '移除缓存',
    () => send('/api/images/' + encoded(id), {}, '镜像缓存已移除', 'DELETE'),
    { danger: true },
  );
}
function linuxSection() {
  const search = el('input');
  search.type = 'search';
  search.placeholder = '搜索系统或版本';
  search.value = imageTerm;
  search.id = 'query';
  search.setAttribute('aria-label', search.placeholder);
  const filter = el('select');
  filter.setAttribute('aria-label', '发行版');
  filter.add(new Option('全部发行版', ''));
  const families = [...new Set(state.images.map((i) => i.family).filter(Boolean))];
  for (const family of families) filter.add(new Option(family, family));
  if (families.includes(imageFamily)) filter.value = imageFamily;
  const head = div(
    'line',
    el('h3', '', 'Linux 云镜像'),
    div('catalog-filters', div('search', icon('find'), search), filter),
  );
  const list = div('catalog-list');
  function update() {
    imageTerm = search.value;
    imageFamily = filter.value;
    const rows = state.images.filter((i) =>
      (!imageFamily || i.family === imageFamily) &&
      [i.family, i.id, i.name, i.arch, i.published, supportLabel(i)].join(' ').toLowerCase().includes(
        imageTerm.trim().toLowerCase(),
      )
    );
    if (!rows.length) {
      const reset = button('reset-images', '清除筛选', null, 'text-link');
      reset.addEventListener('click', () => {
        search.value = '';
        filter.value = '';
        update();
        search.focus();
      });
      list.replaceChildren(
        div(
          'center no-match',
          imageTerm || imageFamily ? '没有匹配的版本。' : '没有适用于 ' + state.host.arch + ' 的云镜像。',
          (imageTerm || imageFamily) && reset,
        ),
      );
    } else list.replaceChildren(...rows.map(imageRow));
  }
  search.addEventListener('input', update);
  filter.addEventListener('change', update);
  update();
  const section = el(
    'section',
    'platform-section',
    head,
    sub('首次创建时自动下载和校验。已停用的版本不能创建新主机。'),
    list,
  );
  section.id = 'os-linux';
  return section;
}
let macState = null, macLoading = false, macTimestamp = 0, macTimer = 0, macFailure = '';
function syncMac(force = false) {
  if (!state || state.remote || !connected || loggedOut || macLoading) return;
  const r = route();
  if (
    r.page !== 'images' && !(r.page === 'home' && state.host.os === 'darwin' && state.host.arch === 'arm64')
  ) return;
  if (!force && Date.now() - macTimestamp < 30000) return;
  macLoading = true;
  macTimestamp = Date.now();
  api('/api/macos').then((value) => {
    macState = value;
    macFailure = '';
  }).catch(() => {
    macFailure = '无法读取 macOS 原生面板状态。';
  }).finally(() => {
    macLoading = false;
    if (loggedOut) return;
    refreshMacElements();
    clearTimeout(macTimer);
    if (macState?.installing && !macFailure) macTimer = setTimeout(() => syncMac(true), 8000);
  });
}
function macSection() {
  const section = el('section', 'platform-section');
  section.id = 'os-macos';
  if (state.remote) {
    section.append(el('h3', '', 'macOS 实验环境'), sub('请在远端 Mac 上直接打开原生面板。'));
    return section;
  }
  const available = macState?.available && !macFailure;
  const description = macFailure ||
    (available
      ? macState.installing
        ? (macState.phase === 'download' ? '正在下载恢复映像' : '正在安装系统')
        : macState.running
        ? '正在运行'
        : macState.installed
        ? '已安装'
        : '可在本机安装'
      : macState?.reason || (!macState ? '正在检查本机…' : '需要 Apple 芯片 Mac 和 MeadowVM 原生组件。'));
  const action = available
    ? enabled(mutate(button('open-mac', '打开原生面板', 'auto', 'btn compact')), !actionBusy)
    : button('check-mac', '重新检查', 'refresh', 'btn compact');
  section.append(div('line', el('h3', '', 'macOS 实验环境'), action), sub(description));
  if (macState?.installing && typeof macState.progress === 'number') {
    const bar = el('progress');
    bar.setAttribute('aria-label', macState.phase === 'download' ? 'macOS 下载进度' : 'macOS 安装进度');
    bar.max = 1;
    bar.value = Math.max(0, macState.progress > 1 ? macState.progress / 100 : macState.progress);
    section.append(bar, el('small', '', Math.floor(bar.value * 100) + '%'));
  }
  if (macState?.version || macState?.model) {
    section.append(sub([macState.version, macState.model].filter(Boolean).join(' · ')));
  }
  if (macState?.error) section.append(div('inline-error', macState.error));
  if (available) {
    section.append(
      el('small', '', '独立于云主机列表。请在原生面板中选择 Apple 恢复 IPSW 或请求官方映像，确认后才会安装。'),
    );
  }
  return section;
}
function refreshMacElements() {
  if (qs('#os-macos')) qs('#os-macos').replaceWith(macSection());
  const home = qs('#home-mac');
  if (home) home.hidden = !!state.remote || !macState?.available || !!macFailure;
  const badge = qs('#mac-availability');
  if (badge) badge.textContent = macState?.available && !macFailure ? '原生面板' : 'Apple 芯片 Mac';
}
function openMac() {
  if (state?.remote) return;
  if (!macState?.available || macFailure) {
    toast('请先在镜像库检查 macOS 组件。', true);
    return;
  }
  send('/api/macos/open', {}, '已请求打开本机原生面板。', 'POST', () => syncMac(true));
}
function library() {
  function platform(target, name, detail, glyph) {
    const b = button('platform', null, glyph, 'platform');
    const desc = span('muted', detail);
    if (target === 'macos') desc.id = 'mac-availability';
    b.append(div('row-title', el('strong', '', name), desc));
    b.addEventListener('click', () => {
      const section = qs('#os-' + target);
      section?.scrollIntoView({ block: 'start' });
      if (target === 'linux') qs('#query')?.focus({ preventScroll: true });
    });
    return b;
  }
  const media = mediaLibrary();
  media.id = 'os-windows';
  return div(
    'page catalog',
    title('系统与镜像'),
    div(
      'platforms',
      platform('linux', 'Linux', state.images.length + ' 个版本', 'terminal'),
      platform('windows', 'Windows / ISO', installers().length + ' 张安装盘', 'cd'),
      platform('macos', 'macOS', macState?.available && !macFailure ? '原生面板' : 'Apple 芯片 Mac', 'auto'),
    ),
    linuxSection(),
    media,
    macSection(),
  );
}
function pairs(...list) {
  return el('dl', 'pairs', ...list.map(([k, v]) => div('pair', el('dt', '', k), el('dd', '', v || '—'))));
}
function group(name, content) {
  return el('section', 'group', el('h3', '', name), content);
}
const netkvmID = 'iso-59aeb6a680cb7ffc';
const installers = () => state.media.filter((m) => m.id !== netkvmID);
const hasNetKVM = () => state.host.arch === 'arm64' && !!getMedia(netkvmID) && !getMedia(netkvmID).windows;
function driverCard() {
  if (state.host.arch !== 'arm64') return null;
  const ready = hasNetKVM();
  const info = div('secure-description', el('strong', '', 'Windows 11 ARM64 网卡'),
    sub(ready ? 'VirtIO 驱动盘已就绪。新建 Windows 时可随安装盘一起挂载。'
      : '若安装时找不到网络，可先准备一张只读 NetKVM 驱动盘。'),
    el('small', '', ready
      ? '在 Windows 联网页选择「安装驱动程序」，浏览 NETKVMARM64 光盘。联网需要网卡驱动和 NAT 网络。'
      : '只从 Fedora 下载并校验约 500 KB 的驱动文件。不会更改现有主机或开启网络。'));
  return div('secure-card', icon('cd'), info, !ready &&
    enabled(mutate(button('prepare-driver', '准备网卡驱动', 'download', 'btn compact')), !actionBusy));
}
function windowsMode() {
  const h = state.host;
  return h.os === 'darwin' && h.arch === 'arm64' && h.windowsAccelerator === 'tcg'
    ? '兼容模式 · 软件模拟，安装首屏可能需要 2 分钟以上，不适合游戏性能评估。'
    : '';
}
function windowsBlock() {
  const h = state.host;
  return h.windowsProblem || (h.secureBootPreparing ? '正在下载并校验安全启动固件。' : '') ||
    h.secureBootProblem || h.secureBootError || '';
}
function secureBootCard() {
  const h = state.host;
  if (h.secureBootProblem == null && !h.secureBootError && !h.secureBootPreparing) return null;
  const pending = !!h.secureBootPreparing;
  const blocked = pending || !!h.secureBootProblem || !!h.secureBootError;
  const summary = pending ? '正在下载并校验固件…' : blocked ? '需要准备安全启动固件' : '安全启动固件已就绪';
  const action = blocked &&
    enabled(
      mutate(
        button(
          'secure-boot',
          pending ? '准备中…' : h.secureBootError ? '重试准备' : '准备安全启动',
          'download',
          'btn compact',
        ),
      ),
      !pending && !actionBusy,
    );
  const info = div('secure-description', el('strong', '', 'Windows 安全启动'), sub(summary));
  if (blocked && !pending) {
    if (h.secureBootProblem) info.append(sub(h.secureBootProblem));
    if (h.secureBootError && h.secureBootError !== h.secureBootProblem) {
      info.append(el('p', 'secure-error', h.secureBootError));
    }
  }
  if (pending) info.append(el('progress'));
  info.append(
    el(
      'small',
      '',
      blocked
        ? '从官方来源下载并校验固件，仅用于新建 Windows 主机。现有主机不会更改。'
        : '仅用于新建 Windows 主机。实际兼容性取决于系统和应用。',
    ),
  );
  return div('secure-card', icon('shield'), info, action);
}

function hostInfo() {
  const h = state.host;
  return div(
    'page',
    div(
      'identity head',
      div('glyph', icon('server')),
      div('row-title', title(h.name || '宿主机'), span('muted', (state.remote ? '当前远端' : '本机') + ' · MeadowVM ' + (h.version || ''))),
    ),
    h.problem ? note(h.problem) : null,
    h.windowsProblem ? note('Windows 依赖未就绪。' + h.windowsProblem) : null,
    stats(),
    globalThis.Fleet?.panel(),
    secureBootCard(),
    group(
      '运行环境',
      pairs(['系统', os(h.os)], ['处理器架构', h.arch], ['虚拟化加速', accel(h.accelerator)], [
        '环境检查',
        h.problem ? status('需要处理', 'error') : status('已通过', 'ready'),
      ]),
    ),
    group(
      '网络与访问',
      div(
        'network',
        icon('shield'),
        div(
          '',
          el('strong', '', '新建云主机默认联网（NAT）'),
          sub('可访问外网、宿主机和局域网，不继承宿主机代理。已有主机保留原设置，关机后可改为隔离。SSH 和 TCP 映射仅监听宿主机的 127.0.0.1。'),
        ),
      ),
    ),
    sub('已分配资源按正在使用的云主机配置汇总，不代表实时 CPU 或内存使用率。'),
  );
}
function detail(v, tab, currentLog) {
  if (!v) return div('center no-match', title('云主机不存在'), link('#home', 'btn', '返回云主机'));
  const img = getImage(v.imageId);
  const ctas = div('actions');
  if (v.status === 'running') {
    if (graphical(v) && tab !== 'desktop') {
      ctas.append(link(hrefVM(v, 'desktop'), 'btn primary', icon('auto'), '打开桌面'));
    } else if (!v.iso && tab !== 'ssh' && tab !== 'desktop') {
      ctas.append(link(hrefVM(v, 'ssh'), 'btn primary', icon('terminal'), 'SSH 连接'));
    }
    ctas.append(vmButton(v, 'restart', '重启', 'refresh'), vmButton(v, 'stop', '关机', 'stop'));
  } else if (v.status === 'stopped' || v.status === 'error') {
    ctas.append(enabled(vmButton(v, 'start', '启动', 'play', 'btn primary'), !state.host.problem));
    if (canStartOnline(v)) {
      ctas.append(enabled(vmButton(v, 'start-online', '联网启动', 'arrow'), !state.host.problem));
    }
  }
  const tabs = { overview: '概览' };
  if (graphical(v)) tabs.desktop = '桌面';
  if (!v.iso) tabs.ssh = 'SSH 连接';
  if (!v.windows) tabs.snapshots = '快照';
  tabs.log = '串口日志';
  if (!Object.hasOwn(tabs, tab)) tab = 'overview';
  const nav = el(
    'nav',
    'tabs',
    ...Object.entries(tabs).map(([key, label]) =>
      link(
        hrefVM(v, key),
        tab === key ? 'selected' : '',
        label + (key === 'snapshots' && v.snapshots?.length ? ' ' + v.snapshots.length : ''),
      )
    ),
  );
  let body;
  if (tab === 'desktop') body = desktopTabBody(v);
  else if (tab === 'ssh') {
    const copy = v.sshCommand && command(v.sshCommand);
    const message = v.status === 'stopped'
      ? '请先启动云主机。'
      : v.status === 'error'
      ? '请先检查云主机状态。'
      : v.ready && v.status === 'running'
      ? (state.remote ? '先登录远端宿主机，再在它的终端执行下方命令。' : '在宿主机的终端执行下方命令。')
      : v.imageId?.startsWith('ubuntu-26.04-') && v.network !== 'nat'
      ? '正在等待 SSH。Ubuntu 26.04 首次启动会等待网络就绪，隔离模式下可能需要两到四分钟。'
      : '正在等待 SSH 就绪，首次启动可能需要几分钟。';
    body = div(
      'tab-body',
      el('h3', '', '通过 SSH 登录'),
      sub(message),
      copy,
      pairs(['登录用户', img?.user], [state.remote ? '远端宿主机地址' : '本机地址', v.sshPort ? '127.0.0.1:' + v.sshPort : '分配中'], [
        '认证方式',
        'SSH 密钥',
      ], ['网络', networkName(v)]),
      networkInfo(v, false),
      link(hrefVM(v, 'log'), 'text-link', '查看串口日志', icon('arrow')),
    );
  } else if (tab === 'snapshots') body = snapshotTab(v);
  else if (tab === 'log') {
    const log = currentLog?.dataset.id === v.id ? currentLog : el('pre', 'log', '正在获取串口日志…');
    log.id = 'log';
    log.dataset.id = v.id;
    log.tabIndex = 0;
    body = div(
      'tab-body',
      div(
        'line',
        span('muted', '显示最近的串口输出'),
        button('refresh-log', '刷新日志', 'refresh', 'btn compact'),
      ),
      log,
    );
  } else {
    const danger = div('actions');
    const disks = boundVolumes(v.id);
    if (v.status === 'running') danger.append(vmButton(v, 'force-stop', '强制关机', 'stop', 'btn danger'));
    if (['stopped', 'error'].includes(v.status)) {
      danger.append(
        enabled(
          vmButton(v, 'delete', '删除云主机', 'trash', 'btn danger'),
          !disks.length,
          '删除前请先卸载云盘',
        ),
      );
    }
    body = div(
      'tab-body',
      pairs(
        ['系统镜像', imageName(v)],
        ['创建时间', date(v.createdAt)],
        ['处理器', v.cpus + ' 核'],
        ['内存', mem(v.memoryMiB)],
        ['系统盘', gib(v.diskGiB)],
        ['实际占用', bytes(v.usedBytes)],
        v.iso
          ? ['安装盘', v.mediaAttached ? '已挂载' : '已卸载']
          : ['SSH 入口', v.sshPort ? '127.0.0.1:' + v.sshPort : '分配中'],
        ['实例 ID', v.id],
      ),
      v.iso && installation(v),
      v.desktop && gamePayload(v),
      networkInfo(v, true),
      !v.windows && group(
        '数据云盘',
        div(
          'attached',
          disks.length
            ? div(
              'attached-list',
              ...disks.map((d) => div('line', el('strong', '', d.name), span('muted', gib(d.sizeGiB)))),
            )
            : sub('暂无挂载的云盘。'),
          link('#volumes', 'text-link', '管理云盘', icon('arrow')),
        ),
      ),
      !v.iso && !v.windows && group(
        '本机备份',
        div(
          'line archive-summary',
          link('#backups', 'text-link', '查看备份', icon('arrow')),
          enabled(
            vmButton(v, 'backup', '备份系统盘', 'archive', 'btn compact'),
            v.status === 'stopped',
            '请先关机',
          ),
        ),
      ),
      danger.childElementCount
        ? div(
          'danger-zone',
          sub(disks.length && v.status !== 'running' ? '删除云主机前需要卸载所有云盘。' : '请先保存重要数据。'),
          danger,
        )
        : null,
    );
  }
  return div(
    'page',
    div(
      'line heading',
      div('identity', div('glyph', icon('box')), div('row-title', title(v.name), vmStatus(v))),
      ctas,
    ),
    v.error ? (v.shutdownPending && v.status === 'running' ? shutdownHelp(v, tab === 'desktop') : note(v.error)) : null,
    v.status === 'creating' && imageInFlight(img) ? imageProgress(img) : null,
    nav,
    v.workstation && tab !== 'desktop' && setupPanel(v, tab),
    body,
  );
}
function snapshotTab(v) {
  const can = v.status === 'stopped';
  const snaps = v.snapshots || [];
  const rows = snaps.map((s) => {
    const op = (action, label, ico, cls = 'btn compact') => {
      const b = enabled(vmButton(v, action, label, ico, cls), can, '请先关机');
      b.dataset.sid = s.id;
      return b;
    };
    return div(
      'row snap-row',
      div(
        'identity',
        div('glyph', icon('camera')),
        div('row-title', el('strong', '', s.name), span('muted', date(s.createdAt))),
      ),
      div(
        'actions',
        op('restore', '恢复', 'refresh'),
        op('delete-snapshot', '删除', 'trash', 'btn compact danger'),
      ),
    );
  });
  return div(
    'tab-body',
    div(
      'line',
      sub(can ? '仅保留系统盘状态，不包含独立云盘。' : '仅包含系统盘，关机后可操作。'),
      enabled(vmButton(v, 'snapshot', '创建快照', 'plus', 'btn compact'), can, '请先关机'),
    ),
    rows.length ? div('list', ...rows) : div('center no-match', icon('camera'), '还没有快照'),
  );
}
// A serial console may emit ANSI control sequences. Strip them and display plain text.
// deno-lint-ignore no-control-regex
const ansi = /\x1b\[[0-?]*[ -/]*[@-~]/g;
// deno-lint-ignore no-control-regex
const controls = /[\x00-\x08\x0b-\x1f\x7f\u202a-\u202e\u2066-\u2069]/g;
async function refreshLog() {
  const log = qs('#log');
  if (!log || logTask || loggedOut || !connected) return;
  const id = log.dataset.id;
  logTask = true;
  try {
    const result = await api('/api/instances/' + encoded(id) + '/log');
    if (!log.isConnected) return;
    const pin = log.scrollHeight - log.scrollTop - log.clientHeight <= 32;
    const text = (result.log || '').replace(ansi, '').replace(/\r\n?/g, '\n').replace(controls, '') ||
      '尚无串口输出。';
    if (log.textContent !== text) {
      log.textContent = text;
      if (pin) log.scrollTop = log.scrollHeight;
    }
  } catch (e) {
    log.textContent = e.message;
  } finally {
    logTask = false;
  }
}

function formError(message) {
  const error = qs('#form-error');
  if (!error) {
    toast(message, true);
    return;
  }
  error.hidden = !message;
  error.textContent = message;
}
async function send(path, payload, message, method = 'POST', next) {
  if (actionBusy) return;
  if (!connected || !state?.csrf) {
    formError('请等待服务恢复连接。');
    return;
  }
  actionBusy = true;
  formError('');
  const submitter = dialog.querySelector('button[type="submit"]');
  const before = submitter?.textContent;
  const controls = Array.from(dialog.querySelectorAll('button:enabled,input:enabled,select:enabled'));
  if (submitter) {
    for (const b of controls) b.disabled = true;
    submitter.textContent = '正在提交…';
  }
  render();
  try {
    const result = await api(path, payload, method);
    dialog.close();
    toast(message);
    if (pollTask) await pollTask;
    await refresh();
    if (next && !loggedOut) next(result);
  } catch (e) {
    if (!loggedOut) formError(e.message);
  } finally {
    actionBusy = false;
    if (dialog.open && submitter) {
      for (const b of controls) b.disabled = false;
      submitter.textContent = before;
    }
    render();
  }
}
function showForm(heading, content, label, submit, { danger = false, focus = null } = {}) {
  const h = title(heading);
  h.id = 'modal-title';
  const close = button('cancel', null, 'close', 'icon-button');
  close.setAttribute('aria-label', '关闭');
  close.title = '关闭';
  const err = div('inline-error');
  err.hidden = true;
  err.setAttribute('role', 'alert');
  err.id = 'form-error';
  const ok = el('button', danger ? 'btn destructive' : 'btn primary', label);
  ok.type = 'submit';
  const cancel = button('cancel', '取消');
  const form = el('form', '', div('line modal-head', h, close), content, err, div('modal-foot', cancel, ok));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    if (!actionBusy) submit();
  });
  dialog.replaceChildren(form);
  dialog.showModal();
  (focus || (danger ? cancel : ok)).focus();
  if (focus instanceof HTMLInputElement) focus.select();
}
function textInput(name, value) {
  const input = el('input');
  input.type = 'text';
  input.name = name;
  input.value = value;
  input.required = true;
  input.autocomplete = 'off';
  input.spellcheck = false;
  input.maxLength = 40;
  return input;
}
function field(label, input, hint) {
  return el('label', 'field', span('', label), input, hint && el('small', '', hint));
}
function numeric(name, value, min, max) {
  const n = el('input');
  n.type = 'number';
  n.name = name;
  n.value = value;
  n.required = true;
  n.step = 1;
  n.min = min;
  n.max = max;
  n.inputMode = 'numeric';
  return n;
}
function updateCreateDialog() {
  const selector = qs('#image-select'), area = qs('#image-help');
  if (!area || !selector || !dialog.open) return;
  const i = getImage(selector.value), iso = getMedia(selector.value);
  const issue = windowsBlock();
  for (const option of selector.options) if (getMedia(option.value)?.windows) option.disabled = !!issue;
  if (iso?.windows && !actionBusy) {
    dialog.querySelector('button[type=submit]').disabled = !!issue;
    if (issue) {
      area.replaceChildren(
        span('secure-error', issue + ' '),
        link('#images', 'text-link', '前往镜像库检查环境'),
      );
      area.querySelector('a').onclick = () => dialog.close();
      return;
    }
  }
  if (!i && !iso) {
    area.textContent = '镜像不可用';
    return;
  }
  if (iso) {
    area.textContent = iso.windows
      ? 'Windows · 实验性支持 · 需自备许可证'
      : 'ISO 安装盘 · 在桌面中手动安装系统';
  } else if (i.status === 'downloading') area.replaceChildren(imageProgress(i));
  else {area.textContent = i.status === 'ready'
      ? '镜像已就绪。'
      : '首次创建会下载并校验镜像' + (i.size ? '（' + bytes(i.size) + '）' : '') + '。';}
}
const workstationImage = 'alpine-3.25.1';
function nextName(prefix = 'cloud') {
  let n = 1;
  while (state.instances.some((v) => v.name === prefix + '-' + n)) n++;
  return prefix + '-' + n;
}
function networkChoice(quick = false) {
  const select = el('select');
  select.name = 'network';
  select.id = quick ? 'quick-network' : 'create-network';
  select.add(new Option('允许联网 · NAT', 'nat'));
  select.add(new Option('禁止出站 · 隔离', 'isolated'));
  select.value = quickNetwork;
  select.disabled = actionBusy;
  const hint = el('small');
  hint.id = select.id + '-hint';
  hint.setAttribute('aria-live', 'polite');
  select.setAttribute('aria-describedby', hint.id);
  const explain = () => {
    hint.textContent = select.value === 'nat'
      ? '可访问外网、宿主机和局域网，不继承宿主机代理。'
      : '禁止主动联网，仍可使用桌面和宿主机上的端口映射。';
  };
  select.addEventListener('change', () => {
    if (quick) quickNetwork = select.value;
    explain();
  });
  explain();
  return div('create-network' + (quick ? ' quick-network' : ''),
    el('label', '', span('', '网络'), select), hint);
}
function quickDesktop() {
  const image = usableImage(workstationImage);
  if (!image || state.host.problem || actionBusy) return;
  launch({
    name: nextName('studio'),
    network: quickNetwork,
    imageId: image.id,
    cpus: 2,
    memoryMiB: Math.max(1536, image.minMemoryMiB || 0),
    diskGiB: Math.max(8, image.minDiskGiB || 0),
    workstation: true,
    desktop: true,
  });
}
// A successful create may precede the first inventory snapshot. Keep its real
// identity as a pending row and open the display as soon as QEMU is running.
function followCreation(id, deadline) {
  if (loggedOut || route().id !== id || Date.now() >= deadline) return;
  const vm = getVM(id);
  if (vm && !['starting', 'creating'].includes(vm.status)) return;
  const delay = Date.now() < deadline - 45000 ? 400 : 1800;
  setTimeout(async () => {
    if (loggedOut || route().id !== id) return;
    if (!actionBusy) await refresh();
    followCreation(id, deadline);
  }, delay);
}
function launch(payload) {
  send('/api/instances', payload, '已提交创建请求', 'POST', (v) => {
    quickNetwork = 'nat';
    term = '';
    filter = '';
    viewKey = null;
    const id = v.id || state.instances.find((vm) => vm.name === payload.name)?.id;
    if (!id) {
      toast('服务未返回新主机标识，请刷新查看。', true);
      return;
    }
    const media = getMedia(payload.imageId);
    const desktop = payload.desktop || v.desktop || !!media;
    const expires = Date.now() + 60000;
    if (!getVM(id)) {
      pendingCreation = {
        expires,
        vm: {
          ...payload,
          ...v,
          id,
          status: 'creating',
          desktop,
          iso: v.iso ?? !!media,
          windows: v.windows ?? !!media?.windows,
          mediaAttached: v.mediaAttached ?? !!media,
        },
      };
    }
    location.hash = hrefVM({ id }, desktop ? 'desktop' : '');
    render();
    if (desktop || !getVM(id)) followCreation(id, expires);
  });
}
function quickCreate() {
  const image = state && usableImages()[0];
  if (!image || state.host.problem || actionBusy) return;
  launch({
    name: nextName(),
    network: quickNetwork,
    imageId: image.id,
    cpus: 1,
    memoryMiB: Math.max(1024, image.minMemoryMiB || 0),
    diskGiB: Math.max(8, image.minDiskGiB || 2),
  });
}
function create(imageId) {
  if (!state || (!usableImages().length && !installers().length) || state.host.problem || actionBusy) return;
  if (smallScreen.matches) setPanel(false);
  const alpine = usableImage(workstationImage);
  if (getImage(imageId)?.deprecated) {
    toast('此版本已停用，请选择其他镜像。', true);
    return;
  }
  const initial = getMedia(imageId)
    ? 'iso'
    : getImage(imageId)
    ? 'server'
    : alpine
    ? 'desktop'
    : usableImages().length
    ? 'server'
    : 'iso';
  const tabs = el('fieldset', 'purpose', el('legend', 'visually-hidden', '主机用途'));
  const source = el('select');
  source.id = 'image-select';
  source.name = 'imageId';
  const help = div('field-help');
  help.id = 'image-help';
  const name = textInput('name', '');
  const cpu = numeric('cpus', 1, 1, 8),
    ram = numeric('memoryMiB', 1024, 512, 16384),
    disk = numeric('diskGiB', 8, 2, 256);
  const desktop = el('input');
  desktop.type = 'checkbox';
  desktop.name = 'desktop';
  const desktopRow = el(
    'label',
    'consent display-choice',
    desktop,
    div(
      'row-title',
      el('strong', '', '开启图形控制台'),
      el('small', '', '可查看启动画面和终端，不安装桌面环境。'),
    ),
  );
  const network = networkChoice();
  const netkvm = el('input');
  netkvm.type = 'checkbox';
  netkvm.name = 'useNetKVM';
  netkvm.checked = hasNetKVM();
  const nicRow = el('label', 'consent display-choice', netkvm,
    div('row-title', el('strong', '', '使用 VirtIO 网卡并挂载驱动光盘'),
      el('small', '', '在 Windows 联网页选择安装驱动，网络模式由上方选项决定。')));
  const message = div('network compact');
  const label = field('系统镜像', source);
  const sourceBox = div('', label, help);
  const resources = div(
    'spec-fields',
    field('vCPU（核）', cpu, '1–8'),
    field('内存（MiB）', ram, '512–16384'),
    field('系统盘（GiB）', disk, '2–256'),
  );
  const importLink = link('#images', 'btn compact', icon('cd'), '前往镜像库');
  importLink.addEventListener('click', () => dialog.close());
  const noMedia = div(
    'no-media',
    icon('cd'),
    el('strong', '', '需要一份安装盘'),
    sub('从镜像库导入与本机架构相同的 ISO，就能在图形界面安装系统。'),
    importLink,
  );
  const formFields = div(
    'form-content',
    field('主机名称', name, '以小写字母开头，可含数字和短横线，最长 40 位。'),
    sourceBox,
    resources,
    network,
    desktopRow,
    nicRow,
    message,
  );
  let purpose = '', generated = '', cloudDisplay = false;
  const chosen = { desktop: workstationImage, iso: getMedia(imageId)?.id, server: getImage(imageId)?.id };
  function chooseImage(reset = false) {
    const iso = getMedia(source.value);
    const image = getImage(source.value);
    const win = !!iso?.windows;
    const workstation = purpose === 'desktop';
    const missing = !image && !iso;
    const save = dialog.querySelector('[type=submit]');
    formFields.hidden = missing;
    noMedia.hidden = !missing;
    save.hidden = missing;
    save.disabled = missing || !!(win && windowsBlock());
    formError('');
    name.required = !missing;
    resources.querySelectorAll('input').forEach((input) => input.required = !missing);
    if (missing) return;
    chosen[purpose] = source.value;
    desktop.checked = workstation || !!iso || cloudDisplay;
    desktop.disabled = workstation || !!iso;
    nicRow.hidden = !win || !hasNetKVM();
    desktopRow.hidden = purpose !== 'server';
    label.querySelector('span').textContent = iso ? '安装盘' : '系统镜像';
    source.disabled = workstation;
    const body = workstation
      ? '首次安装由宿主机从 Alpine 官方源下载桌面软件。图形加速能力有限。'
      : win
      ? windowsMode() +
        'Windows 至少需要 2 核、4 GiB 内存和 64 GiB 磁盘。不保证 3D 加速，暂不支持快照、备份和数据云盘。'
      : iso
      ? '从「桌面」中安装系统。使用不熟悉的安装盘时，建议选择隔离。'
      : image?.id.startsWith('ubuntu-26.04-')
      ? '通过 SSH 登录。Ubuntu 26.04 在隔离模式下首次启动可能需要两到四分钟。建议至少 8 GiB 磁盘。'
      : '通过 SSH 使用命令行，系统将自动配置密钥。';
    message.replaceChildren(icon(win ? 'alert' : workstation ? 'auto' : 'shield'), sub(body));
    for (
      const [control, min, preset] of [[cpu, win ? 2 : 1, iso ? 4 : workstation ? 2 : 1], [
        ram,
        win ? 4096 : Math.max(workstation ? 1024 : 512, image?.minMemoryMiB || 0),
        iso ? 8192 : workstation ? 1536 : 1024,
      ], [disk, win ? 64 : Math.max(workstation ? 6 : 2, image?.minDiskGiB || 0), iso ? 80 : 8]]
    ) {
      control.min = min;
      if (reset) control.value = Math.max(preset, min);
      else if (control.valueAsNumber < min) control.value = min;
      control.parentElement.querySelector('small').textContent = min + '–' + control.max;
    }
    updateCreateDialog();
  }
  function choosePurpose(next) {
    if (purpose === 'server') cloudDisplay = desktop.checked;
    purpose = next;
    if (!name.value || name.value === generated) {
      generated = nextName(next === 'desktop' ? 'studio' : 'cloud');
      name.value = generated;
    }
    source.replaceChildren();
    const choices = purpose === 'iso' ? installers() : purpose === 'desktop' ? [alpine] : usableImages();
    for (const item of choices) {
      const option = new Option(
        item.name + ' · ' + item.arch +
          (purpose === 'iso'
            ? ''
            : ' · ' + supportLabel(item) + (item.published ? ' · ' + item.published : '')),
        item.id,
      );
      if (item.windows && windowsBlock()) {
        option.disabled = true;
        option.textContent += ' · 缺少依赖';
      }
      source.append(option);
    }
    if (chosen[purpose]) source.value = chosen[purpose];
    if (!source.value && choices.length) source.value = choices[0].id;
    chooseImage(true);
  }
  for (
    const [key, caption, glyph] of [['desktop', 'Linux 桌面', 'auto'], ['server', '命令行服务器', 'terminal'], [
      'iso',
      'Windows / ISO',
      'cd',
    ]]
  ) {
    const radio = el('input');
    radio.name = 'purpose';
    radio.id = 'purpose-' + key;
    radio.value = key;
    radio.type = 'radio';
    radio.checked = initial === key;
    radio.disabled = key === 'desktop' ? !alpine : key === 'server' && !usableImages().length;
    const item = el('label', 'purpose-item', radio, icon(glyph), span('', caption));
    item.htmlFor = radio.id;
    radio.addEventListener('change', () => {
      if (radio.checked) choosePurpose(key);
    });
    tabs.append(item);
  }
  source.addEventListener('change', () => chooseImage());
  showForm('创建云主机', div('form-content', tabs, formFields, noMedia), '创建并启动', () => {
    if (formFields.hidden) return;
    const value = name.value.trim();
    if (!/^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$/.test(value)) {
      formError('请使用小写字母、数字或短横线。首位为字母，末尾不能是短横线。');
      name.focus();
      return;
    }
    if (state.instances.some((v) => v.name === value)) {
      formError('这个名称已被使用，请换一个名称。');
      name.focus();
      return;
    }
    const iso = getMedia(source.value);
    if (iso?.windows && windowsBlock()) {
      formError(windowsBlock());
      return;
    }
    if (!iso && !usableImage(source.value)) {
      formError('该镜像已不可用，请重新选择。');
      return;
    }
    const data = {
      name: value,
      imageId: source.value,
      cpus: cpu.valueAsNumber,
      memoryMiB: ram.valueAsNumber,
      diskGiB: disk.valueAsNumber,
      network: network.querySelector('select').value,
    };
    if (iso?.windows && !nicRow.hidden && netkvm.checked) {
      if (!hasNetKVM()) { formError('驱动光盘已改变，请重新选择。'); return; }
      data.useNetKVM = true;
    }
    if (purpose === 'desktop') data.workstation = true;
    if (iso || desktop.checked || data.workstation) data.desktop = true;
    launch(data);
  }, { focus: name });
  choosePurpose(initial);
  name.select();
}
function snapshot(v) {
  const snaps = v.snapshots || [];
  let index = snaps.length + 1;
  while (snaps.some((s) => s.name === '快照 ' + index)) index++;
  const name = textInput('name', '快照 ' + index);
  showForm(
    '创建快照',
    div(
      'form-content',
      sub('保存「' + v.name + '」当前的系统盘状态。'),
      field('快照名称', name, '支持中英文、数字、空格、点、短横线和下划线。'),
    ),
    '创建快照',
    () => {
      const value = name.value.trim();
      if (!/^[\p{L}\p{N}._ -]{1,40}$/u.test(value)) {
        formError('请输入有效的快照名称。');
        return;
      }
      if ((getVM(v.id)?.snapshots || []).some((s) => s.name === value)) {
        formError('快照名称已存在。');
        return;
      }
      send(apiVM(v) + '/snapshots', { name: value }, '正在创建快照');
    },
    { focus: name },
  );
}
function confirmAction(v, action, sid) {
  const snap = v.snapshots?.find((s) => s.id === sid);
  if (sid && !snap) {
    toast('快照不存在，请刷新后重试。', true);
    return;
  }
  const name = '「' + v.name + '」', snapName = '「' + snap?.name + '」';
  if (v.setupStopAvailable && (action === 'stop' || action === 'stop-setup')) {
    const useSetup = el('input');
    useSetup.type = 'checkbox';
    useSetup.name = 'exitInstaller';
    useSetup.checked = true;
    const form = div('form-content',
      el('label', 'consent', useSetup, '退出 Windows 安装程序并正常关机'),
      sub('仅适用于语言、键盘或版本选择页。将核对安装画面和磁盘状态，通过 Shift + F10 运行 wpeutil shutdown。安装进度不会保留，操作时请勿输入。'),
      sub('取消勾选可仅发送普通电源请求。两种方式都不会强制断电。'));
    showForm('关闭 ' + name + '？', form, '确认关机', () => {
      const current = getVM(v.id);
      if (current?.status !== 'running' || (useSetup.checked && !current.setupStopAvailable)) {
        formError('主机状态已改变，请重新检查桌面。');
        return;
      }
      if (useSetup.checked) send(apiVM(v) + '/stop-setup', {confirmInstance:v.id}, '正在核对安装环境并关机');
      else send(apiVM(v) + '/stop', {}, '已发送普通关机请求');
    });
    return;
  }
  const settings = {
    eject: [
      '永久卸载安装盘？',
      '请确认 ' + name +
      ' 已安装完成。卸载后将只从系统盘启动，无法为此实例重新挂载安装盘。镜像库中的 ISO 文件仍会保留。',
      '确认卸载安装盘',
      '已卸载安装盘',
      true,
    ],
    stop: [
      '关闭 ' + name + '？',
      '云主机会执行正常关机。运行中的任务和连接将中断。',
      '确认关机',
      '已请求关机',
    ],
    restart: [
      '重启 ' + name + '？',
      '系统会先正常关机再启动。请先保存正在处理的工作。',
      '确认重启',
      '已请求重启',
    ],
    'force-stop': [
      '强制关闭 ' + name + '？',
      (v.setup === 'installing' ? '强制关机会中断桌面安装。' : '') +
      '这相当于直接断电，可能损坏文件系统或丢失未保存的数据。仅在正常关机失败时使用。',
      '强制关机',
      '已请求强制关机',
      true,
    ],
    delete: [
      '删除 ' + name + '？',
      v.iso
        ? '将永久删除此云主机及系统盘。镜像库中的 ISO 文件将保留。这个操作无法撤销。'
        : '将永久删除系统盘、全部快照和实例 SSH 密钥。已创建的本机备份会保留。这个操作无法撤销。',
      '永久删除',
      '已删除云主机',
      true,
    ],
    restore: [
      '恢复到 ' + snapName + '？',
      name + ' 的当前系统盘状态将被覆盖。请先为需要保留的数据创建快照。',
      '恢复快照',
      '正在恢复快照',
      true,
    ],
    'delete-snapshot': [
      '删除 ' + snapName + '？',
      '将无法再通过该快照恢复 ' + name + '。这个操作无法撤销。',
      '删除快照',
      '正在删除快照',
      true,
    ],
  };
  const [heading, message, label, success, danger] = settings[action];
  let path = apiVM(v), method = 'POST';
  if (snap) path += '/snapshots/' + encoded(snap.id);
  if (action === 'delete' || action === 'delete-snapshot') method = 'DELETE';
  else path += '/' + action;
  showForm(heading, sub(message), label, () =>
    send(path, {}, success, method, () => {
      if (action === 'delete') location.hash = '#home';
    }), { danger });
}
async function copy(b) {
  const code = b.parentElement.querySelector('code');
  if (!code) return;
  try {
    await navigator.clipboard.writeText(code.textContent);
    toast('命令已复制');
  } catch {
    const selection = globalThis.getSelection();
    selection.selectAllChildren(code);
    toast('已选中命令，请按 ⌘C 或 Ctrl+C 复制。');
  }
}
document.addEventListener('click', (event) => {
  const b = event.target.closest('button,a');
  if (!b || b.disabled) return;
  if (b.closest('#sidebar') && b.tagName === 'A' && smallScreen.matches) setPanel(false);
  if (b.dataset.theme) {
    theme(b.dataset.theme);
    writeStorage('localStorage', 'meadowvm.theme', b.dataset.theme);
    return;
  }
  const { action, id, sid } = b.dataset;
  const v = getVM(id);
  switch (action) {
    case 'toggle-panel': {
      const open = shell.classList.contains('collapsed');
      setPanel(open);
      (open ? sidebar.querySelector('[data-action=toggle-panel]') : qs('#expand')).focus({
        preventScroll: true,
      });
      break;
    }
    case 'refresh':
      if (loggedOut) toast('请运行 meadowvm open 重新登录。');
      else refresh(true);
      break;
    case 'refresh-log':
      refreshLog();
      break;
    case 'copy':
      copy(b);
      break;
    case 'cancel':
      if (!actionBusy) dialog.close();
      break;
    case 'check-mac':
      syncMac(true);
      break;
    case 'open-mac':
      openMac();
      break;
    case 'delete-image':
      removeImage(id);
      break;
    case 'verify-image':
      send('/api/images/' + encoded(id) + '/verify', {}, '已请求校验镜像，请查看镜像状态。');
      break;
    case 'prepare-driver':
      if (state.host.arch === 'arm64' && !hasNetKVM()) {
        showForm('准备 Windows 网卡驱动', sub('将从 Fedora 的 virtio-win 0.1.302 获取固定版本的五个文件，校验后保存为独立光盘。驱动仅在客机内由你选择安装。'), '下载并校验', () =>
          send('/api/windows-driver', {}, '网卡驱动盘已就绪。新建 Windows 主机时可一起挂载。'));
      }
      break;
    case 'secure-boot':
      if (
        state && !state.host.secureBootPreparing && (state.host.secureBootProblem || state.host.secureBootError)
      ) send('/api/secure-boot', {}, '已经请求准备固件，请查看校验状态。');
      break;
    case 'quick-desktop':
      quickDesktop();
      break;
    case 'retry-setup':
      if (v?.status === 'running' && v.workstation && v.setup === 'error') {
        send(apiVM(v) + '/setup', {}, '已请求重新安装桌面。');
      }
      break;
    case 'quick-create':
      quickCreate();
      break;
    case 'create':
      create(id);
      break;
    case 'configure':
      if (canConfigure(v)) configure(v);
      break;
    case 'backup':
      newBackup(v);
      break;
    case 'restore-backup':
    case 'delete-backup':
      backupAction(action, id);
      break;
    case 'remove-payload':
      if (v) {
        showForm(
          '移除游戏测试包？',
          sub('将从「' + v.name + '」卸载测试光盘。原始 ZIP 和已复制到系统盘的文件会保留。'),
          '确认移除',
          () => send(apiVM(v) + '/payload', {}, '已移除游戏测试包', 'DELETE'),
          { danger: true },
        );
      }
      break;
    case 'delete-media':
      deleteMedia(id);
      break;
    case 'create-volume':
      volumeForm();
      break;
    case 'resize':
    case 'attach':
    case 'detach':
    case 'delete-volume':
      volumeAction(action, id);
      break;
    case 'download':
      send('/api/images/' + encoded(id) + '/download', {}, '正在准备镜像');
      break;
    case 'start':
      if (v) send(apiVM(v) + '/start', {}, '正在启动云主机');
      break;
    case 'start-online':
      if (canStartOnline(v)) startOnline(v);
      break;
    case 'snapshot':
      if (v) snapshot(v);
      break;
    case 'eject':
    case 'stop-setup':
    case 'stop':
    case 'restart':
    case 'delete':
    case 'force-stop':
    case 'restore':
    case 'delete-snapshot':
      if (v) confirmAction(v, action, sid);
      break;
    case 'reset-filter':
      term = '';
      filter = '';
      viewKey = null;
      render();
      break;
  }
});
dialog.addEventListener('cancel', (e) => {
  if (actionBusy) e.preventDefault();
});
dialog.addEventListener('close', () => {
  if (!dialog.open) dialog.replaceChildren();
});
document.addEventListener('keydown', (e) => {
  if (e.defaultPrevented || e.target.closest?.('.desktop-screen, #meadow')) return;
  if (e.key === 'Escape' && batchUI.escape()) return;
  if (e.key === 'Escape' && !dialog.open && smallScreen.matches) setPanel(false);
  if (
    e.key === '/' && !dialog.open && qs('#query') && !e.ctrlKey && !e.altKey && !e.metaKey &&
    !e.target.closest('input,select,textarea')
  ) {
    e.preventDefault();
    qs('#query').focus();
  }
});
globalThis.addEventListener('hashchange', () => {
  const next = route();
  batchUI.navigate();
  if (remote && (next.tab !== 'desktop' || next.id !== remote.id)) closeDesktop();
  if (dialog.open && !actionBusy) dialog.close();
  globalThis.scrollTo(0, 0);
  viewKey = null;
  render();
});
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && !loggedOut) refresh();
});
async function poll() {
  if (loggedOut) return;
  if (!document.hidden && !actionBusy) {
    await refresh();
    refreshLog();
    refreshEvents();
  }
  const waiting = !!state?.host.secureBootPreparing ||
    state?.instances.some((v) =>
      ['creating', 'starting', 'stopping', 'snapshotting', 'backing-up', 'restoring', 'restarting'].includes(
        v.status,
      ) ||
      waitingSSH(v) || (v.workstation && v.status === 'running' && ['waiting', 'installing'].includes(v.setup))
    ) ||
    state?.images.some(imageInFlight) ||
    state?.backups.some((b) => ['creating', 'restoring'].includes(b.status));
  setTimeout(poll, waiting || qs('#log') ? 1800 : 4800);
}

function boundVolumes(id) {
  return state.volumes.filter((d) => d.instanceId === id);
}
function volumeAction(action, id) {
  const d = state.volumes.find((v) => v.id === id);
  if (!d) {
    toast('云盘已变更，请刷新后重试。', true);
    return;
  }
  if (action === 'resize') {
    volumeForm(d);
    return;
  }
  const path = '/api/volumes/' + encoded(d.id);
  if (action === 'attach') {
    const select = el('select');
    select.name = 'instanceId';
    for (
      const v of state.instances.filter((v) =>
        v.status === 'stopped' && !v.windows && boundVolumes(v.id).length < 4
      )
    ) {
      select.add(new Option(v.name + ' · ' + imageName(v), v.id));
    }
    if (!select.length) {
      showForm(
        '暂时无法挂载',
        sub('请先将目标云主机关机。每台主机最多挂载 4 块独立云盘。'),
        '查看云主机',
        () => {
          dialog.close();
          location.hash = '#home';
        },
      );
      return;
    }
    showForm(
      '挂载「' + d.name + '」',
      div(
        'form-content',
        field('选择已关机的云主机', select),
        sub('开机后，请在系统内确认设备和文件系统，再挂载到所需目录。MeadowVM 不会格式化云盘。'),
      ),
      '确认挂载',
      () => {
        send(path + '/attach', { instanceId: select.value }, '已挂载云盘');
      },
    );
  } else if (action === 'detach') {
    const v = getVM(d.instanceId);
    showForm(
      '卸载「' + d.name + '」？',
      sub('从「' + (v?.name || d.instanceId) + '」移除这块云盘。数据会保留，之后可以挂载到其他已关机的主机。'),
      '确认卸载',
      () => send(path + '/detach', {}, '已卸载云盘'),
    );
  } else if (action === 'delete-volume') {
    showForm(
      '删除「' + d.name + '」？',
      sub('将永久删除这块 ' + gib(d.sizeGiB) + ' 云盘及其全部数据。系统盘快照无法恢复这些数据。'),
      '永久删除',
      () => send(path, {}, '已删除云盘', 'DELETE'),
      { danger: true },
    );
  }
}
function volumeForm(d) {
  let n = 1;
  while (state.volumes.some((v) => v.name === 'data-' + n)) n++;
  const name = textInput('name', 'data-' + n);
  const min = d ? d.sizeGiB + 1 : 1;
  const size = numeric('sizeGiB', d ? Math.min(512, Math.max(min, d.sizeGiB * 2)) : 10, min, 512);
  const content = div(
    'form-content',
    d
      ? sub('当前容量为 ' + gib(d.sizeGiB) + '。扩容无法撤销，后续还需在系统内扩展分区和文件系统。')
      : field('云盘名称', name, '支持中英文、数字、空格、点、短横线和下划线。'),
    field('容量（GiB）', size, min + '–512'),
    !d && sub('创建后，可挂载到已关机的云主机。系统盘快照不会包含云盘数据。'),
  );
  showForm(d ? '扩容「' + d.name + '」' : '新建云盘', content, d ? '确认扩容' : '创建云盘', () => {
    if (d) {
      send('/api/volumes/' + encoded(d.id) + '/resize', { sizeGiB: size.valueAsNumber }, '已扩容云盘');
      return;
    }
    const value = name.value.trim();
    if (!/^[\p{L}\p{N}._ -]{1,40}$/u.test(value)) {
      formError('请输入有效的云盘名称。');
      return;
    }
    if (state.volumes.some((v) => v.name === value)) {
      formError('云盘名称已存在。');
      return;
    }
    send('/api/volumes', { name: value, sizeGiB: size.valueAsNumber }, '已创建云盘');
  }, { focus: d ? size : name });
}
function volumes() {
  const add = mutate(button('create-volume', '新建云盘', 'plus', 'btn primary'));
  const rows = state.volumes.map((d) => {
    const instance = getVM(d.instanceId);
    const op = (type, label, glyph, cls = 'btn compact') => mutate(button(type, label, glyph, cls, d.id));
    const ops = d.instanceId
      ? [enabled(op('detach', '卸载'), instance?.status === 'stopped', '请先关闭对应的云主机')]
      : [
        op('attach', '挂载'),
        enabled(op('resize', '扩容'), d.sizeGiB < 512, '已达容量上限'),
        op('delete-volume', '删除', null, 'btn compact danger'),
      ];
    const owner = instance
      ? link(hrefVM(instance), 'text-link', instance.name, icon('right'))
      : d.instanceId || '未挂载';
    return div(
      'row volume-row',
      div(
        'identity',
        div('glyph', icon('disk')),
        div(
          'row-title',
          el('strong', '', d.name),
          span('muted', gib(d.sizeGiB) + ' · 已用 ' + bytes(d.usedBytes)),
        ),
      ),
      div('row-title', owner, instance && span('muted', vmLabel(instance))),
      div('actions', ...ops),
    );
  });
  return div(
    'page',
    div('line', title('独立云盘'), add),
    sub('关机后可以挂载或卸载云盘。仅未挂载的云盘可以扩容和删除。'),
    rows.length ? div('list', ...rows) : div('center no-match', icon('disk'), '还没有云盘'),
    div('network compact', icon('shield'), sub('系统盘快照不包含独立云盘。恢复快照不会回滚云盘中的数据。')),
  );
}
function events() {
  const output = div('list waiting-events', '正在读取事件…');
  output.id = 'events';
  return div('page', title('事件日志'), sub('按时间从新到旧显示本机操作。'), output);
}
async function refreshEvents() {
  const area = qs('#events');
  if (!area || eventsRequest || loggedOut || !connected) return;
  const labels = {
    'create': '创建云主机',
    'delete': '删除云主机',
    'start': '启动云主机',
    'stop': '关闭云主机',
    'force-stop': '强制关机',
    'stop-setup': '退出 Windows 安装并关机',
    'restart': '重启云主机',
    'configure': '调整规格与网络',
    'configure-isolated': '更新配置 · 隔离网络',
    'configure-nat': '更新配置 · NAT',
    'update': '调整规格与网络',
    'backup-create': '创建备份',
    'backup': '创建备份',
    'backup-delete': '删除备份',
    'backup-restore': '还原备份',
    'snapshot-create': '创建快照',
    'snapshot-delete': '删除快照',
    'snapshot-restore': '恢复快照',
    'desktop-install': '安装桌面',
    'eject': '卸载安装盘',
    'iso-eject': '卸载安装盘',
    'iso-import': '导入 ISO',
    'iso-delete': '删除 ISO',
    'payload-add': '挂载游戏测试包',
    'payload-delete': '移除游戏测试包',
    'import': '导入 ISO',
    'guest-stop': '系统内关机',
    'image': '准备镜像',
    'volume-create': '创建云盘',
    'volume-delete': '删除云盘',
    'volume-attach': '挂载云盘',
    'volume-detach': '卸载云盘',
    'volume-resize': '扩容云盘',
    'download': '下载镜像',
  };
  const outcome = {
    'started': '开始',
    'ok': '成功',
    'ready': '已就绪',
    'error': '失败',
    'failed': '失败',
    'cleanup-failed': '清理失败',
  };
  eventsRequest = true;
  try {
    const data = await api('/api/events');
    if (!area.isConnected) return;
    const rows = (data.events || []).map((item) => {
      const v = getVM(item.id), d = state.volumes.find((d) => d.id === item.id);
      const owner = v
        ? link(hrefVM(v), 'text-link', v.name)
        : d?.name || state.backups.find((b) => b.id === item.id)?.name || getImage(item.id)?.name || item.id;
      return div(
        'row event-row',
        el('strong', '', labels[item.action] || item.action),
        span('event-target', owner),
        status(
          outcome[item.result] || item.result,
          ['ok', 'ready'].includes(item.result) ? 'ready' : item.result === 'started' ? '' : 'error',
        ),
        span('muted', date(item.time)),
      );
    });
    area.classList.remove('waiting-events');
    area.replaceChildren(...(rows.length ? rows : [div('center no-match', icon('clock'), '还没有操作记录')]));
  } catch (e) {
    area.replaceChildren(note(e.message));
  } finally {
    eventsRequest = false;
  }
}

function canConfigure(v) {
  return v?.status === 'stopped' || v?.status === 'error';
}
function networkName(v) {
  return v.network === 'nat' ? '允许联网 · NAT' : '仅本机访问 · 隔离';
}
function canStartOnline(v) {
  return v?.status === 'stopped' && v.network === 'isolated' && !v.shutdownPending && v.setup !== 'installing';
}
function startOnline(v) {
  showForm('允许「' + v.name + '」联网并启动？',
    div('form-content',
      sub('仅将这台云主机改为 NAT 并启动。下次启动也会联网，关机后可在概览中恢复隔离。'),
      note('允许访问外网、宿主机和局域网，不继承宿主机代理。只为可信系统开启。'),
      v.windows && sub('Windows 还需安装对应网卡驱动。本次不更改网卡或驱动盘。')),
    '确认联网启动', () => {
      const current = getVM(v.id);
      if (!canStartOnline(current) || current.name !== v.name || current.createdAt !== v.createdAt || state.host.problem) {
        formError('主机状态已变化，请关闭窗口并重新检查。');
        return;
      }
      send(apiVM(v) + '/start-online', {confirmInstance: v.id}, '已请求联网启动');
    });
}
function networkInfo(v, editable) {
  const rows = (v.ports || []).map((p) =>
    div(
      'port-read',
      command('127.0.0.1:' + p.host),
      icon('arrow'),
      span('', '虚拟机端口 ' + p.guest + ' / TCP'),
    )
  );
  const explain = v.network === 'nat'
    ? '允许访问外网、宿主机和局域网，不继承宿主机代理。实际联网取决于客机驱动和上游网络。'
    : v.iso
    ? '可以打开桌面。客机不能主动上网，网络服务需在客机内开启。'
    : rows.length
    ? '可以从本机用 SSH 和下方端口访问。虚拟机不能主动上网。'
    : '可以从本机用 SSH 连接。虚拟机不能主动上网。';
  const modify = editable &&
    enabled(
      vmButton(v, 'configure', '编辑规格与网络', 'adjust', 'btn compact'),
      canConfigure(v),
      '请先关机',
    );
  return group(
    '网络与端口',
    div(
      'network-info',
      div('line', div('row-title', el('strong', '', networkName(v)), span('muted', state.remote ? explain.replace('从本机', '从远端宿主机') : explain)), modify),
      state.remote && sub('这里的 127.0.0.1 指远端宿主机。SSH 和映射端口只能从那台机器访问。'),
      v.windows && sub('网卡 · ' + (v.windowsNIC === 'virtio' ? 'VirtIO' : 'Intel E1000E') +
        (v.driverImageId ? '　驱动盘 · ' + (getMedia(v.driverImageId)?.name || '未找到') : '')),
      editable && !canConfigure(v) ? el('small', '', '关机后可以调整 vCPU、内存和网络。') : null,
      rows.length ? div('port-view', ...rows) : null,
      el('details', 'access-guide',
        el('summary', '', '怎样上网或打开开发服务？'),
        div('access-examples',
          div('', el('strong', '', '下载依赖或更新系统'), sub(v.network === 'nat' ? '已允许联网。若仍无法访问，请检查客机网卡驱动和上游网络。' : '关机后点「联网启动」，确认后即可使用 NAT。客机不会自动继承宿主机代理。')),
          div('', el('strong', '', state.remote ? '在远端宿主机预览网页' : '从这台电脑预览网页'), sub('保持隔离即可。把宿主机 18080 映射到虚拟机 80，再在宿主机浏览器打开 http://127.0.0.1:18080。客机服务需要监听网卡地址，不能只监听客机自己的回环地址。')),
          div('', el('strong', '', '让同事或其他主机访问'), sub('当前端口仅绑定宿主机回环地址，不对局域网开放。NAT 只改变出站权限。')),
        )),

    ),
  );
}
function configuration(v) {
  return {
    cpus: v.cpus, memoryMiB: v.memoryMiB, network: v.network || 'isolated', ports: v.ports || [],
    ...(v.windows ? { windowsNIC: v.windowsNIC || 'e1000e', driverImageId: v.driverImageId || '' } : {}),
  };
}
function configure(v) {
  const current = configuration(v);
  const cpu = numeric('cpus', v.cpus, v.windows ? 2 : 1, 8),
    ram = numeric(
      'memoryMiB',
      v.memoryMiB,
      v.windows ? 4096 : Math.max(v.workstation ? 1024 : 512, getImage(v.imageId)?.minMemoryMiB || 0),
      16384,
    );
  const mode = el('select');
  mode.name = 'network';
  mode.add(new Option('仅本机访问 · 禁止主动上网（隔离）', 'isolated'));
  mode.add(new Option('允许联网 · 下载和更新（NAT）', 'nat'));
  mode.value = current.network;
  let windowsDevices, nic, driver;
  if (v.windows) {
    nic = el('select');
    nic.name = 'windowsNIC';
    nic.add(new Option('Intel E1000E', 'e1000e'));
    nic.add(new Option('VirtIO · 需 NetKVM 驱动', 'virtio'));
    nic.value = current.windowsNIC;
    driver = el('select');
    driver.name = 'driverImageId';
    driver.add(new Option('不挂载', ''));
    for (const item of state.media) {
      if (!item.windows && item.id !== v.imageId) driver.add(new Option(item.name, item.id));
    }
    if (current.driverImageId && !getMedia(current.driverImageId)) {
      driver.add(new Option('原驱动盘不可用，请卸载或更换', current.driverImageId));
    }
    driver.value = current.driverImageId;
    windowsDevices = div('form-content',
      div('pair-fields', field('Windows 网卡', nic), field('只读驱动光盘', driver)),
      sub('如果 Windows 没有识别网卡，可从镜像库导入可信的驱动 ISO，再选用相应网卡。只挂载光盘，不会自动安装驱动。'),
    );
  }
  const check = el('input');
  check.type = 'checkbox';
  check.name = 'trust';
  const warning = div(
    'nat-warning',
    note('NAT 允许云主机访问外网、宿主机和局域网。仅在可信网络中为可信镜像启用。'),
    el('label', 'consent', check, '我信任此镜像和网络，并确认允许出站访问。'),
  );
  const entries = div('port-entries');
  const portPreview = div('access-preview');
  portPreview.setAttribute('aria-live', 'polite');
  function showPorts() {
    const summary = [];
    for (const item of entries.children) {
      const from = item.querySelector('[name=host]'), to = item.querySelector('[name=guest]');
      if (from.validity.valid && to.validity.valid && from.value && to.value) {
        summary.push((state.remote ? '远端宿主机 ' : '本机 ') + '127.0.0.1:' + from.valueAsNumber + ' → ' + v.name + ' 端口 ' + to.valueAsNumber);
      }
    }
    portPreview.textContent = summary.join('\n');
    portPreview.hidden = !summary.length;
  }
  entries.addEventListener('input', showPorts);
  const add = button('add-port', '添加映射', 'plus', 'btn compact');
  function newPort(data) {
    if (entries.childElementCount >= 4) return;
    const host = numeric('host', data?.host ?? '', 1024, 65535),
      guest = numeric('guest', data?.guest ?? '', 1, 65535);
    host.placeholder = '例如 18080';
    guest.placeholder = '例如 80';
    const remove = button('remove-port', null, 'close', 'icon-button');
    remove.title = '移除映射';
    remove.setAttribute('aria-label', remove.title);
    const row = div('port-edit', field('本机端口', host), icon('arrow'), field('客机端口', guest), remove);
    entries.append(row);
    add.disabled = entries.childElementCount >= 4;
    remove.addEventListener('click', () => {
      row.remove();
      showPorts();
      add.disabled = false;
      formError('');
      add.focus();
    });
    if (!data) host.focus();
  }
  current.ports.forEach(newPort);
  showPorts();
  add.addEventListener('click', () => newPort());
  const body = div(
    'form-content',
    div('pair-fields', field('vCPU（核）', cpu, cpu.min + '–8'), field('内存（MiB）', ram, ram.min + '–16384')),
    windowsDevices,
    field('虚拟机能否主动上网', mode, '不改宿主机代理、路由或 DNS，也不自动共享代理。'),
    warning,
    div(
      'port-form',
      div('line', el('strong', '', 'TCP 端口映射'), add),
      el('small', '', '从本机访问虚拟机里的服务。无需开启联网，最多 4 条。'),
      entries, portPreview,
    ),
  );
  showForm('编辑「' + v.name + '」', body, '保存配置', () => {
    const live = getVM(v.id);
    if (!canConfigure(live) || JSON.stringify(configuration(live)) !== JSON.stringify(current)) {
      formError('云主机状态或配置已改变，请关闭窗口后重新编辑。');
      return;
    }
    if (mode.value === 'nat' && !check.checked) {
      formError('请先确认 NAT 网络的访问范围。');
      return;
    }
    const ports = [];
    const used = new Set([Number(location.port)]);
    for (const item of state.instances) {
      used.add(item.sshPort);
      if (item.id !== v.id) { for (const p of item.ports || []) used.add(p.host); }
    }
    for (const entry of entries.children) {
      const from = entry.querySelector('[name=host]'), to = entry.querySelector('[name=guest]');
      const host = from.valueAsNumber, guest = to.valueAsNumber;
      if (used.has(host)) {
        formError('本机端口 ' + host + ' 已被占用或重复，请换一个端口。');
        from.focus();
        return;
      }
      used.add(host);
      ports.push({ host, guest });
    }
    send(
      apiVM(v),
      { cpus: cpu.valueAsNumber, memoryMiB: ram.valueAsNumber, network: mode.value, ports,
        ...(v.windows ? {windowsNIC: nic.value, driverImageId: driver.value} : {}),
      },
      '配置已保存，下次启动生效。',
      'PATCH',
    );
  }, { focus: cpu });
  const save = dialog.querySelector('[type=submit]');
  function acknowledge() {
    save.disabled = mode.value === 'nat' && !check.checked;
  }
  function setMode() {
    warning.hidden = mode.value !== 'nat';
    check.checked = false;
    check.required = !warning.hidden;
    acknowledge();
  }
  check.addEventListener('change', acknowledge);
  mode.addEventListener('change', setMode);
  setMode();
}

const backupScope = '本机冷备包含独立的系统盘副本和 SSH 身份，不依赖原始镜像，不含快照和数据云盘。';
function backupBlocked(b) {
  if (getVM(b.instanceId)) return '原云主机仍存在';
  if (state.instances.some((v) => v.name === b.instanceName)) return '原名称已被占用';
  return '';
}
function backups() {
  const rows = state.backups.map((b) => {
    const labels = { creating: '备份中', ready: '可用', restoring: '还原中', error: '失败' };
    const blocked = b.status === 'ready' ? backupBlocked(b) : '';
    const items = div('actions');
    if (b.status === 'ready') {
      items.append(
        enabled(mutate(button('restore-backup', '还原', 'refresh', 'btn compact', b.id)), !blocked, blocked),
      );
    }
    if (['ready', 'error'].includes(b.status)) {
      items.append(mutate(button('delete-backup', '删除', 'trash', 'btn compact danger', b.id)));
    }
    const owner = getVM(b.instanceId);
    return div(
      'row backup-row',
      div(
        'identity',
        div('glyph', icon('archive')),
        div(
          'row-title',
          el('strong', '', b.name),
          span('muted', date(b.createdAt) + ' · ' + bytes(b.usedBytes)),
        ),
      ),
      div(
        'row-title',
        owner ? link(hrefVM(owner), 'text-link', owner.name) : b.instanceName,
        span('muted', blocked || '来源云主机'),
      ),
      status(labels[b.status] || b.status, b.status),
      items,
      b.error ? div('inline-error', b.error) : null,
    );
  });
  return div(
    'page',
    div('line', title('本机备份'), mutate(button('backup', '新建备份', 'plus', 'btn primary'))),
    sub(backupScope),
    rows.length
      ? div('list', ...rows)
      : div('center no-match', icon('archive'), '暂无备份，请先关闭要备份的云主机。'),
    div(
      'network compact',
      icon('shield'),
      sub(
        '只有原云主机已删除且原名可用时才能还原。还原后保留原身份，云主机保持关机，网络恢复隔离，SSH 端口重新分配。',
      ),
    ),
  );
}
function newBackup(v) {
  const targets = state.instances.filter((item) => item.status === 'stopped' && !item.windows && !item.iso);
  if (!targets.length) {
    showForm(
      '请先关闭云主机',
      sub('请先关闭云镜像创建的主机。ISO 安装的系统暂不支持备份。'),
      '查看云主机',
      () => {
        dialog.close();
        location.hash = '#home';
      },
    );
    return;
  }
  const source = el('select');
  source.name = 'instanceId';
  for (const vm of targets) source.add(new Option(vm.name, vm.id));
  if (v) source.value = v.id;
  let index = state.backups.length + 1;
  while (state.backups.some((b) => b.name === '备份 ' + index)) index++;
  const name = textInput('name', '备份 ' + index);
  showForm(
    '备份系统盘',
    div(
      'form-content',
      field('已关机的云主机', source),
      field('备份名称', name, '支持中英文、数字、空格、点、短横线和下划线。'),
      sub(backupScope),
      note('备份只保存在当前宿主机，包含私有密钥。请保护好数据目录。'),
    ),
    '创建备份',
    () => {
      const origin = getVM(source.value);
      if (!origin || origin.windows || origin.iso || origin.status !== 'stopped') {
        formError('原云主机必须已关机。');
        return;
      }
      const value = name.value.trim();
      if (!/^[\p{L}\p{N}._ -]{1,40}$/u.test(value)) {
        formError('请输入有效的备份名称。');
        return;
      }
      if (state.backups.some((b) => b.name === value)) {
        formError('备份名称已存在。');
        return;
      }
      send(apiVM(origin) + '/backups', { name: value }, '已提交备份请求', 'POST', () => {
        location.hash = '#backups';
      });
    },
    { focus: name },
  );
}
function backupAction(action, id) {
  const backup = state.backups.find((b) => b.id === id);
  if (!backup) return;
  const path = '/api/backups/' + encoded(backup.id);
  if (action === 'delete-backup') {
    showForm(
      '删除「' + backup.name + '」？',
      sub('将永久删除该备份中的系统盘副本与 SSH 身份。其他备份和现有云主机不受影响。'),
      '永久删除',
      () => send(path, {}, '已删除备份', 'DELETE'),
      { danger: true },
    );
  } else if (backup.status === 'ready' && !backupBlocked(backup)) {
    showForm(
      '还原「' + backup.instanceName + '」？',
      div(
        'form-content',
        sub('使用「' + backup.name + '」还原原云主机及 SSH 身份。不会还原快照和数据云盘。'),
        note('还原后保持关机并使用隔离网络，原有端口映射将清空，SSH 端口重新分配。'),
      ),
      '确认还原',
      () => {
        const current = state.backups.find((b) => b.id === id);
        if (current?.status !== 'ready' || backupBlocked(current)) {
          formError('备份状态或原名称已变化，请刷新重试。');
          return;
        }
        send(path + '/restore', {}, '已提交还原请求');
      },
    );
  }
}

function installation(v) {
  return group(
    '系统安装',
    div(
      'installation',
      div(
        'line',
        sub(
          v.mediaAttached
            ? '请在「桌面」中完成安装，正常关机后永久卸载安装盘。'
            : '安装盘已卸载，下次开机将从系统盘启动。',
        ),
        v.mediaAttached &&
          enabled(
            vmButton(v, 'eject', '卸载安装盘', 'eject', 'btn compact'),
            v.status === 'stopped',
            '请先关机',
          ),
      ),
      v.windows &&
        (v.secureBoot === true
          ? div(
            'network compact',
            icon('shield'),
            div(
              '',
              el('strong', '', '已配置安全启动固件'),
              sub(windowsMode() + '这不代表系统已启用安全启动，也不保证游戏或反作弊组件兼容。'),
            ),
          )
          : div('network compact', icon('shield'), div('',note('旧配置不支持安全启动。原机和磁盘将保留，新建的虚拟机需要重新安装系统。'),
          getMedia(v.imageId) && !state.host.secureBootProblem && !state.host.windowsProblem && !state.host.secureBootPreparing ?
          button('create','使用原安装盘新建安全虚拟机','plus','btn compact',v.imageId) :
          link('#images','text-link','查看安全启动与安装盘',icon('arrow'))))),
      v.windows
        ? el(
          'small',
          '',
          'Windows 为实验性支持，不保证 3D 加速。请自备许可证。暂不支持快照、备份和额外数据云盘。',
        )
        : el('small', '', 'ISO 安装的系统暂不支持备份。'),
    ),
  );
}

// Keep the display mounted across inventory and host-resource polls. The viewer
// owns its canvas, WebSocket and input handling. The console owns all controls.
let remote = null;
function closeDesktop() {
  const active = remote;
  if (!active) return;
  remote = null;
  active.drop?.dispose();
  if (document.fullscreenElement === active.panel) document.exitFullscreen().catch(() => {});
  try {
    active.viewer?.disconnect();
  } catch { /* A failed handshake may not have a socket. */ }
}
function desktopTabBody(v) {
  const running = v.status === 'running';
  const screen = div('desktop-screen');
  screen.id = 'desktop-screen';
  const statusLine = status(running ? '正在连接' : vmLabel(v), running ? 'starting' : v.status);
  statusLine.id = 'desktop-status';
  statusLine.setAttribute('role', 'status');
  const cad = button('desktop-cad', 'Ctrl + Alt + Del', 'terminal', 'desktop-tool');
  cad.title = '向云主机发送 Ctrl + Alt + Del';
  cad.disabled = true;
  const reconnect = button('desktop-reconnect', '重连', 'refresh', 'desktop-tool');
  reconnect.disabled = !running;
  const disconnect = button('desktop-disconnect', '断开', 'stop', 'desktop-tool');
  disconnect.disabled = !running;
  const full = button('desktop-full', '全屏', 'full', 'desktop-tool');
  full.disabled = !running;
  const toolbar = div('desktop-toolbar', statusLine, div('desktop-controls', cad, reconnect, disconnect, full));
  const inactive = v.status === 'stopped'
    ? '启动云主机后即可连接桌面。'
    : v.status === 'error'
    ? '请先在概览检查启动错误。'
    : '云主机状态改变后，桌面将自动连接。';
  const label = span('screen-caption', running ? '正在连接图形控制台…' : inactive);
  const overlay = div('screen-cover', icon('auto'), label);
  const hint = v.iso
    ? (v.mediaAttached ? '请在桌面中安装系统，完成后关机并到概览卸载安装盘。' : '从系统盘启动。')
    : v.workstation
    ? '轻量 Linux 桌面适合日常使用，图形加速能力有限。'
    : '这是云主机的显示器，云镜像默认只提供命令行。';
  return div(
    'tab-body display-body',
    div(
      'desktop-panel',
      toolbar,
      v.windows && v.mediaAttached &&
        div(
          'windows-boot',
          icon('cd'),
          span(
            '',
            '看到 Press any key 时，点黑色画面再按空格。错过后可重启。' + (v.secureBoot ? windowsMode() : ''),
          ),
        ),
      v.workstation && setupPanel(v, 'desktop'),
      div('desktop-stage', screen, overlay),
    ),
    sub('点画面后，键盘和鼠标输入会发送给云主机。' + hint),
  );
}
function mountDesktop(v) {
  const panel = qs('.desktop-panel'), screen = qs('#desktop-screen'), badge = qs('#desktop-status');
  const fullscreen = qs('[data-action=desktop-full]'), cad = qs('[data-action=desktop-cad]');
  const retry = qs('[data-action=desktop-reconnect]'), disconnect = qs('[data-action=desktop-disconnect]');
  const cover = panel.querySelector('.screen-cover'), caption = panel.querySelector('.screen-caption');
  const active = {
    id: v.id, name: v.name, createdAt: v.createdAt, peer: !!state.remote, host: state.host.name,
    csrf: state.csrf, panel, viewer: null, disconnected: false,
  };
  remote = active;
  active.drop = desktopDrop(active);
  function report(message, online) {
    if (active !== remote || active.disconnected) return;
    active.drop.online(!!online);
    const text = String(message || (online ? '显示器已连接' : '连接已断开'));
    const pending = !online && /正在|连接中|重试中|等待|握手/.test(text);
    badge.textContent = online
      ? (v.workstation ? '显示器已连接' : '已连接')
      : pending
      ? '连接中'
      : text === '已断开'
      ? '已断开'
      : '连接中断';
    badge.title = text;
    badge.className = 'status ' +
      (online ? 'running' : pending ? 'starting' : text === '已断开' ? '' : 'error');
    cover.hidden = !!online;
    caption.textContent = text;
    cad.disabled = !online;
    disconnect.disabled = !online && !pending;
    retry.disabled = false;
  }
  function open() {
    active.disconnected = false;
    report('正在连接图形控制台…', false);
    try {
      if (typeof globalThis.attachDesktop !== 'function') {
        report('桌面组件未能加载，请刷新页面后重试。', false);
        return;
      }
      if (active.viewer) {
        active.viewer.reconnect();
        return;
      }
      active.viewer = globalThis.attachDesktop(screen, {
        id: v.id,
        request: () => {
          if (remote !== active || active.disconnected) return Promise.reject(new Error('桌面会话已结束'));
          return api(apiVM(v) + '/desktop', {}, 'POST');
        },
        onStatus: report,
      });
    } catch {
      report('桌面暂不可用，请重连。', false);
    }
  }
  retry.addEventListener('click', open);
  disconnect.addEventListener('click', () => {
    report('已断开', false);
    active.disconnected = true;
    active.viewer?.disconnect();
    caption.textContent = '已断开桌面连接。云主机仍在运行，点「重连」继续。';
  });
  cad.addEventListener('click', () => {
    try {
      active.viewer?.sendCAD();
      screen.querySelector('canvas')?.focus({ preventScroll: true });
    } catch {
      report('组合键发送失败，请重新连接。', false);
    }
  });
  fullscreen.addEventListener('click', async () => {
    try {
      if (document.fullscreenElement === panel) await document.exitFullscreen();
      else await panel.requestFullscreen();
    } catch {
      toast('此浏览器无法切换全屏，请检查权限。', true);
    }
  });
  open();
}
document.addEventListener('fullscreenchange', () => {
  if (!remote) return;
  const full = document.fullscreenElement === remote.panel;
  const button = remote.panel.querySelector('[data-action=desktop-full]');
  button.replaceChildren(icon(full ? 'min' : 'full'), full ? '退出全屏' : '全屏');
  if (full) remote.panel.querySelector('canvas')?.focus({ preventScroll: true });
});
globalThis.addEventListener('pagehide', closeDesktop);
globalThis.addEventListener('pageshow', (e) => {
  if (e.persisted) {
    viewKey = null;
    refresh();
  }
});


// Capture native file drags before the viewer handles canvas input. Dropping
// beside the display must not navigate away from the console or upload a file.
function fileDrag(event) {
  const data = event.dataTransfer;
  return data && (Array.from(data.types || []).includes('Files') || data.files?.length);
}
for (const kind of ['dragover','drop']) {
  document.addEventListener(kind, event => {
    if (route().tab === 'desktop' && fileDrag(event)) event.preventDefault();
  }, true);
}

function desktopDrop(active) {
  const {panel, id, createdAt, peer, host} = active;
  const path = '/api/instances/' + encoded(id) + '/drop';
  const limit = 2 * 1024 ** 3;
  const stage = panel.querySelector('.desktop-stage');
  const target = el('strong');
  const tip = span('');
  const overlay = div('drop-overlay',div('drop-target',icon('upload'),target,tip));
  overlay.hidden = true;
  stage.append(overlay);

  const choose = button('drop-pick','选择文件','plus','desktop-tool drop-choice');
  const cancel = button('drop-cancel','取消',null,'desktop-tool');
  const confirm = button('drop-confirm','确认发送到远端','upload','desktop-tool drop-choice');
  const eject = button('drop-eject','弹出','eject','desktop-tool drop-choice');
  const title = el('strong');
  const info = span('');
  const names = el('ul','drop-files');
  names.tabIndex = 0;
  names.setAttribute('aria-label','即将发送的文件');
  const meter = el('progress');
  meter.setAttribute('aria-label','文件上传进度');
  const message = div('drop-message',title,info);
  message.setAttribute('role','status');
  const bar = div('desktop-dropbar',icon('usb'),div('drop-copy',message,names,meter),
    div('drop-actions',choose,cancel,confirm,eject));
  bar.setAttribute('role','group');
  bar.setAttribute('aria-label','传送文件');
  panel.append(bar);

  let online = false, op = null, notice = '', failed = false, picker, last = '', hideTimer;
  function current() {
    const r = route(), v = getVM(id);
    return remote === active && panel.isConnected && r.page === 'vm' && r.id === id && r.tab === 'desktop' &&
      state?.host.name === host && !!state.remote === peer && !!active.csrf && active.csrf === state.csrf &&
      connected && !loggedOut && !!accessToken && online && v?.status === 'running' && graphical(v) &&
      !!createdAt && createdAt === v.createdAt;
  }
  function blocked() {
    if (!current()) return '请等待桌面连接就绪。';
    if (op || actionBusy) return '请先完成当前操作。';
    if (getVM(id)?.dropAttached) return '请先弹出 MEADOWDROP，再发送新文件。';
    return '';
  }
  function hideOverlay() {
    clearTimeout(hideTimer);
    overlay.hidden = true;
  }
  function resetPicker() {
    picker?.remove();
    const input = el('input');
    input.type = 'file';
    input.multiple = true;
    input.hidden = true;
    input.setAttribute('aria-label','选择要传送的文件');
    input.onchange = () => {
      if (picker !== input) return;
      const files = Array.from(input.files);
      input.value = '';
      if (files.length) begin(files);
    };
    picker = input;
    bar.append(picker);
  }
  function paint() {
    if (remote !== active) return;
    const v = getVM(id), attached = !!v?.dropAttached;
    const ready = current();
    const phase = op?.phase;
    const key = JSON.stringify([phase,attached,v?.dropBytes,v?.dropCount,ready,actionBusy,notice,failed]);
    if (last === key) return;
    last = key;
    bar.dataset.phase = phase || (attached ? 'attached' : failed ? 'error' : 'idle');
    bar.classList.toggle('drop-failed',failed);
    choose.hidden = !!op || attached;
    choose.disabled = !!blocked();
    confirm.hidden = phase !== 'confirm';
    cancel.hidden = !['confirm','upload','reading'].includes(phase);
    eject.hidden = !!op || !attached;
    eject.disabled = !ready || actionBusy;
    meter.hidden = phase !== 'upload';
    names.hidden = phase !== 'confirm';
    names.replaceChildren();
    const guestHint = v?.windows ? '在 Windows「此电脑」中打开' : '在 Linux 文件管理器中打开';
    if (phase === 'confirm') {
      title.textContent = '发送到远端「' + host + '」的「' + v.name + '」？';
      info.textContent = op.files.length + ' 个文件 · ' + bytes(op.total) + '。远端宿主机将收到文件内容，请确认目标可信。';
      names.append(...op.files.map(f => el('li','',f.name)));
    } else if (phase === 'upload') {
      title.textContent = '正在发送 ' + op.files.length + ' 个文件 · 离开桌面将中断传输';
      info.textContent = '准备传输 · ' + bytes(op.total);
      meter.max = Math.max(1,op.total);
      meter.value = 0;
    } else if (phase) {
      title.textContent = {reading:'正在检查文件…', eject:'正在弹出 MEADOWDROP…', sync:'正在核对 USB 状态…'}[phase];
      info.textContent = '目标 · ' + v.name;
    } else if (attached) {
      title.textContent = 'MEADOWDROP · 只读 USB · ' + (v.dropCount || 0) + ' 个文件 · ' + bytes(v.dropBytes ?? 0);
      info.textContent = notice || guestHint + ' MEADOWDROP，复制完成后再弹出。';
    } else {
      title.textContent = notice || '把文件拖到画面，或选择文件';
      info.textContent = !createdAt ? '无法核对云主机身份，请刷新后重试。' : ready
        ? (peer ? '发送至远端前会请你确认。' : '') + '只读 USB · 最多 32 个文件，共 2 GiB'
        : '桌面连接就绪后可传送文件。';
    }
  }
  function stop(text = '', bad = false) {
    const previous = op;
    op = null;
    previous?.xhr?.abort();
    notice = text;
    failed = bad;
    paint();
  }
  function sync() {
    if (!current()) {
      hideOverlay();
      if (op) stop('连接已变化，请检查 USB 状态。',true);
    } else if (getVM(id).dropAttached && ['confirm','reading'].includes(op?.phase)) {
      stop();
    } else if (getVM(id).dropAttached && bar.dataset.phase !== 'attached' && !op) {
      notice = '';
      failed = false;
    }
    paint();
  }
  async function checkReceipt(task, expect) {
    task.phase = 'sync';
    paint();
    if (pollTask) await pollTask;
    if (task !== op) return;
    await refresh();
    if (task !== op) return;
    if (!!getVM(id)?.dropAttached !== expect) stop('尚未核对到 USB 变化，请刷新检查。',true);
    else stop(expect ? '' : '已弹出 MEADOWDROP');
  }
  async function remove() {
    if (!current() || op || actionBusy || !getVM(id).dropAttached) return;
    const task = op = {phase:'eject'};
    notice = '';
    failed = false;
    paint();
    try {
      const result = await api(path,{instanceId:id},'DELETE');
      if (op !== task) return;
      if (!result.ok) throw new Error('未收到弹出确认，请刷新检查。');
      await checkReceipt(task,false);
    } catch (e) {
      if (op === task) stop(e.message,true);
    }
  }

  function upload(task) {
    if (op !== task) return;
    if (!current() || getVM(id).dropAttached || actionBusy) return stop('目标状态已变化，请重新选择文件。',true);
    task.phase = 'upload';
    paint();
    if (document.fullscreenElement !== panel) bar.scrollIntoView({block:'nearest'});
    try {
      const files = task.files.map(f => ({name:f.name,size:f.size}));
      const header = new TextEncoder().encode(JSON.stringify({files,instanceId:id,createdAt}) + '\n');
      // Blob references the native files. Never buffer the whole transfer in JS.
      const data = new Blob([header,...task.files], {type:'application/octet-stream'});
      const req = task.xhr = new XMLHttpRequest();
      req.open('POST',path);
      req.setRequestHeader('Content-Type','application/octet-stream');
      req.setRequestHeader('Authorization','Bearer ' + accessToken);
      req.setRequestHeader('X-MeadowVM-CSRF',active.csrf);
      req.responseType = 'json';
      req.timeout = 30 * 60 * 1000;
      req.upload.onprogress = event => {
        if (task !== op || task.phase !== 'upload') return;
        const sent = Math.max(0,event.loaded - header.length);
        meter.value = event.loaded >= data.size ? meter.max : sent;
        info.textContent = event.loaded >= data.size
          ? '已上传，正在连接只读 USB…' : bytes(sent) + ' / ' + bytes(task.total);
      };
      req.onloadend = () => {
        if (task !== op) return;
        if (req.status === 401) return logout();
        if (req.status === 200 && req.response?.ok === true) {
          checkReceipt(task,true);
        } else {
          stop(req.response?.error || '传输未完成，请检查连接和 USB 状态。',true);
          refresh();
        }
      };
      req.send(data);
    } catch {
      stop('无法读取或发送文件，请重新选择。',true);
    }
  }
  function fileError(files) {
    if (!files.length || files.some(f => f.webkitRelativePath)) return '请拖入文件，暂不支持文件夹。';
    if (files.length > 32) return '一次最多发送 32 个文件。';
    if (files.reduce((n,f)=>n+f.size,0) > limit) return '文件合计超过 2 GiB，请分批发送。';
    const seen = new Set();
    for (const {name} of files) {
      const stem = name.split('.',1)[0].trim();
      if (!name || name.length > 255 || name.trim() !== name || name.endsWith('.') ||
          /[<>:"/\\|?*\p{Cc}\p{Cf}\p{Zl}\p{Zp}\uFDD0-\uFDEF\uFFFE\uFFFF]/u.test(name) ||
          /^(con|prn|aux|nul|clock\$|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³])$/i.test(stem) ||
          /^autorun\s*\.\s*inf$/i.test(name)) {
        return '包含不支持的文件名，请先重命名。';
      }
      const key = name.normalize('NFC').toUpperCase();
      if (seen.has(key)) return '存在同名文件，请重命名后再发送。';
      seen.add(key);
    }
    return '';
  }
  async function begin(files) {
    if (blocked()) return;
    const reason = fileError(files);
    if (reason) return stop(reason,true);
    notice = '';
    failed = false;
    const task = op = {files, total:files.reduce((n,f)=>n+f.size,0), phase:'reading'};
    paint();
    try {
      // Some browsers expose a directory as an unreadable zero-byte File.
      await Promise.all(files.map(f => f.slice(0,1).arrayBuffer()));
    } catch {
      if (task === op) stop('无法读取文件。请检查权限，并只选择文件。',true);
      return;
    }
    if (task !== op) return;
    if (!peer) return upload(task);
    task.phase = 'confirm';
    paint();
    if (document.fullscreenElement !== panel) bar.scrollIntoView({block:'nearest'});
    cancel.focus({preventScroll:true});
  }
  choose.onclick = () => { if (!blocked()) picker.click(); };
  cancel.onclick = () => {
    const sent = !!op?.xhr;
    stop(sent ? '已取消传输，请检查 USB 状态。' : '已取消发送');
    if (sent) refresh();
    choose.focus({preventScroll:true});
  };
  confirm.onclick = () => { if (op?.phase === 'confirm') upload(op); };
  eject.onclick = remove;
  const drag = event => {
    if (!fileDrag(event)) return;
    event.preventDefault();
    event.stopPropagation();
    const reason = blocked();
    if (!reason && failed) {
      failed = false;
      notice = '';
      paint();
    }
    const name = peer ? host + ' / ' + active.name : active.name;
    target.textContent = reason || (peer ? '松开后确认发送至远端「' : '松开发送至「') + name + '」';
    tip.textContent = reason ? '当前不会发送文件' : '只读 USB · 不会自动运行或写入桌面';
    overlay.hidden = false;
    event.dataTransfer.dropEffect = reason ? 'none' : 'copy';
    clearTimeout(hideTimer);
    hideTimer = setTimeout(hideOverlay,1400);
  };
  panel.addEventListener('dragenter',drag,true);
  panel.addEventListener('dragover',drag,true);
  panel.addEventListener('dragleave',event => {
    if (!panel.contains(event.relatedTarget)) hideOverlay();
  },true);
  panel.addEventListener('drop',event => {
    if (!fileDrag(event)) return;
    event.preventDefault();
    event.stopPropagation();
    hideOverlay();
    if (blocked()) return;
    const items = Array.from(event.dataTransfer.items || []).filter(item=>item.kind==='file');
    const files = Array.from(event.dataTransfer.files);
    if (items.some(item=>item.webkitGetAsEntry?.()?.isDirectory) || (items.length && items.length !== files.length)) {
      stop('请拖入文件，暂不支持文件夹。',true);
      return;
    }
    begin(files);
  },true);
  resetPicker();
  return {
    sync,
    online(value) {
      if (online && !value) resetPicker();
      online = value;
      sync();
    },
    dispose() {
      hideOverlay();
      stop();
      picker.remove();
    },
  };
}

function mediaLibrary() {
  const picker = el('input');
  picker.type = 'file';
  picker.accept = '.iso,application/x-iso9660-image';
  picker.hidden = true;
  const choose = button('pick-media', '选择 ISO 文件', 'plus', 'btn compact');
  choose.addEventListener('click', () => picker.click());
  picker.addEventListener('change', () => {
    selectMedia(picker.files[0]);
    picker.value = '';
  });
  const drop = div(
    'media-drop',
    div(
      'identity',
      div('glyph', icon('cd')),
      div('row-title', el('strong', '', '拖入 ISO 安装盘'), span('muted', '仅导入本机 · 最大 12 GiB')),
    ),
    choose,
    picker,
  );
  drop.addEventListener('dragover', (e) => {
    e.preventDefault();
    drop.classList.add('drag-over');
    e.dataTransfer.dropEffect = 'copy';
  });
  drop.addEventListener('dragleave', (e) => {
    if (!drop.contains(e.relatedTarget)) drop.classList.remove('drag-over');
  });
  drop.addEventListener('drop', (e) => {
    e.preventDefault();
    drop.classList.remove('drag-over');
    if (e.dataTransfer.files.length !== 1) {
      toast('请一次选择一个 ISO 文件。', true);
      return;
    }
    selectMedia(e.dataTransfer.files[0]);
  });
  const items = state.media.map((i) => {
    const used = state.instances.some((v) => (v.imageId === i.id && v.mediaAttached) || v.driverImageId === i.id);
    const checksum = el('details', 'checksum', el('summary', '', 'SHA-256'), el('code', '', i.sha256 || '—'));
    return div(
      'row media-row',
      div(
        'identity',
        div('glyph', icon('cd')),
        div(
          'row-title',
          el('strong', '', i.name),
          span('muted', [i.id === netkvmID ? '只读网卡驱动' : i.windows ? 'Windows · 实验性' : 'ISO', i.arch, bytes(i.size)].join(' · ')),
          checksum,
        ),
      ),
      div(
        'actions',
        i.id !== netkvmID && enabled(
          button('create', '安装系统', 'auto', 'btn compact', i.id),
          !state.host.problem && !actionBusy && !(i.windows && windowsBlock()),
          i.windows ? windowsBlock() : '请检查宿主机',
        ),
        enabled(
          mutate(button('delete-media', '删除', 'trash', 'btn compact danger', i.id)),
          !used,
          '请先卸载安装盘或驱动盘',
        ),
      ),
    );
  });
  const microsoft = state.host.arch === 'arm64'
    ? official('https://www.microsoft.com/software-download/windows11arm64', '微软官方 Windows 11 Arm64')
    : state.host.arch === 'amd64'
    ? official('https://www.microsoft.com/software-download/windows11', '微软官方 Windows 11 x64')
    : null;
  const cli = el(
    'details',
    'import-cli',
    el('summary', '', '也可以用命令行导入'),
    command('meadowvm import /path/to/installer.iso'),
    sub('Windows 安装盘在命令末尾加 --windows。'),
  );
  return el(
    'section',
    'iso-library',
    el('h3', '', 'Windows 与 ISO 安装盘'),
    sub('请自备 ' + state.host.arch + ' 架构的安装盘，导入后在「桌面」中手动安装系统。'),
    drop,
    windowsMode() && note(windowsMode()),
    state.host.windowsProblem && note('Windows 依赖未就绪。' + state.host.windowsProblem),
    secureBootCard(),
    driverCard(),
    items.length ? div('list', ...items) : null,
    cli,
    div(
      'network compact',
      icon('alert'),
      div(
        '',
        sub('Windows 支持仍在实验中，不保证 3D 加速。请自行准备合法安装介质和许可证。'),
        microsoft,
      ),
    ),
  );
}
function selectMedia(file, vm = null, image = null) {
  if (!file || actionBusy || dialog.open) return;
  if (vm && (vm.status !== 'stopped' || vm.payloadBytes > 0 || !vm.desktop)) return;
  if (image && (!usableImage(image.id) || imageInFlight(image) || file.size !== image.size)) {
    toast('请选择指定版本的完整 QCOW2 文件，长度应为 ' + format(image.size) + ' 字节。', true);
    return;
  }
  const valid = image ? true : vm ? /\.zip$/i.test(file.name) : /\.iso$/i.test(file.name);
  if (!valid || !file.size || (!image && file.size > (vm ? 2 : 12) * 1024 ** 3)) {
    toast(vm ? '请选择不超过 2 GiB 的有效 .zip 文件。' : '请选择不超过 12 GiB 的有效 .iso 文件。', true);
    return;
  }
  const win = el('input');
  win.type = 'checkbox';
  win.name = 'windows';
  win.checked = /(windows|win(?:10|11|server))/i.test(file.name);
  const progress = el('progress');
  progress.max = file.size;
  progress.value = 0;
  progress.setAttribute('aria-label', '导入进度');
  const info = span('muted', '准备导入');
  const meter = div('progress', info, progress);
  meter.hidden = true;
  const windowsHelp = note(
    windowsMode() + '请使用与本机架构相同的 Windows ISO。兼容性为实验性，不提供许可证或 3D 加速保证。',
  );
  windowsHelp.hidden = !win.checked;
  win.onchange = () => {
    windowsHelp.hidden = !win.checked;
  };
  const content = div(
    'form-content',
    div(
      'identity',
      div('glyph', icon('cd')),
      div('row-title', el('strong', '', file.name), span('muted', bytes(file.size))),
    ),
    image
      ? sub('将导入 ' + image.name + '。服务会严格校验文件长度和预置 SHA-256，不匹配时不使用该文件。')
      : vm
      ? sub('将为「' + vm.name + '」挂载只读光盘。开机后，从 MEADOW 复制 BUILD.ZIP 到系统盘，解压后手动运行。')
      : sub('确认安装盘适用于 ' + state.host.arch + '。文件只写入运行 MeadowVM 的本机。'),
    !vm && !image && el('label', 'consent', win, '这是 Windows 安装盘'),
    !vm && !image && windowsHelp,
    meter,
  );
  showForm(
    image ? '导入本地镜像' : vm ? '挂载游戏测试包' : '导入 ISO',
    content,
    vm ? '挂载到主机' : '导入到本机',
    () => {
      if (vm && (getVM(vm.id)?.status !== 'stopped' || getVM(vm.id)?.payloadBytes > 0)) {
        formError('请先关机并移除原测试包。');
        return;
      }
      if (!state?.csrf || !connected) {
        formError('等待服务恢复连接后重试。');
        return;
      }
      const req = new XMLHttpRequest();
      const submit = dialog.querySelector('[type=submit]'),
        cancel = dialog.querySelector('.modal-foot [data-action=cancel]');
      const close = dialog.querySelector('.modal-head [data-action=cancel]');
      const requestPath = image
        ? '/api/images/' + encoded(image.id) + '/import'
        : vm
        ? apiVM(vm) + '/payload'
        : '/api/media?name=' + encoded(file.name) + '&windows=' + String(win.checked);
      req.open('POST', requestPath);
      req.setRequestHeader('Content-Type', 'application/octet-stream');
      req.setRequestHeader('Authorization', 'Bearer ' + accessToken);
      req.setRequestHeader('X-MeadowVM-CSRF', state.csrf);
      req.responseType = 'json';
      formError('');
      actionBusy = true;
      submit.disabled = true;
      win.disabled = true;
      close.disabled = true;
      cancel.textContent = '取消导入';
      cancel.onclick = (e) => {
        e.stopPropagation();
        req.abort();
      };
      meter.hidden = false;
      req.upload.onprogress = (e) => {
        progress.value = e.loaded;
        info.textContent = e.loaded >= file.size
          ? '正在校验并保存…'
          : '导入中 · ' + bytes(e.loaded) + ' / ' + bytes(file.size);
      };
      req.onloadend = async () => {
        actionBusy = false;
        if (req.status === 401) {
          logout();
          return;
        }
        if (!dialog.open) return;
        if (req.status >= 200 && req.status < 300 && ((vm || image) ? req.response?.ok : req.response?.id)) {
          dialog.close();
          toast(
            image
              ? '已提交镜像文件，请查看校验结果。'
              : vm
              ? '已挂载测试包。开机后查看 MEADOW 光盘。'
              : '已导入本机，选择「安装系统」继续。',
          );
          if (pollTask) await pollTask;
          await refresh();
          return;
        }
        win.disabled = false;
        submit.disabled = false;
        close.disabled = false;
        cancel.textContent = '取消';
        cancel.onclick = null;
        meter.hidden = true;
        progress.value = 0;
        formError(
          req.response?.error ||
            (req.status ? '导入失败（HTTP ' + req.status + '）' : '导入已取消或本机连接中断。'),
        );
      };
      req.send(file);
    },
    { focus: vm || image ? null : win },
  );
}
function gamePayload(v) {
  const attached = v.payloadBytes > 0;
  const picker = el('input');
  picker.type = 'file';
  picker.accept = '.zip,application/zip';
  picker.hidden = true;
  const action = vmButton(
    v,
    attached ? 'remove-payload' : 'pick-payload',
    attached ? '移除测试包' : '选择 ZIP',
    attached ? 'trash' : 'plus',
    attached ? 'btn compact danger' : 'btn compact',
  );
  if (!attached) {
    picker.onchange = () => {
      selectMedia(picker.files[0], v);
      picker.value = '';
    };
    action.onclick = () => picker.click();
  }
  const status = attached ? '已挂载 · ' + bytes(v.payloadBytes) : '可挂载最大 2 GiB 的 ZIP 文件。';
  const help = v.status !== 'stopped'
    ? '请先关机再更换或移除测试包。'
    : attached
    ? '如需换包，请先移除当前测试包。'
    : '光盘只读，不会自动执行。';
  return group(
    '游戏测试包',
    div(
      'game-payload',
      div(
        'line',
        span('muted', status),
        enabled(action, v.status === 'stopped', '请先关机'),
        !attached && picker,
      ),
      sub('开机后，从 MEADOW 光盘复制 BUILD.ZIP，解压后手动运行。' + help),
    ),
  );
}
function deleteMedia(id) {
  const item = getMedia(id);
  if (!item) return;
  showForm(
    '删除「' + item.name + '」？',
    sub('将删除镜像库中的 ISO 副本，不会删除最初选择的文件。'),
    '删除安装盘',
    () => send('/api/media/' + encoded(id), {}, '已删除安装盘', 'DELETE'),
    { danger: true },
  );
}
start().finally(() => setTimeout(poll, 2200));
