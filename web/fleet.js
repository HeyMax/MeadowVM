'use strict';

// Inventory and job reads stay local. SSH requires an explicit user action.
// Remote controllers must not be used as a second hop, even after navigation.
globalThis.Fleet = (() => {
  const base = '/api/hosts';
  let root, hosts, issue = '', loading = false, inHost = false, remoteView = false;
  let serial = 0, pending = null;
  const expanded = new Set();
  const allowed = () => !loggedOut && connected && !remoteView && !state?.remote && !!state?.csrf;
  const hostPath = h => base + '/' + encoded(h.id);
  const destination = h => h.user + '@' + (h.address.includes(':') ? '[' + h.address + ']' : h.address) + ':' + h.port;
  const dispatch = dispatchCenter({
    local: () => inHost && allowed(),
    peers: () => hosts || [],
    action, destination,
    open: host => run(host, 'open'),
  });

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
    dispatch.sync();
  }
  function clear() {
    serial++;
    pending?.tab?.close();
    pending = root = hosts = null;
    loading = inHost = remoteView = false;
    issue = '';
    expanded.clear();
    dispatch.clear();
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
    dispatch.refresh();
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
    root.append(...dispatch.panels());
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

// Placement, verified image transfer and cold copies share a session-local
// receipt list. Preview IDs never outlive the dialog that created them.
function dispatchCenter({local, peers, action, destination, open}) {
  const base = '/api/dispatch';
  const kinds = {
    create: ['创建云主机', '比较资源，推荐运行位置', 'plus', '创建并启动'],
    image: ['同步镜像', '发送已校验的 Linux 镜像', 'image', '确认同步'],
    migrate: ['冷迁移', '复制已关机的云主机', 'disk', '确认迁移'],
  };
  const statuses = {running:'进行中', succeeded:'已完成', failed:'失败'};
  let jobs = [], box, request = 0, fetching = false, error = '', timer, expanded = false;
  let validate = null;
  const active = () => local() && !document.hidden;
  const peer = id => peers().find(h => h.id === id);
  const validJob = j => j && typeof j.id === 'string' && !!j.id && Object.hasOwn(kinds,j.kind) &&
    Object.hasOwn(statuses,j.status) && typeof j.hostId === 'string' && typeof j.message === 'string';
  const running = () => jobs.some(j => j.status === 'running');

  function clear() {
    clearTimeout(timer);
    ++request;
    jobs = [];
    fetching = expanded = false;
    box = validate = null;
    error = '';
  }
  function sync() {
    if (validate) validate();
    if (!active()) {
      clearTimeout(timer);
      timer = null;
      return;
    }
    if (!fetching && !timer && (running() || error)) schedule();
  }
  function schedule() {
    clearTimeout(timer);
    timer = active() && (running() || error) ? setTimeout(refreshJobs, error ? 6000 : 1800) : null;
  }
  document.addEventListener('visibilitychange', () => {
    if (active() && !fetching) refreshJobs();
    else sync();
  });
  async function refreshJobs() {
    if (!active() || fetching) return;
    const current = ++request;
    fetching = true;
    try {
      const result = await api(base);
      if (current !== request) return;
      if (!Array.isArray(result.jobs) || !result.jobs.every(validJob)) throw new Error('任务列表格式错误。');
      jobs = result.jobs;
      error = '';
    } catch (e) {
      if (current === request) error = e.message;
    } finally {
      if (current === request) {
        fetching = false;
        drawJobs();
        schedule();
      }
    }
  }
  function jobRow(j) {
    const target = j.hostId === 'local' ? '本机' : peer(j.hostId)?.label || j.label;
    let jump;
    if ((j.status === 'succeeded' || (j.status === 'failed' && j.instanceId)) && j.kind !== 'image') {
      const host = peer(j.hostId);
      if (host) jump = action('result', '打开控制台', 'arrow', () => open(host));
      else if (j.hostId === 'local' && /^v-[a-f0-9]{12}$/.test(j.instanceId)) {
        jump = link(hrefVM({id:j.instanceId}), 'text-link', '查看云主机', icon('arrow'));
      }
    }
    const summary = div('row-title',
      div('fleet-label', el('strong', '', kinds[j.kind][0] + ' · ' + target),
        status(statuses[j.status], {running:'starting', succeeded:'ready', failed:'error'}[j.status])),
      span(j.status === 'failed' ? 'dispatch-error' : 'muted', j.message + (j.bytes > 0 ? ' · ' + bytes(j.bytes) : '')),
      j.kind === 'migrate' && j.status === 'succeeded' && span('muted', '原机仍保留。请勿同时启动两台。'));
    const item = div('line dispatch-job', summary, jump);
    item.dataset.job = j.id;
    item.dataset.status = j.status;
    return item;
  }
  function drawJobs() {
    if (!box || !local()) return;
    box.hidden = !jobs.length && !error;
    if (box.hidden) return;
    const update = button('dispatch-reload', '刷新', 'refresh', 'text-link');
    update.onclick = refreshJobs;
    const rows = [...jobs].sort((a,b) => Number(b.status === 'running') - Number(a.status === 'running'));
    const limit = Math.max(3, rows.filter(j => j.status === 'running').length);
    box.replaceChildren(div('line', el('h3', '', '本次会话的任务'), update));
    if (error) box.append(div('inline-error', '任务状态未更新。' + error));
    box.append(...rows.slice(0, expanded ? rows.length : limit).map(jobRow));
    if (rows.length > limit) {
      const more = button('dispatch-more', expanded ? '收起' : '查看全部 ' + rows.length + ' 项', null, 'text-link');
      more.onclick = () => { expanded = !expanded; drawJobs(); };
      box.append(more);
    }
  }
  function panels() {
    const nodes = [];
    if (peers().length) {
      const tools = div('dispatch-tools');
      for (const [kind,[label, detail, glyph]] of Object.entries(kinds)) {
        const b = action('dispatch-' + kind, null, glyph, () => guide(kind), 'dispatch-tool');
        b.append(div('row-title', el('strong', '', label), span('muted', detail)));
        tools.append(b);
      }
      nodes.push(tools);
    }
    box = el('section','dispatch-jobs');
    box.id = 'dispatch-jobs';
    box.setAttribute('aria-live','polite');
    drawJobs();
    return [...nodes,box];
  }

  function blocked(v) {
    if (!v || v.windows || v.iso || v.secureBoot || v.mediaAttached || v.driverImageId || v.windowsNIC ||
        !usableImage(v.imageId)) return '需要受支持的 Linux 云镜像';
    if (v.shutdownPending || v.setupStopAvailable || v.ready || v.error || v.status !== 'stopped') return '需要正常关机';
    if (v.workstation ? v.setup !== 'ready' : !!v.setup) return '尚未完成初始化';
    if (boundVolumes(v.id).length) return '挂有数据云盘';
    if (v.snapshots?.length) return '有快照';
    if (v.payloadBytes) return '挂有文件包';
    return '';
  }
  function selector(name, items, label, reason = () => '') {
    const input = el('select');
    input.name = name;
    input.required = true;
    for (const item of items) {
      const why = reason(item);
      const option = new Option(label(item) + (why ? ' · ' + why : ''), item.id);
      option.disabled = !!why;
      input.add(option);
    }
    const first = [...input.options].find(o => !o.disabled);
    if (first) input.value = first.value;
    else {
      input.add(new Option('暂无可用选项', ''),0);
      input.selectedIndex = 0;
    }
    return input;
  }
  function pickSource(kind, fields) {
    const create = kind === 'create';
    const moving = kind === 'migrate';
    const catalog = usableImages();
    const source = moving
      ? selector('instanceId', state.instances, v => v.name, blocked)
      : selector('imageId', catalog, i => i.name + (create ? '' : ' · ' + i.arch),
        i => !create && i.status !== 'ready' ? '未就绪' : '');
    const detail = div('field-help');
    const lock = moving && note('复制系统盘和 SSH 私钥，只能选择可信的远端。原机保留。目标主机保持关机并使用隔离网络，重新分配 SSH 端口。请勿同时启动两台。');
    if (create) {
      const name = textInput('name', nextName());
      name.pattern = '[a-z]([a-z0-9\\-]{0,38}[a-z0-9])?';
      name.title = '使用小写字母、数字或短横线，开头为字母，结尾不能是短横线。';
      const cpu = numeric('cpus', 1, 1, 8);
      const ram = numeric('memoryMiB', 1024, 512, 16384);
      const disk = numeric('diskGiB', 8, 2, 256);
      const display = el('input');
      display.type = 'checkbox';
      display.name = 'desktop';
      fields.append(field('云主机名称', name, name.title), field('Linux 云镜像', source),
        div('spec-fields', field('vCPU（核）', cpu), field('内存（MiB）', ram), field('系统盘（GiB）', disk)),
        networkChoice(),
        el('label','consent',display,div('row-title',el('strong','','开启图形控制台'),el('small','','可查看启动画面和终端，不会安装桌面环境。'))),
        detail);
      source.onchange = () => {
        const image = getImage(source.value);
        ram.min = Math.max(512, image?.minMemoryMiB || 0);
        disk.min = Math.max(2, image?.minDiskGiB || 0);
        if (ram.valueAsNumber < +ram.min) ram.value = ram.min;
        if (disk.valueAsNumber < +disk.min) disk.value = disk.min;
        detail.textContent = image ? '预览时将检查本机和已登记的远端。确认后才会创建并启动。' : '没有可用的 Linux 云镜像。';
      };
    } else {
      const target = selector('hostId', peers(), h => h.label + ' · ' + h.address);
      fields.append(field(moving ? '本机云主机' : '本机镜像',source), detail, field('目标宿主机',target));
      if (lock) fields.append(lock);
      fields.append(sub('预览仅检查选中的远端。确认后才会传输。'));
      source.onchange = () => {
        const v = getVM(source.value), image = getImage(source.value);
        detail.textContent = moving
          ? v ? [imageName(v), v.cpus + ' 核', mem(v.memoryMiB), gib(v.diskGiB) + ' 系统盘'].join(' · ')
            : '仅支持已正常关机的 Linux 云主机，不能带数据云盘、快照、安装盘或文件包。'
          : image ? bytes(image.size) + ' · 本机已校验。同步后可在远端直接使用。'
            : '请先在镜像库下载并校验 Linux 云镜像。';
      };
    }
    source.onchange();
    return source;
  }

  function guide(kind) {
    if (!local() || !peers().length || dialog.open) return;
    const [titleText,,,confirmText] = kinds[kind];
    const fields = el('fieldset','form-content dispatch-fields');
    const source = pickSource(kind, fields);
    const review = div('form-content dispatch-review');
    const content = div('dispatch-guide',fields,review);
    review.hidden = true;
    let plan, busy = false, deadline, invalid = false;
    const formIsCurrent = () => dialog.open && content.isConnected && local();
    const input = name => fields.querySelector('[name="' + name + '"]');
    const staleSource = () => {
      if (kind === 'create') return !usableImage(source.value);
      if (!peer(input('hostId').value)) return true;
      if (kind === 'image') return usableImage(source.value)?.status !== 'ready';
      return !!blocked(getVM(source.value));
    };
    function payload() {
      if (kind === 'create') {
        const request = {name: input('name').value.trim(), imageId: source.value,
          cpus:input('cpus').valueAsNumber, memoryMiB: input('memoryMiB').valueAsNumber,
          diskGiB: input('diskGiB').valueAsNumber, network: input('network').value, desktop:input('desktop').checked};
        return {kind, request};
      }
      return {kind, hostId:input('hostId').value, [source.name]:source.value};
    }
    const submit = () => {
      if (!busy && formIsCurrent()) {
        if (plan) confirmPlan();
        else preview();
      }
    };
    showForm(titleText,content,'检查并预览',submit,{focus:input('name') || source});
    const go = dialog.querySelector('[type=submit]');
    const destinationHint = sub();
    destinationHint.setAttribute('aria-live','polite');
    go.disabled = !source.value;
    const back = button('dispatch-back','修改', 'left','text-link');
    back.hidden = true;
    dialog.querySelector('.modal-foot').prepend(back);
    back.onclick = () => {
      if (busy) return;
      clearTimeout(deadline);
      plan = null;
      invalid = false;
      fields.hidden = fields.disabled = false;
      back.hidden = review.hidden = true;
      review.replaceChildren();
      go.disabled = false;
      go.textContent = '检查并预览';
      formError('');
      dialog.scrollTop = 0;
      source.focus({preventScroll:true});
    };
    dialog.addEventListener('close', () => {
      clearTimeout(deadline);
      if (validate === update) validate = null;
    }, {once:true});
    function selected() {
      const id = review.querySelector('input[name=candidate]:checked')?.value;
      return plan?.candidates.find(c => c.hostId === id && c.eligible &&
        (id === 'local' ? kind === 'create' : !!peer(id)));
    }
    function update() {
      if (!formIsCurrent() || busy || !plan || invalid) return;
      if (Date.now() >= Date.parse(plan.expiresAt) || staleSource()) {
        invalid = true;
        go.disabled = true;
        formError('预览已过期或来源已变化。请点「修改」重新检查。');
        return;
      }
      const target = selected();
      if (kind === 'create') {
        const name = target?.hostId === 'local' ? '本机' : peer(target?.hostId)?.label;
        destinationHint.textContent = name ? '将在「' + name + '」创建并启动。' : '';
      }
      go.disabled = !target || (kind === 'migrate' && !review.querySelector('[name=trusted]').checked);
    }
    function describe(data) {
      const config = data.request;
      if (config) {
        return div('dispatch-recap', el('strong','',config.name + ' · ' + getImage(config.imageId).name),
          sub([config.cpus + ' 核',mem(config.memoryMiB),gib(config.diskGiB) + ' 系统盘',
            networkName(config),config.desktop && '图形控制台'].filter(Boolean).join(' · ')),
          config.network === 'nat' && sub('可访问目标宿主机、局域网和外网，不继承宿主机代理。'));
      }
      const h = peer(data.hostId);
      const item = kind === 'image' ? getImage(data.imageId) : getVM(data.instanceId);
      return div('dispatch-recap', el('strong','', item.name + ' → ' + h.label), el('code','fleet-address',destination(h)),
        sub(kind === 'image' ? '本机已校验 · ' + bytes(item.size) : '目标副本保持关机、网络隔离并重新分配 SSH 端口。原机保留。'));
    }
    function showCandidates(data) {
      const options = el('fieldset','dispatch-options',el('legend','',kind === 'create' ? '选择运行位置' : '目标检查'));
      const available = plan.candidates.filter(c => c.eligible && (c.hostId === 'local' || peer(c.hostId)));
      const choice = available.find(c => c.hostId === plan.recommended) || (available.length === 1 && available[0]);
      for (const c of plan.candidates) {
        const radio = el('input');
        radio.name = 'candidate';
        radio.type = 'radio';
        radio.value = c.hostId;
        radio.disabled = !available.includes(c);
        radio.checked = choice === c;
        radio.onchange = update;
        const h = peer(c.hostId);
        const name = c.hostId === 'local' ? '本机 · ' + state.host.name : h?.label || c.label;
        const label = div('fleet-label',el('strong','',name),
          kind === 'create' && c.eligible && c.hostId === plan.recommended && span('dispatch-pick','推荐'));
        const detail = [c.arch, c.eligible && c.availableMiB != null && '可分配内存 ' + mem(c.availableMiB),
          c.eligible && c.freeDiskGiB != null && '可用磁盘 ' + gib(c.freeDiskGiB),
          c.cached && kind !== 'migrate' && '已有镜像'].filter(Boolean).join(' · ');
        const why = c.reason || (radio.disabled ? '此宿主机不可用，请刷新后重试。' : '');
        options.append(el('label','dispatch-option',radio,div('row-title',label,detail && el('small','',detail),
          why && el('small', radio.disabled ? 'dispatch-error' : '',why))));
      }
      review.replaceChildren(describe(data),options);
      if (!available.length) review.append(note('没有可用的宿主机。请修改配置或检查远端状态。'));
      else if (kind === 'create') review.append(destinationHint);
      if (kind === 'migrate') {
        const trust = el('input');
        trust.type = 'checkbox';
        trust.name = 'trusted';
        trust.onchange = update;
        review.append(note('目标将获得系统盘和 SSH 私钥，两台云主机共享身份。'),
          el('label','consent',trust,span('','我信任这台宿主机，并且不会同时启动原机和副本。')));
      }
      review.append(el('small','dispatch-expiry','有效至 ' + new Date(plan.expiresAt).toLocaleTimeString('zh-CN',{hour12:false})));
      fields.hidden = true;
      back.hidden = review.hidden = false;
      go.textContent = confirmText;
      dialog.scrollTop = 0;
      (options.querySelector('input:checked') || back).focus({preventScroll:true});
      validate = update;
      deadline = setTimeout(update,Math.max(0,Date.parse(plan.expiresAt)-Date.now()+10));
    }
    async function preview() {
      if (staleSource()) return formError('来源或目标已变化。请关闭窗口后重试。');
      const data = payload();
      formError('');
      busy = fields.disabled = go.disabled = true;
      go.textContent = '正在检查…';
      try {
        const next = await api(base + '/preview',data,'POST',65000);
        if (!formIsCurrent()) return;
        if (next.kind !== kind || !next.id || typeof next.id !== 'string' ||
          !Number.isFinite(Date.parse(next.expiresAt)) || !Array.isArray(next.candidates) ||
          next.candidates.some(c => !c?.hostId || typeof c.eligible !== 'boolean') ||
          new Set(next.candidates.map(c=>c.hostId)).size !== next.candidates.length ||
          (kind !== 'create' && (next.candidates.length !== 1 || next.candidates[0].hostId !== data.hostId)) ||
          staleSource()) throw new Error('预览与所选操作不一致，请重新检查。');
        plan = next;
        showCandidates(data);
      } catch (e) {
        plan = null;
        if (formIsCurrent()) formError(e.message);
      } finally {
        busy = false;
        if (plan) update();
        else {
          go.textContent = '检查并预览';
          go.disabled = fields.disabled = false;
        }
      }
    }
    async function confirmPlan() {
      update();
      const choice = selected();
      if (invalid || go.disabled || !choice) return;
      const hostId = choice.hostId;
      // The confirmation is single-use. A lost response is reconciled
      // through the session's job list, never by replaying the write.
      busy = actionBusy = true;
      for (const control of dialog.querySelectorAll('input,button')) control.disabled = true;
      go.textContent = '正在提交…';
      try {
        const job = await api(base + '/confirm',{id:plan.id,hostId},'POST');
        if (loggedOut) return;
        if (!validJob(job) || job.kind !== kind || job.hostId !== hostId) throw new Error('未能核对任务回执。');
        ++request;
        fetching = false;
        jobs = [job,...jobs.filter(j => j.id !== job.id)];
        error = '';
        toast(job.status === 'failed' ? job.message : '已提交，可在宿主机页查看任务。',job.status === 'failed');
      } catch (e) {
        if (!loggedOut) {
          toast(e.message + ' 请核对任务列表，不会自动重发。',true);
          ++request;
          fetching = false;
          refreshJobs();
        }
      } finally {
        actionBusy = false;
        if (!loggedOut) {
          dialog.close();
          drawJobs();
          schedule();
          box?.scrollIntoView({block:'nearest'});
        }
      }
    }
  }
  return {panels, sync, clear, refresh:refreshJobs};
}
