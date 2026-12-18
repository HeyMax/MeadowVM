'use strict';

// Session-local MCP integration. A client name is a self-declared label.
// Only the console can approve a concrete, still-current proposal.
(() => {
  const labels = new Map([
    ['codex', 'GPT · Codex'],
    ['deepseek', 'DeepSeek Harness'],
    ['antigravity', 'Antigravity'],
    ['claude', 'Claude Code'],
  ]);
  const validID = (id) => typeof id === 'string' && /^[A-Za-z0-9_-]{1,128}$/.test(id);
  const safeLink =
    /^#(?:home|host|volumes|backups|images|events|vm\/v-[a-f0-9]{12}(?:\/(?:overview|ssh|desktop|snapshots|log))?)$/;
  const visible = () =>
    !loggedOut &&
    !authenticating &&
    state &&
    connected &&
    !document.hidden &&
    navigator.onLine &&
    !suspended;
  const active = () => route().page === 'agents';
  const alert = qs('#agent-alert'),
    badge = qs('#agent-count');
  const tasks = new Map(),
    consumed = new Set();
  let selected = 'codex',
    clients = [],
    plans = [],
    checked = 0,
    error = '',
    busy = '';
  let generation = 0,
    timer = 0,
    expiry = 0,
    inflight,
    suspended = false,
    online = false;
  let ignored = '',
    alertKey = '',
    hub;
  let navigation = 0;
  const clientName = (id) => labels.get(id) || String(id || '未标注');
  const withID = (node, id) => ((node.id = id), node);
  function action(label, glyph, cls, fn) {
    const node = el('button', cls, icon(glyph), label);
    node.type = 'button';
    node.addEventListener('click', fn);
    return node;
  }
  function logo(id) {
    return span('agent-mark mark-' + id, icon('agent-' + id));
  }
  function copyValue(source, label) {
    return async () => {
      if (loggedOut || !source.isConnected) return;
      try {
        await navigator.clipboard.writeText(source.textContent);
        toast(label + '已复制');
      } catch {
        if (!source.isConnected) return;
        getSelection()?.selectAllChildren(source);
        toast('已选中' + label + '，按 ⌘C 或 Ctrl+C 复制。');
      }
    };
  }
  function update(node, data, build) {
    const signature = JSON.stringify(data);
    if (node.signature === signature) return;
    node.signature = signature;
    node.replaceChildren(...build());
  }

  function clientPicker(list) {
    return list.map((c) => {
      const seen = date(c.connectedAt) !== '—' || date(c.calledAt) !== '—';
      const item = action(null, null, 'agent-client', () => {
        selected = c.id;
        renderClients();
      });
      item.dataset.agentClient = c.id;
      item.append(
        logo(c.id),
        div(
          'agent-identity',
          el('strong', '', clientName(c.id)),
          status(
            seen ? '有连接记录' : c.available ? '本机已检测到' : '本机未检测到',
            seen ? 'ready' : '',
          ),
        ),
      );
      return item;
    });
  }
  function instructions(c) {
    const code = el('code', null, c.snippet);
    code.dir = 'ltr';
    const kind = c.format === 'shell' ? '命令' : '配置';
    const copy = action('复制' + kind, 'copy', 'agent-copy', copyValue(code, kind));
    copy.dataset.agentCopy = c.id;
    copy.disabled = !c.snippet;
    const language = { shell: '终端', json: 'JSON', yaml: 'YAML' }[c.format] || 'MCP';
    const steps = el('ol', 'agent-steps', ...c.steps.map((s) => el('li', '', s)));
    const manual = div('agent-snippet', div('line', span('', language), copy), el('pre', '', code));
    if (c.installCommand && ['antigravity', 'deepseek'].includes(c.id)) {
      const command = el('code', null, c.installCommand);
      command.dir = 'ltr';
      const quick = action('复制命令', 'copy', 'agent-copy', copyValue(command, '命令'));
      quick.dataset.agentInstall = c.id;
      return [
        el('h3', '', '接入 ' + clientName(c.id)),
        div('agent-snippet', div('line', span('', '终端'), quick), el('pre', '', command)),
        el('ol', 'agent-steps',
          el('li', '', '保存工作并退出客户端，在本机终端运行上面的命令。'),
          el('li', '', '安装器会先备份已有配置，再添加连接。重新打开客户端并发一条测试请求。')),
        el('details', 'agent-manual', el('summary', '', '手动配置'), manual, steps),
      ];
    }
    return [
      el('h3', '', '接入 ' + clientName(c.id)), manual, steps,
      sub('复制后请核对路径，在终端运行命令才会写入配置。'),
    ];
  }
  function records(c) {
    const called = date(c.calledAt) !== '—',
      seen = date(c.connectedAt) !== '—';
    const tip = el('code', '', '请用 MeadowVM 列出本机的云主机。');
    const copy = action('复制测试语句', 'copy', 'text-link', copyValue(tip, '测试语句'));
    copy.dataset.agentExample = c.id;
    const record = (term, value) => div('', el('dt', '', term), el('dd', '', value));
    return [
      el('h3', '', '连接记录'),
      el(
        'dl',
        'agent-records',
        record('本机检测', c.available ? '已找到客户端' : '未找到安装记录'),
        record('最近握手', seen ? date(c.connectedAt) : '尚无记录'),
        record('最近调用', called ? date(c.calledAt) : '尚无记录'),
        called && c.lastTool && record('调用的工具', el('code', '', c.lastTool)),
      ),
      sub('这里显示本机 MCP 服务收到的历史记录。重启服务后记录会清空。'),
      div('agent-example', el('strong', '', '在客户端里试一句'), tip, copy),
    ];
  }
  function renderClients() {
    if (!hub?.isConnected) return;
    const section = hub.querySelector('.agent-setup');
    section.hidden = !clients.length;
    if (!clients.length) return;
    const c = clients.find((c) => c.id === selected) || clients[0];
    selected = c.id;
    const picker = qs('#agent-clients');
    update(
      picker,
      clients.map((c) => [c.id, c.available, c.connectedAt, c.calledAt]),
      () => clientPicker(clients),
    );
    for (const b of picker.children)
      b.setAttribute('aria-pressed', String(b.dataset.agentClient === selected));
    update(qs('#agent-instructions'), [c.id, c.snippet, c.format, c.steps, c.installCommand], () => instructions(c));
    update(qs('#agent-records'), c, () => records(c));
  }

  function pending() {
    return plans.filter((p) => !consumed.has(p.id) && Date.parse(p.expiresAt) > Date.now());
  }
  function identity(p) {
    return JSON.stringify([p.id, p.client, p.title, p.details, p.expiresAt, p.confirmLabel]);
  }
  function planCard(p) {
    const confirm = action(p.confirmLabel || '确认执行', 'check', 'btn primary', () =>
      decide(p, 'confirm'),
    );
    confirm.dataset.agentConfirm = p.id;
    const cancel = action('拒绝方案', null, 'btn', () => decide(p, 'cancel'));
    cancel.dataset.agentCancel = p.id;
    const card = el(
      'article',
      'agent-plan',
      div(
        'line',
        el('strong', '', clientName(p.client) + ' 提交的方案'),
        el('small', '', date(p.expiresAt) + ' 到期'),
      ),
      el('h3', '', p.title),
      el('ul', '', ...p.details.map((d) => el('li', '', d))),
      div('actions', confirm, cancel),
    );
    card.dataset.agentProposal = p.id;
    return card;
  }
  function taskCard(task) {
    const { kind, text, links } = task;
    const tag =
      {
        done: '已完成',
        failed: '未完成',
        cancelled: '已拒绝',
        answer: '已处理',
        unknown: '需要核对',
        submitted: '已提交',
      }[kind] || '处理中';
    const card = el(
      'article',
      'agent-task',
      div(
        'line',
        div('', el('small', '', task.source), el('strong', '', task.title)),
        status(
          tag,
          kind === 'failed' || kind === 'unknown' ? 'error' : task.done ? 'ready' : 'starting',
        ),
      ),
      sub(text),
    );
    if (task.job) card.dataset.agentJob = task.job;
    if (Array.isArray(links)) {
      for (const dest of links) {
        if (
          typeof dest?.href === 'string' &&
          safeLink.test(dest.href) &&
          typeof dest.label === 'string'
        ) {
          card.append(link(dest.href, 'text-link', dest.label, icon('right')));
        }
      }
    }
    return card;
  }
  function notify(items) {
    badge.textContent = String(items.length);
    badge.hidden = items.length === 0;
    const running = Array.from(tasks.values()).filter((t) => !t.done);
    const key = JSON.stringify(items.length ? items.map(identity) : running.map((t) => t.job));
    if (active()) ignored = '';
    const hide =
      active() || !visible() || !!error || (!items.length && !running.length) || key === ignored;
    alert.hidden = hide;
    if (hide || alertKey === key) return;
    alertKey = key;
    const detail = items.length
      ? items.length === 1
        ? clientName(items[0].client) + ' 有一项方案待确认'
        : items.length + ' 项 Agent 方案待确认'
      : running.length + ' 项 Agent 任务正在处理';
    const go = link(
      '#agents',
      'agent-notice-link',
      icon(items.length ? 'shield' : 'clock'),
      div('', el('strong', '', detail), el('small', 'ellipsis', items[0]?.title || running[0]?.title)),
      icon('right'),
    );
    const dismiss = action(null, 'close', 'icon-button', () => {
      ignored = key;
      alert.hidden = true;
    });
    dismiss.setAttribute('aria-label', '收起 Agent 提醒');
    alert.replaceChildren(go, dismiss);
  }
  function paint() {
    const items = pending();
    notify(items);
    clearTimeout(expiry);
    if (items.length && visible()) {
      const soonest = Math.min(...items.map((p) => Date.parse(p.expiresAt)));
      expiry = setTimeout(paint, Math.min(2147483647, Math.max(20, soonest - Date.now() + 5)));
    }
    if (!hub?.isConnected) return;
    const notice = qs('#agent-message');
    const info = !visible()
      ? '重新连接后再检查客户端和待确认方案。'
      : error ||
        (!checked ? '正在读取本机连接信息…' : !clients.length ? '暂时没有可用的客户端配置。' : '');
    notice.hidden = !info;
    notice.textContent = info;
    qs('[data-agent-refresh]').disabled = !visible() || !!inflight || !!busy;
    qs('#agent-time').textContent = checked
      ? '上次检查 ' + new Date(checked).toLocaleTimeString('zh-CN', { hour12: false })
      : '';
    renderClients();
    const review = qs('#agent-review');
    review.hidden = !items.length;
    update(review, items.map(identity), () =>
      items.length
        ? [
            div(
              'line',
              el('h3', '', '待你确认 · ' + items.length),
              el('small', '', '来源由客户端自报，请核对操作和目标。'),
            ),
            ...items.map(planCard),
          ]
        : [],
    );
    for (const b of review.querySelectorAll('button')) {
      b.disabled = !!busy || !visible() || !!error || actionBusy;
    }
    const list = qs('#agent-tasks'),
      rows = Array.from(tasks.values()).reverse();
    list.hidden = !rows.length;
    update(
      list,
      rows.map(({ source, title, kind, text, job, links }) => [source, title, kind, text, job, links]),
      () => {
        if (!rows.length) return [];
        const recent = rows.filter((t, i) => i < 2 || !t.done);
        const earlier = rows.filter((t) => !recent.includes(t));
        const content = [el('h3', '', '本页任务'), ...recent.map(taskCard)];
        if (earlier.length) {
          const fold = el(
            'details',
            'agent-history',
            el('summary', 'text-link', '查看之前的任务（' + earlier.length + '）'),
            ...earlier.map(taskCard),
          );
          fold.open = !!list.querySelector('details[open]');
          content.push(fold);
        }
        return content;
      },
    );
  }

  function snapshot(data) {
    const list = data?.clients;
    if (!Array.isArray(list) || (data.proposals != null && !Array.isArray(data.proposals)))
      throw new Error('接入信息格式无效。');
    const fresh = list.filter(
      (c) =>
        labels.has(c?.id) &&
        typeof c.snippet === 'string' &&
        Array.isArray(c.steps) &&
        c.steps.every((s) => typeof s === 'string'),
    );
    const ids = new Set();
    const incoming = data.proposals || [];
    for (const p of incoming) {
      if (
        !validID(p?.id) ||
        ids.has(p.id) ||
        typeof p.client !== 'string' ||
        typeof p.title !== 'string' ||
        !Array.isArray(p.details) ||
        p.details.some((d) => typeof d !== 'string') ||
        !Number.isFinite(Date.parse(p.expiresAt)) ||
        typeof p.confirmLabel !== 'string'
      ) {
        throw new Error('方案信息不完整，请刷新后重试。');
      }
      ids.add(p.id);
    }
    clients = fresh;
    plans = incoming;
    checked = Date.now();
    error = '';
  }
  function read() {
    if (!visible()) return Promise.resolve(false);
    if (inflight) return inflight;
    const token = generation;
    clearTimeout(timer);
    inflight = api('/api/agents')
      .then((data) => {
        if (token !== generation || loggedOut) return false;
        snapshot(data);
        return true;
      })
      .catch((e) => {
        if (token === generation) error = e.message;
        return false;
      })
      .finally(() => {
        if (token !== generation) return;
        inflight = null;
        paint();
        if (visible()) timer = setTimeout(read, 5000);
      });
    if (hub?.isConnected) qs('[data-agent-refresh]').disabled = true;
    return inflight;
  }

  async function decide(plan, method) {
    if (busy || consumed.has(plan.id) || !active() || !visible() || error || actionBusy) return;
    const token = generation,
      expected = identity(plan),
      page = navigation;
    const same = () => pending().some((p) => identity(p) === expected);
    if (!same()) {
      paint();
      toast('此方案已过期或已变化。', true);
      return;
    }
    busy = plan.id;
    paint();
    try {
      // An existing poll might predate the click. Always fetch a fresh
      // snapshot, then bind the decision to precisely what the user reviewed.
      if (inflight) await inflight;
      if (
        token !== generation ||
        page !== navigation ||
        !active() ||
        !same() ||
        !(await read()) ||
        token !== generation ||
        page !== navigation ||
        !active() ||
        !visible() ||
        actionBusy ||
        !same()
      ) {
        if (token === generation) toast('方案已变化、过期或暂时无法核对，未提交。', true);
        return;
      }
      consumed.add(plan.id);
      const task = {
        source:
          clientName(plan.client) + ' · ' + new Date().toLocaleTimeString('zh-CN', { hour12: false }),
        title: plan.title,
        kind: 'accepted',
        text: method === 'confirm' ? '正在提交…' : '正在拒绝方案…',
      };
      tasks.set(plan.id, task);
      paint();
      try {
        const reply = await api('/api/agents/' + method, { id: plan.id }, 'POST');
        if (token !== generation) return;
        task.text = String(reply.text || '已处理。');
        if (method === 'confirm' && reply.kind === 'accepted' && validID(reply.job)) {
          task.job = reply.job;
          track(task);
        } else {
          task.done = true;
          task.kind =
            method === 'cancel' ? 'cancelled' : reply.kind === 'accepted' ? 'submitted' : 'answer';
          refresh();
        }
        if (!active()) toast(task.text);
      } catch (e) {
        if (token !== generation) return;
        task.done = true;
        task.kind = 'unknown';
        task.text = e.message + ' 请检查实际状态，系统不会自动重发。';
        toast('方案处理结果待核对。', true);
      }
      if (token === generation) read();
    } finally {
      if (token === generation) {
        busy = '';
        paint();
      }
    }
  }
  async function track(task) {
    if (!visible() || task.done || task.loading) return;
    const token = generation;
    clearTimeout(task.timer);
    task.loading = true;
    try {
      const result = await api('/api/agents/jobs/' + encoded(task.job));
      if (token !== generation) return;
      if (!['accepted', 'running', 'failed', 'done'].includes(result.kind)) throw new Error('未知状态');
      task.failures = 0;
      task.text = String(result.text || '');
      task.links = result.links;
      task.kind = result.kind;
      task.done = ['failed', 'done'].includes(task.kind);
      if (task.done) {
        refresh();
        if (!active())
          toast(
            'Agent 任务' + (task.kind === 'done' ? '已完成' : '未完成') + ' · ' + task.title,
            task.kind === 'failed',
          );
      }
    } catch {
      task.failures = (task.failures || 0) + 1;
      if (task.failures >= 5) {
        task.done = true;
        task.kind = 'unknown';
        task.text = '无法继续查询进度，请在云主机或事件日志中核对结果。';
      } else task.text = '暂时无法获取进度，正在重试。';
    } finally {
      task.loading = false;
      if (token === generation) {
        paint();
        if (!task.done && visible())
          task.timer = setTimeout(() => track(task), Math.min(15000, 2400 * 2 ** (task.failures || 0)));
      }
    }
  }

  function mount() {
    if (hub?.isConnected) return;
    const check = action('检查连接', 'refresh', 'btn', async () => {
      const ok = await read();
      if (ok && active()) toast('已刷新本机握手和调用记录');
    });
    check.dataset.agentRefresh = '';
    const picker = withID(div('agent-clients'), 'agent-clients');
    picker.setAttribute('role', 'group');
    picker.setAttribute('aria-label', '选择客户端');
    const setup = el(
      'section',
      'agent-setup',
      picker,
      div(
        'agent-columns',
        withID(div('agent-instructions'), 'agent-instructions'),
        withID(div('agent-records-panel'), 'agent-records'),
      ),
    );
    const msg = withID(div('agent-message'), 'agent-message');
    msg.setAttribute('role', 'status');
    const queue = withID(el('section', 'agent-review'), 'agent-review');
    const jobs = withID(el('section', 'agent-tasks'), 'agent-tasks');
    jobs.setAttribute('aria-live', 'polite');
    hub = withID(
      div(
        'page agent-page',
        div(
          'line agent-head',
          div('', title('连接你的 AI 助手'), sub('选一个客户端，通过 MCP 连接这台电脑上的 MeadowVM。')),
          div('agent-check', check, withID(el('small'), 'agent-time')),
        ),
        msg,
        queue,
        jobs,
        setup,
        div(
          'agent-boundary',
          icon('shield'),
          div(
            '',
            el('strong', '', '默认只读，变更由你确认'),
            sub(
              '客户端可查询资源、提交方案。只有你在控制台确认后才会执行变更。请只连接可信客户端，工具返回的信息可能交给它使用的模型。',
            ),
          ),
        ),
      ),
      'agent-hub',
    );
    main.replaceChildren(hub);
    paint();
    if (!inflight && (!checked || Date.now() - checked > 3000)) read();
  }
  function sync() {
    if (loggedOut) return;
    const next = !!visible();
    if (online !== next) {
      online = next;
      if (next) {
        read();
        for (const task of tasks.values()) if (task.job && !task.done) track(task);
      } else {
        clearTimeout(timer);
        clearTimeout(expiry);
        for (const task of tasks.values()) clearTimeout(task.timer);
      }
    }
    paint();
  }
  function clear() {
    generation++;
    online = false;
    clearTimeout(timer);
    clearTimeout(expiry);
    for (const t of tasks.values()) clearTimeout(t.timer);
    tasks.clear();
    consumed.clear();
    clients = [];
    plans = [];
    checked = 0;
    busy = error = ignored = alertKey = '';
    badge.hidden = alert.hidden = true;
    alert.replaceChildren();
    badge.textContent = '';
    hub?.replaceChildren();
    hub = null;
  }
  globalThis.AgentHub = { sync, clear, mount, refresh: read };
  window.addEventListener('hashchange', () => {
    navigation++;
  });
  document.addEventListener('visibilitychange', sync);
  window.addEventListener('online', sync);
  window.addEventListener('offline', sync);
  window.addEventListener('pagehide', () => {
    suspended = true;
    sync();
  });
  window.addEventListener('pageshow', () => {
    suspended = false;
    sync();
  });
  if (!loggedOut && state && connected && active()) mount();
  sync();
})();
