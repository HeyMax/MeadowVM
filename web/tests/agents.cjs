'use strict';
// All requests and clipboard writes are intercepted. Never touch local agents or VMs.
const { chromium } = require('playwright');
const path = require('node:path'),
  fs = require('node:fs'),
  assert = require('node:assert/strict');
const origin = 'http://127.0.0.1:18997',
  shots = process.env.MEADOWVM_UI_SCREENSHOTS;
const vm = 'v-0123456789ab';
const sample = (id, secs = 120) => ({
  id,
  client: 'codex',
  title: '创建测试服务器',
  details: ['主机名称 web-lab', '2 核 · 2 GiB 内存 · 12 GiB 系统盘', '允许联网（NAT），保留本机 SSH 入口。'],
  expiresAt: new Date(Date.now() + secs * 1000).toISOString(),
  confirmLabel: '确认创建',
});
const clients = [
  [
    'codex',
    'GPT · Codex',
    'shell',
    'codex mcp add meadowvm -- /opt/meadowvm/bin/meadowvm mcp --client codex',
  ],
  [
    'deepseek',
    'DeepSeek Harness',
    'yaml',
    'mcp_servers:\n  meadowvm:\n    command: "/opt/bin/meadowvm"\n    args: ["mcp", "--client", "deepseek"]',
  ],
  [
    'antigravity',
    'Antigravity',
    'json',
    JSON.stringify(
      {
        mcpServers: {
          meadowvm: {
            command: '/example/path/' + 'very-long-path'.repeat(24),
            args: ['mcp', '--client', 'antigravity'],
          },
        },
      },
      null,
      2,
    ),
  ],
  [
    'claude',
    'Claude Code',
    'shell',
    'claude mcp add meadowvm -- /opt/meadowvm/bin/meadowvm mcp --client claude',
  ],
].map(([id, name, format, snippet], i) => ({
  id,
  name,
  format,
  snippet,
  installCommand: i===1 || i===2 ? '/opt/meadowvm/bin/meadowvm agents install ' + id : undefined,
  available: i !== 2,
  steps: [
    format === 'shell' ? '打开终端，运行上面的命令。' : '打开客户端的 MCP 配置文件，合并上面的配置。',
    '重新打开客户端，让它列出云主机。',
    '回到这里检查是否有真实的工具调用。',
  ],
}));
async function run(browser) {
  const p = await browser.newPage({
    viewport: { width: 1370, height: 900 },
    locale: 'zh-CN',
    reducedMotion: 'reduce',
    serviceWorkers: 'block',
  });
  p.setDefaultTimeout(6500);
  await p.addInitScript(() => {
    window.clip = '';
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (value) => {
          window.clip = value;
        },
      },
    });
  });
  const errors = [],
    writes = [];
  const state = {
    csrf: 'csrf',
    host: {
      name: '本机测试',
      os: 'darwin',
      arch: 'arm64',
      freeDiskGiB: 128,
      memoryMiB: 16384,
      cpus: 8,
      accelerator: 'hvf',
    },
    images: [],
    instances: [],
  };
  let proposals = [],
    jobDone = false,
    delay = 0,
    reads = 0,
    unauthorized = false,
    broken = false,
    disagree = false;
  p.on('pageerror', (e) => errors.push(e.message));
  await p.route('**/*', async (r) => {
    try {
      const req = r.request(),
        u = new URL(req.url()),
        name = u.pathname;
      assert.equal(u.origin, origin);
      if (!name.startsWith('/api/')) {
        if (name === '/viewer.js') return r.fulfill({ path: path.join(__dirname, 'fake-desktop.js') });
        const file = name === '/' ? 'index.html' : name.slice(1);
        assert.ok(
          [
            'index.html',
            'agents.js',
            'agents.css', 'fleet.css', 'fleet.js',
            'app.js',
            'meadow.js',
            'meadow.css',
            'style.css',
            'mark.svg',
          ].includes(file),
        );
        return r.fulfill({
          path: path.join(__dirname, '..', file),
          headers: {
            'Content-Security-Policy':
              "default-src 'self';script-src 'self';style-src 'self';object-src 'none'",
          },
        });
      }
      const reply = (data, status = 200) => r.fulfill({ json: data, status });
      if (name === '/api/session') return reply({ accessToken: 'test' });
      assert.equal(req.headers().authorization, 'Bearer test');
      if (name === '/api/state') return reply(state);
      if (name === '/api/macos') return reply({ available: false });
      if (name === '/api/instances/' + vm + '/desktop') return reply({ ticket: 'test-viewer' });
      if (name === '/api/agents') {
        ++reads;
        assert.equal(req.method(), 'GET');
        const current = JSON.parse(JSON.stringify({ clients, proposals }));
        if (delay) await new Promise((done) => setTimeout(done, delay));
        if (unauthorized) return reply({ error: 'expired' }, 401);
        if (broken) return reply({ error: '模拟服务暂不可用' }, 503);
        return reply(current);
      }
      if (name.startsWith('/api/agents/jobs/')) {
        if (name.endsWith('fail')) return reply({ kind: 'failed', text: '请求失败，资源不足。' });
        return reply(
          jobDone
            ? {
                kind: 'done',
                text: '测试机已经就绪',
                links: [
                  { href: '#vm/' + vm + '/desktop', label: '查看桌面' },
                  { href: 'javascript:alert(1)', label: '绕过限制' },
                ],
              }
            : { kind: 'running', text: '正在准备系统盘' },
        );
      }
      if (['/api/agents/confirm', '/api/agents/cancel'].includes(name)) {
        const body = req.postDataJSON();
        assert.equal(req.headers()['x-meadowvm-csrf'], 'csrf');
        assert.equal(req.method(), 'POST');
        assert.deepEqual(Object.keys(body), ['id']);
        assert(proposals.some((x) => x.id === body.id));
        writes.push([name, body.id]);
        if (disagree) return reply({ error: '该方案已在其他页面处理。' }, 409);
        if (name.endsWith('cancel')) return reply({ kind: 'answer', text: '已取消本次方案。' });
        return reply({
          kind: 'accepted',
          text: '已提交',
          job: body.id === 'p-fail' ? 'j-fail' : 'j-ok',
        });
      }
      assert.fail(req.method() + ' ' + name);
    } catch (e) {
      errors.push(String(e));
      await r.abort().catch(() => {});
    }
  });
  const click = (sel) => p.locator(sel).first().click();
  const wait = (sel) => p.locator(sel).first().waitFor();
  const refresh = async () => {
    await click('[data-agent-refresh]');
    await wait('[data-agent-refresh]:enabled');
  };
  const screenshot = async (label) => {
    const wide = await p.evaluate(() => [innerWidth, document.documentElement.scrollWidth]);
    assert.equal(wide[0], wide[1], label + ' overflow');
    if (shots)
      await p.screenshot({
        path: path.join(shots, label + '.png'),
        fullPage: true,
        animations: 'disabled',
      });
  };
  try {
    await p.goto(origin + '/#token=test', { waitUntil: 'networkidle' });
    await click('#nav-agents');
    await wait('[data-agent-copy=codex]');
    assert.equal(await p.locator('[data-agent-client]').count(), 4);
    await screenshot('agents-main');
    for (const c of clients) {
      await click('[data-agent-client=' + c.id + ']');
      if (c.installCommand) {
        await click('[data-agent-install=' + c.id + ']');
        assert.equal(await p.evaluate(() => window.clip), c.installCommand);
        await click('.agent-manual summary');
      }
      await click('[data-agent-copy=' + c.id + ']');
      assert.equal(await p.evaluate(() => window.clip), c.snippet);
    }
    assert.equal(writes.length, 0);
    clients[0].connectedAt = new Date().toISOString();
    clients[0].calledAt = new Date().toISOString();
    clients[0].lastTool = 'list_instances';
    await click('[data-agent-client=codex]');
    await refresh();
    await p.getByText('list_instances', { exact: true }).waitFor();
    await click('[data-agent-example=codex]');
    assert.match(await p.evaluate(() => window.clip), /MeadowVM/);
    proposals = [sample('p-1')];
    await refresh();
    await wait('[data-agent-confirm=p-1]');
    await screenshot('agents-approval');
    // The identity changes while the original card is still visible.
    proposals[0].details = ['不同的目标'];
    await click('[data-agent-confirm=p-1]');
    await p.getByText('不同的目标').waitFor();
    assert.equal(writes.length, 0);
    proposals = [sample('p-stale', 0.8)];
    await refresh();
    await wait('[data-agent-confirm=p-stale]');
    delay = 1000;
    await click('[data-agent-confirm=p-stale]');
    await p.locator('[data-agent-proposal=p-stale]').waitFor({ state: 'detached' });
    await wait('[data-agent-refresh]:enabled');
    delay = 0;
    assert.equal(writes.length, 0);
    proposals = [sample('p-2'), sample('p-3')];
    proposals[1].title = '<img src=x onerror=alert(1)>';
    await refresh();
    assert.equal(await p.locator('#agent-review img').count(), 0);
    await click('[data-agent-cancel=p-3]');
    await p.getByText('已取消本次方案。', { exact: true }).waitFor();
    await wait('[data-agent-confirm=p-2]:enabled');
    await p.locator('[data-agent-confirm=p-2]').evaluate((b) => {
      b.click();
      b.click();
    });
    await p.getByText('正在准备系统盘', { exact: true }).waitFor();
    await refresh();
    assert.equal(await p.locator('#agent-review [data-agent-confirm]').count(), 0);
    assert.deepEqual(writes, [
      ['/api/agents/cancel', 'p-3'],
      ['/api/agents/confirm', 'p-2'],
    ]);
    jobDone = true;
    await p.getByText('测试机已经就绪', { exact: true }).waitFor();
    assert.equal(await p.locator('[data-agent-job=j-ok] a').count(), 1);
    await screenshot('agents-jobs');
    proposals = [sample('p-fail')];
    await refresh();
    await click('[data-agent-confirm=p-fail]');
    await p.getByText('请求失败，资源不足。', { exact: true }).waitFor();
    proposals = [sample('p-conflict')];
    disagree = true;
    await refresh();
    await click('[data-agent-confirm=p-conflict]');
    await p
      .getByText(/该方案已在其他页面处理/)
      .first()
      .waitFor();
    await refresh();
    assert.equal(await p.locator('[data-agent-confirm=p-conflict]').count(), 0);
    disagree = false;
    proposals = [sample('p-offline')];
    await refresh();
    broken = true;
    await refresh();
    assert(await p.locator('[data-agent-confirm=p-offline]').isDisabled());
    broken = false;
    proposals = [];
    await refresh();
    await click('[data-agent-client=antigravity]');
    await click('[data-theme=dark]');
    await p.setViewportSize({ width: 390, height: 844 });
    await screenshot('agents-mobile-dark');
    await p.setViewportSize({ width: 1370, height: 900 });
    await click('[data-theme=light]');
    state.instances = [
      {
        id: vm,
        name: 'demo',
        status: 'running',
        ready: true,
        desktop: true,
        cpus: 1,
        memoryMiB: 1024,
        diskGiB: 4,
        imageId: 'sample',
        network: 'isolated',
        snapshots: [],
        ports: [],
      },
    ];
    await click('#refresh');
    await wait('#recent-list a');
    await p.evaluate((id) => (location.hash = '#vm/' + id + '/desktop'), vm);
    await wait('#desktop-screen canvas');
    await click('#desktop-screen canvas');
    proposals = [sample('p-global')];
    await p.locator('#agent-alert a').waitFor({ timeout: 8500 });
    assert(
      await p.evaluate(
        () =>
          document.activeElement.matches('#desktop-screen canvas') &&
          viewerStats.mounts === 1 &&
          viewerStats.disconnects === 0,
      ),
    );
    await screenshot('agents-desktop-alert');
    await click('#agent-alert a');
    await wait('[data-agent-proposal=p-global]');
    assert.equal(await p.evaluate(() => viewerStats.disconnects), 1);
    await p.evaluate(() => {
      Object.defineProperty(document, 'hidden', { configurable: true, value: true });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    const before = reads;
    await p.waitForTimeout(5250);
    assert.equal(reads, before);
    await p.evaluate(() => {
      delete document.hidden;
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await wait('[data-agent-refresh]:enabled');
    unauthorized = true;
    await click('[data-agent-refresh]');
    await wait('.login');
    assert.equal(await p.locator('[data-agent-confirm]').count(), 0);
    assert(await p.locator('#agent-alert').isHidden());
    assert.equal(writes.length, 4);
    assert.deepEqual(errors, []);
    console.log(
      'PASS four clients, actual handshake, preflight changes, expiry, reject, double-click, jobs, conflict, mobile, hidden tab, desktop focus, logout',
    );
  } finally {
    await p.close();
    if (errors.length) throw new Error(errors.join('\n'));
  }
}
(async () => {
  if (shots) fs.mkdirSync(shots, { recursive: true });
  const b = await chromium.launch({
    headless: true,
    executablePath: process.env.MEADOWVM_CHROMIUM || undefined,
  });
  try {
    await run(b);
  } finally {
    await b.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
