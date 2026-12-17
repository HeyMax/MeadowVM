'use strict';

// One in-memory conversation per tab. No chat content or consent is persisted.
(() => {
  const panel = qs('#meadow'), entry = qs('#ask-meadow'), feed = qs('#meadow-feed');
  const form = qs('#meadow-form'), input = qs('#meadow-input'), submit = qs('#meadow-send');
  const provider = qs('#meadow-provider'), hint = qs('#meadow-note'), consent = qs('#meadow-consent');
  const allow = qs('#meadow-allow'), context = qs('#meadow-context'), compose = qs('#meadow-compose');
  const jobsButton = qs('#meadow-jobs'), taskList = qs('#meadow-job-list'), reset = qs('#meadow-new');
  const compact = matchMedia('(max-width: 1119px)');
  const tasks = new Map(), approved = new Set();
  const validRoute =
    /^#(?:home|host|volumes|backups|images|events|vm\/v-[a-f0-9]{12}(?:\/(?:overview|ssh|desktop|snapshots|log))?)$/;
  let providers = [], conversation = '', generation = 0, currentPlan = null, requesting = false;
  let providerTask = null, detached = '', welcomeKey = '', haveMessages = false;
  const activeVM = () => getVM(route().id);
  const associatedVM = () => activeVM()?.id === detached ? null : activeVM();
  const engine = () => providers.find((p) => p.id === provider.value && p.available);
  function control(text, glyph, klass, fn) {
    const b = el('button', klass, icon(glyph), text);
    b.type = 'button';
    b.addEventListener('click', fn);
    return b;
  }
  function maintainScroll(change) {
    const follow = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 90;
    change();
    if (follow) feed.scrollTop = feed.scrollHeight;
  }
  function add(node) {
    feed.append(node);
    feed.scrollTop = feed.scrollHeight;
  }
  function links(list) {
    const result = div('meadow-links');
    for (const option of Array.isArray(list) ? list : []) {
      if (
        typeof option?.href !== 'string' || !validRoute.test(option.href) || typeof option.label !== 'string'
      ) continue;
      const a = link(option.href, 'text-link', option.label, icon('arrow'));
      a.addEventListener('click', () => {
        if (compact.matches) close();
        if (location.hash === option.href) refresh();
      });
      result.append(a);
    }
    return result;
  }
  function prompts(values, examples = false) {
    const box = div(examples ? 'meadow-examples' : 'meadow-suggestions');
    for (const value of values.slice(0, 5)) {
      if (typeof value !== 'string' || !value.trim()) continue;
      const b = control(value, null, 'meadow-suggestion', () => {
        if (requesting) return;
        input.value = value;
        input.focus();
        adjustInput();
      });
      if (examples) b.append(icon('arrow'));
      box.append(b);
    }
    return box;
  }
  function welcome() {
    if (haveMessages) return;
    const vm = associatedVM();
    const key = vm?.id || 'global';
    if (key === welcomeKey) return;
    welcomeKey = key;
    const examples = vm ? ['打开它的桌面', '给它做个快照', '看看现在有什么环境'] : [
      '给我一台能写代码的 Linux 桌面',
      '我能在这里测试 Windows 游戏吗',
      '看看现在有什么环境',
      '创建一台 2 核 2G 的 Debian 服务器',
    ];
    const intro = div(
      'meadow-welcome',
      div('meadow-sprout', icon('meadow')),
      el('h2', '', vm ? '想对这台主机做什么？' : '你想搭个什么环境？'),
      sub(
        vm
          ? '当前目标为「' + vm.name + '」。更改前会先请你确认。'
          : '可以查环境，也可以准备一台新主机。更改前会先请你确认。',
      ),
      prompts(examples, true),
    );
    feed.replaceChildren(intro);
  }
  function layout() {
    if (panel.hidden) return;
    if (compact.matches) {
      if (smallScreen.matches && !shell.classList.contains('collapsed')) setPanel(false);
      panel.setAttribute('role', 'dialog');
      panel.setAttribute('aria-modal', 'true');
    } else {
      panel.removeAttribute('aria-modal');
      panel.removeAttribute('role');
    }
    shell.inert = compact.matches;
  }
  function open() {
    if (!state || loggedOut) return;
    panel.hidden = false;
    shell.classList.add('meadow-open');
    entry.setAttribute('aria-expanded', 'true');
    layout();
    sync();
    if (!providers.length) loadProviders();
    if (!compose.hidden) input.focus({ preventScroll: true });
    feed.scrollTop = feed.scrollHeight;
  }
  function close() {
    if (panel.hidden) return;
    panel.hidden = true;
    shell.inert = false;
    shell.classList.remove('meadow-open');
    entry.setAttribute('aria-expanded', 'false');
    entry.focus({ preventScroll: true });
  }
  compact.addEventListener('change', layout);
  entry.addEventListener('click', () => panel.hidden ? open() : close());
  qs('#meadow-close').addEventListener('click', close);
  panel.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !e.isComposing && !dialog.open) {
      e.preventDefault();
      close();
    }
  });
  context.addEventListener('click', () => {
    const id = activeVM()?.id;
    if (!id) return;
    detached = detached === id ? '' : id;
    sync();
    input.focus();
  });
  function syncContext() {
    const vm = activeVM();
    context.hidden = !vm;
    if (!vm) return;
    const active = vm.id !== detached;
    if (context.dataset.key === vm.id + active) return;
    context.dataset.key = vm.id + active;
    context.setAttribute('aria-pressed', String(active));
    context.title = active ? '移除此条消息的主机上下文' : '附上当前主机';
    context.replaceChildren(
      icon('vm'),
      span('ellipsis', (active ? '' : '关联 ') + vm.name),
      icon(active ? 'close' : 'plus'),
    );
  }
  function controls() {
    const model = engine();
    const pending = model?.remote === true && !approved.has(model.id);
    submit.disabled = requesting || !connected || !model || !input.value.trim() || pending && !allow.checked;
    provider.disabled = !!providerTask || requesting || !providers.length;
    reset.disabled = requesting || !!providerTask;
    if (currentPlan) {
      currentPlan.ok.disabled = currentPlan.cancel.disabled = requesting || !connected || actionBusy;
    }
  }
  function showProvider() {
    const model = engine();
    allow.checked = false;
    consent.hidden = !model?.remote || approved.has(model.id);
    qs('#meadow-disclosure').textContent = consent.hidden
      ? ''
      : '使用 ' + model.name + ' 时，仅发送当句需求和去标识化资源概况，可能产生费用。请勿输入密码等敏感信息。';
    hint.textContent = !model
      ? '没有可用的处理方式'
      : model.remote
      ? '云端处理 · 不附带日志或截图'
      : model.id === 'local'
      ? '本机离线指令 · 仅支持常用操作'
      : (model.note || '本机处理');
    provider.title = model?.note || hint.textContent;
    controls();
  }
  async function loadProviders() {
    if (providerTask) return;
    const init = generation;
    const task = api('/api/meadow');
    providerTask = task;
    hint.textContent = '正在查询可用的处理方式…';
    controls();
    try {
      const response = await task;
      if (init !== generation) return;
      providers = (Array.isArray(response.providers) ? response.providers : []).filter((p) =>
        typeof p?.id === 'string' && typeof p?.name === 'string' && typeof p?.remote === 'boolean'
      );
      provider.replaceChildren();
      for (const p of providers) {
        const option = new Option(
          (p.id === 'local' ? '离线指令' : p.name) + (p.available ? '' : ' · 未配置'),
          p.id,
        );
        option.disabled = !p.available;
        option.title = p.note || '';
        provider.append(option);
      }
      const preferred = providers.find((p) => p.id === response.default && !p.remote && p.available) ||
        providers.find((p) => p.id === 'local' && !p.remote && p.available) || providers.find((p) => !p.remote && p.available);
      if (!preferred) throw new Error('没有可用的处理方式。');
      provider.value = preferred.id;
      showProvider();
    } catch {
      if (init !== generation) return;
      providers = [];
      provider.replaceChildren(new Option('暂不可用', ''));
      hint.replaceChildren('无法加载处理方式。', control('重试', null, 'text-link', loadProviders));
    } finally {
      if (providerTask === task) providerTask = null;
      controls();
    }
  }
  provider.addEventListener('change', showProvider);
  allow.addEventListener('change', controls);
  function adjustInput() {
    input.rows = 2;
    input.rows = Math.min(6, Math.max(2, Math.ceil(input.scrollHeight / 23)));
    controls();
  }
  input.addEventListener('input', adjustInput);
  input.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    if (!submit.disabled) form.requestSubmit();
  });
  function assistant() {
    return div('meadow-turn', div('meadow-author', icon('meadow'), 'Meadow'));
  }
  function finishPlan(label) {
    const plan = currentPlan;
    if (!plan) return;
    currentPlan = null;
    clearInterval(plan.timer);
    plan.ok.disabled = plan.cancel.disabled = true;
    plan.card.classList.add('inactive');
    plan.buttons.replaceChildren(span('muted', label));
    plan.clock.remove();
  }
  function preview(data, parent) {
    const plan = data.plan;
    const expires = Date.parse(plan?.expiresAt);
    if (
      !plan?.id || !plan?.title || !data.conversation || !Number.isFinite(expires) ||
      !Array.isArray(plan.details)
    ) {
      parent.append(note('操作预览不完整，未执行。请重新描述需求。'));
      return;
    }
    const details = el(
      'ul',
      '',
      ...plan.details.filter((x) => typeof x === 'string').map((x) => el('li', '', x)),
    );
    const clock = span('meadow-deadline', '');
    const cancel = control('放弃', null, 'btn compact', () => decide(false));
    const ok = control(plan.confirmLabel || '确认执行', null, 'btn compact primary', () => decide(true));
    ok.dataset.meadow = 'confirm';
    cancel.dataset.meadow = 'cancel';
    const buttons = div('meadow-plan-actions', cancel, ok);
    const card = div(
      'meadow-plan',
      div('meadow-plan-label', icon('shield'), '操作预览', clock),
      el('strong', '', plan.title),
      details,
      buttons,
    );
    parent.append(card);
    const item = { plan, card, expires, conversation: data.conversation, buttons, ok, cancel, clock };
    currentPlan = item;
    function countdown() {
      if (currentPlan !== item) return;
      const remaining = Math.ceil((expires - Date.now()) / 1000);
      if (remaining <= 0) finishPlan('方案已过期，未执行。');
      else {clock.textContent = Math.floor(remaining / 60) + ':' + String(remaining % 60).padStart(2, '0') +
          ' 后失效';}
    }
    item.timer = setInterval(countdown, 1000);
    countdown();
    controls();
  }
  function taskNode(headline) {
    const card = div('meadow-job');
    const heading = el('strong', '', headline || '操作进度');
    const label = status('已受理', 'starting');
    const body = el('p', '');
    const targets = div('meadow-links');
    card.append(div('meadow-job-header', heading, label), body, targets);
    const update = (data) => {
      const done = data.kind === 'done', failed = data.kind === 'failed';
      label.className = 'status ' + (done ? 'ready' : failed ? 'error' : 'starting');
      label.textContent = done ? '已完成' : failed ? '未完成' : data.kind === 'accepted' ? '已受理' : '进行中';
      if (body.textContent !== data.text) body.textContent = data.text || '';
      if (data.links?.length) targets.replaceChildren(...links(data.links).childNodes);
    };
    return { card, update };
  }
  function taskBadge() {
    const active = Array.from(tasks.values()).filter((t) => !t.done).length;
    jobsButton.hidden = !tasks.size;
    jobsButton.querySelector('span').textContent = active || tasks.size;
    jobsButton.title = active ? active + ' 项操作进行中' : '查看任务记录';
    entry.classList.toggle('in-progress', active > 0);
  }
  function track(data, parent, headline) {
    const id = data.job;
    if (typeof id !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(id)) {
      parent.append(note('服务未返回有效的任务标识，请到目标页核对状态。'));
      return;
    }
    const existing = tasks.get(id);
    if (existing) {
      parent.append(existing.inline.card);
      return;
    }
    const inline = taskNode(headline), summary = taskNode(headline);
    parent.append(inline.card);
    taskList.prepend(summary.card);
    const task = { inline, summary, done: false, timer: null };
    tasks.set(id, task);
    const update = (result) =>
      maintainScroll(() => {
        inline.update(result);
        summary.update(result);
      });
    update(data);
    taskBadge();
    let failures = 0;
    async function progress() {
      if (tasks.get(id) !== task || task.done) return;
      try {
        const result = await api('/api/meadow/jobs/' + encoded(id));
        if (tasks.get(id) !== task) return;
        if (!['running', 'accepted', 'done', 'failed'].includes(result.kind)) throw new Error('任务状态未知');
        failures = 0;
        update(result);
        if (result.kind === 'done' || result.kind === 'failed') {
          task.done = true;
          taskBadge();
          refresh();
          if (panel.hidden) {
            toast(
              result.kind === 'failed' ? 'Meadow 任务未完成。' : 'Meadow 任务已完成。',
              result.kind === 'failed',
            );
          }
          return;
        }
      } catch {
        if (tasks.get(id) !== task) return;
        failures++;
        update({ kind: 'running', text: '暂时无法获取进度，正在重连。操作结果仍待确认。' });
      }
      task.timer = setTimeout(progress, Math.min(15000, 1400 * 2 ** failures));
    }
    task.timer = setTimeout(progress, 750);
  }
  function showThread(showJobs = false) {
    feed.hidden = showJobs;
    compose.hidden = showJobs;
    taskList.hidden = !showJobs;
    jobsButton.setAttribute('aria-pressed', String(showJobs));
    if (!showJobs) input.focus({ preventScroll: true });
  }
  jobsButton.addEventListener('click', () => showThread(taskList.hidden));
  async function exchange(path, payload, titleText, via) {
    if (requesting || loggedOut) return;
    const ticket = generation;
    requesting = true;
    controls();
    const node = assistant();
    const wait = div(
      'meadow-wait',
      span('meadow-pulse'),
      span('', via === 'chat' ? '正在理解需求' : '正在核对操作'),
    );
    node.append(wait);
    add(node);
    try {
      const data = await api('/api/meadow/' + path, payload, 'POST', via === 'chat' ? 80000 : 15000);
      if (ticket !== generation) return;
      wait.remove();
      if (typeof data.conversation === 'string' && data.conversation) conversation = data.conversation;
      if (data.kind === 'accepted' || data.kind === 'running') {
        track(data, node, titleText);
        refresh();
      } else {
        if (typeof data.text === 'string' && data.text) {
          node.append(el('p', data.kind === 'failed' ? 'meadow-failure' : '', data.text));
        }
        if (data.kind === 'plan' && via === 'chat') preview(data, node);
        else if (data.kind === 'done') refresh();
        if (data.links?.length) node.append(links(data.links));
        if (Array.isArray(data.suggestions) && data.kind !== 'plan') node.append(prompts(data.suggestions));
        if (!data.text && data.kind !== 'plan') node.append(sub('没有可展示的回复。'));
      }
    } catch (e) {
      if (ticket !== generation) return;
      wait.remove();
      node.append(note(e.message, via === 'confirm' ? ' 请先核对任务状态，避免重复执行。' : ''));
      if (via === 'chat') {
        node.append(control('放回输入框', 'write', 'text-link', () => {
          input.value = payload.text;
          adjustInput();
          input.focus();
        }));
      }
    } finally {
      if (ticket === generation) {
        requesting = false;
        controls();
        feed.scrollTop = feed.scrollHeight;
      }
    }
  }
  function decide(confirm) {
    const current = currentPlan;
    if (!current || requesting || !connected || actionBusy) return;
    if (Date.now() >= current.expires) {
      finishPlan('方案已过期，未执行。');
      return;
    }
    finishPlan(confirm ? '已确认，结果见下方。' : '已放弃此方案。');
    exchange(
      confirm ? 'confirm' : 'cancel',
      { conversation: current.conversation, planId: current.plan.id },
      current.plan.title,
      confirm ? 'confirm' : 'cancel',
    );
  }
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    const providerInfo = engine(), text = input.value.trim(), vm = associatedVM();
    if (requesting || !connected || !providerInfo || !text || submit.disabled) return;
    const payload = { text, provider: providerInfo.id };
    if (providerInfo.remote) {
      if (!approved.has(providerInfo.id) && !allow.checked) return;
      approved.add(providerInfo.id);
      payload.remoteConsent = true;
      showProvider();
    }
    if (vm) payload.instanceId = vm.id;
    else if (detached && activeVM()?.id === detached) payload.detached = true;
    if (conversation) payload.conversation = conversation;
    finishPlan('已被新消息替换。');
    if (!haveMessages) {
      feed.replaceChildren();
      haveMessages = true;
    }
    const user = div('meadow-user', vm ? span('meadow-target', icon('vm'), vm.name) : null, el('p', '', text));
    add(user);
    input.value = '';
    adjustInput();
    exchange('chat', payload, text, 'chat');
  });
  function newThread() {
    if (requesting) return;
    generation++;
    conversation = '';
    detached = '';
    welcomeKey = '';
    haveMessages = false;
    approved.clear();
    finishPlan('新对话已开始。');
    input.value = '';
    input.rows = 2;
    provider.value = providers.find((p) => p.id === 'local' && p.available)?.id || provider.value;
    showThread();
    showProvider();
    sync();
    if (!providers.length) loadProviders();
  }
  reset.addEventListener('click', newThread);
  function clear() {
    generation++;
    close();
    finishPlan('登录已失效。');
    for (const task of tasks.values()) clearTimeout(task.timer);
    tasks.clear();
    approved.clear();
    providers = [];
    providerTask = null;
    requesting = false;
    conversation = '';
    detached = '';
    welcomeKey = '';
    haveMessages = false;
    input.value = '';
    allow.checked = false;
    entry.disabled = true;
    feed.replaceChildren();
    taskList.replaceChildren();
    taskBadge();
  }
  function sync() {
    entry.disabled = !state || loggedOut;
    qs('#meadow-offline').hidden = connected;
    if (!panel.hidden) {
      syncContext();
      welcome();
    }
    controls();
  }
  globalThis.MeadowUI = { sync, clear };
  sync();
})();
