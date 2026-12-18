'use strict';

// The list is a local inventory. Only an explicit add, refresh or open may use SSH.
// Remote controllers must not be used as a second hop, even after navigation.
globalThis.Fleet = (() => {
  const base = '/api/hosts';
  let root, hosts, issue = '', loading = false, inHost = false, remoteView = false;
  let serial = 0, pending = null;
  const expanded = new Set();
  const allowed = () => !loggedOut && connected && !remoteView && !state?.remote && !!state?.csrf;
  const hostPath = h => base + '/' + encoded(h.id);
  const destination = h => h.user + '@' + (h.address.includes(':') ? '[' + h.address + ']' : h.address) + ':' + h.port;

  function context() {
    const banner = qs('#remote-context');
    banner.hidden = !remoteView;
    const text = remoteView ? '远端控制台 · ' + (state?.host.name || '宿主机') + '　当前操作在远端执行' : '';
    if (banner.textContent !== text) banner.textContent = text;
  }
  function sync(page) {
    if (state?.remote) remoteView = true;
    context();
    if (page !== 'host') {
      inHost = false;
      root = null;
    }
  }
  function clear() {
    serial++;
    pending?.tab?.close();
    pending = root = hosts = null;
    loading = inHost = remoteView = false;
    issue = '';
    expanded.clear();
    context();
  }
  function action(kind, label, glyph, fn, cls = 'btn compact') {
    const b = button('fleet-' + kind, label, glyph, cls);
    b.disabled = !!pending || actionBusy || !allowed() || loading;
    b.addEventListener('click', () => {
      if (b.isConnected && !b.disabled && !pending && !actionBusy && allowed() && !loading) fn();
    });
    return b;
  }
  async function reload() {
    if (!inHost || !allowed() || pending || loading || actionBusy) return;
    const request = ++serial;
    loading = true;
    issue = '';
    paint();
    try {
      const result = await api(base);
      if (request !== serial || loggedOut) return;
      if (result.remote) {
        remoteView = true;
        hosts = [];
        context();
      } else {
        if (!Array.isArray(result.hosts)) throw new Error('没有收到宿主机列表。');
        hosts = result.hosts;
      }
    } catch (error) {
      if (request === serial) issue = error.message;
    } finally {
      if (request === serial) {
        loading = false;
        paint();
      }
    }
  }
  function save(h) {
    hosts = [h, ...(hosts || []).filter(previous => previous.id !== h.id)];
    issue = '';
    paint();
  }
  function register() {
    const label = textInput('label', '');
    label.maxLength = 48;
    label.placeholder = '例如，工作室服务器';
    const address = textInput('address', '');
    address.maxLength = 253;
    address.placeholder = 'IP 地址或完整域名';
    const user = textInput('user', '');
    user.maxLength = 63;
    user.placeholder = '普通用户，不能使用 root';
    const port = numeric('port', 22, 1, 65535);
    const intro = div('fleet-setup',
      el('strong', '', '连接前请确认'),
      el('ol', '',
        el('li', '', '远端用户已在 ', el('code', '', '~/.local/bin'), ' 安装同版本 MeadowVM，并运行过 ', el('code', '', 'meadowvm up'), ' 启动服务。'),
        el('li', '', '在本机终端用相同地址、端口和用户完成过 SSH 登录，并核对过主机指纹。'),
        el('li', '', '使用默认 SSH 密钥或 SSH 代理。不会读取 SSH 配置中的别名，也无需在这里输入密码。')));
    showForm('添加远端宿主机', div('form-content', intro,
      field('显示名称', label), field('主机地址', address, '只填 IP 或域名，不带 ssh://、用户名或端口。'),
      div('fleet-fields', field('SSH 用户', user), field('端口', port)),
      sub('连接成功后才会在本机保存这条记录。')), '验证并添加', () => {
      if (!allowed() || loading || pending) return;
      const item = {label: label.value.trim(), address: address.value.trim(), user: user.value.trim(), port: port.valueAsNumber};
      if (!item.label || !item.address || !item.user) return formError('请填写显示名称、地址和 SSH 用户。');
      if (!/^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,47}$/u.test(item.label)) {
        label.focus();
        return formError('名称请用文字或数字开头，可包含空格、点、短横线和下划线。');
      }
      if (!/^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$/.test(item.user) || /^root$/i.test(item.user)) {
        user.focus();
        return formError('请输入远端运行 MeadowVM 的普通 SSH 用户名，不能使用 root。');
      }
      if (/[\s/@?#\\]/.test(item.address) || item.address.startsWith('-') ||
          (item.address.includes(':') && !item.address.includes('::') && item.address.split(':').length !== 8)) {
        address.focus();
        return formError('请只填写 IP 或域名，端口请单独填写。');
      }
      send(base, item, '远端宿主机已添加', 'POST', save);
    }, {focus: label});
  }
  function forget(h) {
    showForm('取消纳管「' + h.label + '」？', div('form-content',
      el('code', 'fleet-address', destination(h)),
      sub('仅删除本机保存的连接记录，并断开这条控制台连接。远端 MeadowVM 服务、云主机和磁盘都会保留。')),
      '取消纳管', () => {
        if (!allowed() || loading || pending) return;
        send(hostPath(h), {}, '已移除本机的连接记录', 'DELETE', () => {
          hosts = hosts.filter(old => old.id !== h.id);
          expanded.delete(h.id);
          paint();
        });
      }, {danger: true});
  }
  // Never store, log or insert the one-use URL into the DOM. Also bind a
  // requested desktop to the matching response so a different VM cannot open.
  function validTarget(url, id) {
    if (typeof url !== 'string') return false;
    const match = /^http:\/\/127\.0\.0\.1:([1-9]\d{0,4})\/#token=[a-f0-9]{64}(?:&desktop=(v-[a-f0-9]{12}))?$/.exec(url);
    return !!match && match[0] === url && +match[1] >= 1024 && +match[1] <= 65535 &&
      match[1] !== (location.port || '80') && match[2] === id;
  }
  async function run(h, type, id) {
    if (!allowed() || pending || !hosts?.includes(h)) return;
    const opening = type === 'open';
    const task = {type, key: h.id, id};
    pending = task;
    let handedOff = false;
    try {
      if (opening) {
        task.tab = window.open('about:blank', '_blank');
        if (!task.tab) throw new Error('浏览器拦截了新标签页，请允许弹出窗口后重试。');
        task.tab.opener = null;
        task.tab.document.title = '正在连接远端 · MeadowVM';
        task.tab.document.body.textContent = '正在连接远端控制台…';
      }
      paint();
      let result;
      try {
        result = await api(hostPath(h) + '/' + type, id ? {instanceId: id} : {}, 'POST', 45000);
      } catch (error) {
        // An open response may contain a ticket. Never echo it, even on error.
        if (opening) throw new Error('连接未成功。请刷新这台宿主机，检查 SSH 和远端 MeadowVM。');
        throw error;
      }
      if (pending !== task || !allowed()) return;
      if (opening) {
        if (!validTarget(result.url, id)) throw new Error('远端控制台链接无效，已阻止打开。');
        if (task.tab.closed || task.tab.location.href !== 'about:blank') return;
        task.tab.location.replace(result.url);
        handedOff = true;
      } else {
        if (result.id !== h.id) throw new Error('返回的宿主机与所选记录不一致，请重新加载列表。');
        hosts = hosts.map(old => old.id === h.id ? result : old);
        issue = '';
        toast(result.online ? '已更新远端状态' : '未连接到远端，请检查连接信息。', !result.online);
      }
    } catch (error) {
      if (pending === task && !loggedOut) toast(error.message, true);
    } finally {
      if (!handedOff) task.tab?.close();
      if (pending === task) {
        pending = null;
        paint();
      }
    }
  }
  function summary(h) {
    const list = h.instances || [];
    const machines = el('details', 'fleet-machines');
    machines.open = expanded.has(h.id);
    machines.addEventListener('toggle', () => {
      if (!machines.isConnected) return;
      if (machines.open) expanded.add(h.id);
      else expanded.delete(h.id);
    });
    const running = list.filter(v => v.status === 'running').length;
    machines.append(el('summary', '', '云主机 ' + list.length + ' 台 · ' + running + ' 台运行中'));
    for (const v of list) {
      const desktop = h.online && v.desktop && v.status === 'running' && /^v-[a-f0-9]{12}$/.test(v.id);
      const row = div('fleet-vm',
        div('row-title', el('strong', '', v.name), span('muted', [
          v.cpus + ' 核', mem(v.memoryMiB), gib(v.diskGiB) + ' 系统盘', v.network === 'nat' ? 'NAT' : '隔离',
        ].join(' · '))),
        vmStatus({...v, ready: true}),
        desktop && action('desktop', pending?.id === v.id ? '连接中…' : '打开桌面', 'auto', () => run(h, 'open', v.id)));
      row.dataset.instance = v.id;
      machines.append(row);
    }
    return div('fleet-snapshot',
      div('fleet-specs', ...[
        [os(h.os), h.arch, h.accelerator && accel(h.accelerator)].filter(Boolean).join(' · '),
        h.cpus && (h.cpus + ' 核'), h.memoryMiB && (mem(h.memoryMiB) + ' 内存'),
        h.freeDiskGiB != null && (gib(h.freeDiskGiB) + ' 可用'), h.version && ('v' + h.version.replace(/^v/, '')),
      ].filter(Boolean).map(value => span('', value))),
      list.length ? machines : sub('暂无云主机'));
  }
  function row(h) {
    const job = pending?.key === h.id ? pending : null;
    const unchecked = !h.online && !h.checkedAt && !h.error;
    const last = unchecked ? '点「刷新」查看资源和云主机' : '上次检查 ' + date(h.checkedAt);
    const badge = unchecked ? status('待检查', '') : status(h.online ? '上次在线' : '连接失败', h.online ? 'ready' : 'error');
    const card = el('article', 'fleet-card',
      div('line', div('row-title',
        div('fleet-label', el('h3', '', h.label),
          job?.type === 'refresh' ? status('正在刷新', 'starting') : badge),
        el('code', 'fleet-address', destination(h))),
        div('actions', action('open', job?.type === 'open' && !job.id ? '连接中…' : '打开控制台', 'arrow', () => run(h, 'open')),
          action('refresh', '刷新', 'refresh', () => run(h, 'refresh')))),
      !unchecked && !h.online && div('inline-error', h.error || '请检查 SSH 连接和远端服务，再点「刷新」。'),
      (h.online || h.version || h.instances?.length) ? summary(h) : null,
      div('line fleet-foot', span('muted', last),
        action('forget', '取消纳管', null, () => forget(h), 'text-link')));
    card.dataset.host = h.id;
    return card;
  }
  function paint() {
    if (!root) return;
    if (remoteView) {
      root.replaceChildren(el('h3', '', '当前是远端控制台'),
        sub('请返回原来的本机控制台添加或管理其他宿主机。'));
      return;
    }
    const panel = div('fleet-heading', div('row-title',
      el('h3', '', '远端宿主机' + (hosts?.length ? ' · ' + hosts.length : '')),
      sub('只显示上次检查的结果。手动刷新可获取最新状态。')),
      hosts && action('add', '添加宿主机', 'plus', register, 'btn compact'));
    root.replaceChildren(panel);
    if (issue) root.append(div('line', span('inline-error', issue), action('retry', '重试', 'refresh', reload)));
    else if (!hosts) root.append(sub('正在读取本机记录…'));
    if (!hosts) return;
    if (!hosts.length) {
      root.append(div('fleet-empty', icon('server'), div('row-title', el('strong', '', '还没有远端宿主机'),
        sub('添加另一台运行 MeadowVM 的电脑，通过 SSH 查看资源和云主机，或打开它的完整控制台。'))));
    } else root.append(...hosts.map(row));
  }
  function panel() {
    if (!root) {
      root = el('section', 'fleet');
      root.id = 'fleet';
      root.setAttribute('aria-label', '远端宿主机');
    }
    if (!inHost) {
      inHost = true;
      if (!remoteView) reload();
    }
    paint();
    return root;
  }
  return {clear, sync, panel, reload};
})();
