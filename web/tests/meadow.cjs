'use strict';
// Pure browser interaction. All traffic, including /api/meadow, is intercepted.
const path = require('node:path'), fs = require('node:fs'), assert = require('node:assert/strict');
const { chromium } = require('playwright');
const origin = 'http://127.0.0.1:18997', shots = process.env.MEADOWVM_UI_SCREENSHOTS;
const id = 'v-0123456789ab';
async function test(browser) {
  const p = await browser.newPage({
    viewport: { width: 1390, height: 830 },
    reducedMotion: 'reduce',
    locale: 'zh-CN',
    serviceWorkers: 'block',
  });
  const seen = [], errors = [];
  let plan = 0, confirmed = 0, allowJobs = false, jobNext = 0;
  const state = {
    csrf: 'sample',
    host: { name: 'meadow.test', arch: 'arm64', os: 'linux', memoryMiB: 8192, cpus: 4, freeDiskGiB: 111 },
    images: [{
      id: 'alpine-3.25.1',
      name: 'Alpine Linux 3.25.1',
      status: 'ready',
      size: 1024,
      arch: 'arm64',
      support: 'tested',
      family: 'Alpine',
    }],
    instances: [],
  };
  p.setDefaultTimeout(4500);
  p.on('pageerror', (e) => errors.push(e.message));
  await p.route('**/*', async (r) => {
    try {
      const req = r.request(), url = new URL(req.url()), name = url.pathname;
      assert.equal(url.origin, origin);
      if (!name.startsWith('/api/')) {
        if (name === '/viewer.js') return r.fulfill({ path: path.join(__dirname, 'fake-desktop.js') });
        const file = name === '/' ? 'index.html' : name.slice(1);
        assert.ok(['index.html', 'style.css', 'app.js', 'meadow.js', 'meadow.css', 'agents.js', 'agents.css', 'fleet.css', 'fleet.js', 'mark.svg'].includes(file));
        return r.fulfill({
          path: path.resolve(__dirname, '..', file),
          headers: {
            'Content-Security-Policy':
              "default-src 'self';script-src 'self';style-src 'self';form-action 'none'",
          },
        });
      }
      const body = req.postDataJSON();
      if (name === '/api/session') return r.fulfill({ json: { accessToken: 'sample' } });
      assert.equal(req.headers().authorization, 'Bearer sample');
      if (req.method() !== 'GET') assert.equal(req.headers()['x-meadowvm-csrf'], 'sample');
      if (name === '/api/state') return r.fulfill({ json: state });
      if (name === '/api/agents') return r.fulfill({ json: { clients: [], proposals: [] } });
      if (name === '/api/macos') {
        return r.fulfill({ json: { available: false, reason: '仅支持配有原生组件的 Apple 芯片 Mac。' } });
      }
      if (name === '/api/instances/' + id + '/desktop') return r.fulfill({ json: { ticket: 'test-viewer' } });
      if (name === '/api/meadow') {
        return r.fulfill({
          json: {
            default: 'local',
            providers: [
              { id: 'local', name: '离线指令', available: true, remote: false },
              { id: 'cloud', name: '测试云模型', available: true, remote: true },
              { id: 'off', name: '未配置模型', available: false, remote: true },
            ],
          },
        });
      }
      const reply = (data) => r.fulfill({ json: { conversation: 'test-session', ...data } });
      if (name === '/api/meadow/chat') {
        seen.push(body);
        assert.ok(
          Object.keys(body).every((k) =>
            ['text', 'instanceId', 'detached', 'provider', 'conversation', 'remoteConsent'].includes(k)
          ),
        );
        if (body.provider === 'cloud') assert.equal(body.remoteConsent, true);
        else assert.ok(!body.remoteConsent);
        if (body.text === '测试安全') {
          return reply({
            kind: 'answer',
            text: '<img src=x onerror=alert(1)>',
            links: [
              { label: 'bad', href: 'https://example.invalid/' },
              { label: 'bad', href: 'javascript:alert(1)' },
              { label: 'bad', href: '#vm/../foo' },
              { label: '去镜像库', href: '#images' },
            ],
          });
        }
        if (body.text === '看看现在有什么环境') {
          return reply({
            kind: 'answer',
            text: '这里有一台测试主机。',
            links: [{ label: '查看主机', href: '#vm/' + id + '/desktop' }],
          });
        }
        if (body.text === '继续') {
          return reply({ kind: 'clarify', text: '请指定要使用的主机。', suggestions: ['打开它的桌面'] });
        }
        const expiresAt = new Date(Date.now() + (body.text === '过期' ? 500 : 300000)).toISOString();
        return reply({
          kind: 'plan',
          text: '可以按下面的配置创建。',
          plan: {
            id: 'p-' + (++plan),
            title: '创建 Linux 桌面',
            details: [
              '名称为 studio-' + plan,
              '2 核 · 1.5 GiB 内存 · 8 GiB 系统盘',
              '默认联网（NAT），首次启动由宿主机下载桌面软件。',
            ],
            expiresAt,
            confirmLabel: '确认创建',
          },
        });
      }
      if (name === '/api/meadow/cancel') {
        assert.deepEqual(body, { conversation: 'test-session', planId: 'p-' + plan });
        return reply({ kind: 'done', text: '已放弃。' });
      }
      if (name === '/api/meadow/confirm') {
        assert.deepEqual(body, { conversation: 'test-session', planId: 'p-' + plan });
        confirmed++;
        return reply({ kind: 'accepted', text: '已提交，等待主机启动。', job: 'j-' + (++jobNext) });
      }
      if (name.startsWith('/api/meadow/jobs/')) {
        if (!allowJobs) return reply({ kind: 'running', text: '正在安装桌面组件。' });
        if (name.endsWith('2')) return reply({ kind: 'failed', text: '模拟安装失败。' });
        return reply({
          kind: 'done',
          text: '模拟桌面已就绪。',
          links: [{ label: '查看桌面', href: '#vm/' + id + '/desktop' }],
        });
      }
      assert.fail(req.method() + ' ' + name);
    } catch (e) {
      errors.push(String(e));
      await r.abort();
    }
  });
  const one = (s) => p.locator(s).first(), click = (s) => one(s).click(), wait = (s) => one(s).waitFor();
  const message = async (text) => {
    await one('#meadow-input').fill(text);
    await one('#meadow-input').press('Enter');
  };
  const shot = async (name) => {
    const { vw, w, chat, overflow } = await p.evaluate(() => ({
      vw: innerWidth,
      w: document.documentElement.scrollWidth,
      chat: document.querySelector('#meadow').clientWidth,
      overflow: document.querySelector('#meadow-feed').scrollWidth -
        document.querySelector('#meadow-feed').clientWidth,
    }));
    assert.equal(w, vw, name);
    assert.ok(overflow <= 1, name + ' chat overflow');
    if (vw < 800) assert.equal(chat, vw);
    if (shots) await p.screenshot({ path: path.join(shots, name + '.png'), animations: 'disabled' });
  };
  try {
    await p.goto(origin + '/#token=ticket', { waitUntil: 'networkidle' });
    await click('#ask-meadow');
    await wait('#meadow-provider:enabled');
    assert.equal(await one('#meadow-provider').inputValue(), 'local');
    await shot('meadow-empty');
    await click('.meadow-suggestion');
    assert.equal(seen.length, 0);
    await click('#meadow-send');
    await wait('[data-meadow=confirm]');
    await shot('meadow-plan');
    await message('内存改为 2G');
    await wait('.meadow-plan.inactive');
    await wait('[data-meadow=confirm]');
    assert.equal(await p.locator('[data-meadow=confirm]').count(), 1);
    assert.equal(seen[1].conversation, 'test-session');
    await click('[data-meadow=cancel]');
    await p.getByText('已放弃。', { exact: true }).waitFor();
    assert.equal(confirmed, 0);
    await message('过期');
    await p.getByText(/方案已过期/).waitFor();
    assert.equal(await p.locator('[data-meadow=confirm]').count(), 0);
    await message('测试安全');
    await p.getByText('去镜像库', { exact: true }).waitFor();
    assert.equal(
      await p.locator('#meadow-feed img,#meadow-feed [href^=http],#meadow-feed [href^=javascript]').count(),
      0,
    );
    assert.equal(await p.locator('#meadow-feed a').count(), 1);
    await click('#meadow-new');
    await one('#meadow-provider').selectOption('cloud');
    await one('#meadow-input').fill('继续');
    assert.ok(await one('#meadow-send').isDisabled());
    await one('#meadow-input').press('Enter');
    assert.equal(seen.length, 4);
    await shot('meadow-consent');
    await one('#meadow-allow').check();
    await click('#meadow-send');
    await p.getByText(/请指定要使用的主机/).waitFor();
    assert.equal(seen[4].conversation, undefined);
    assert.equal(seen[4].remoteConsent, true);
    await click('#meadow-new');
    await one('#meadow-provider').selectOption('cloud');
    assert.ok(!await one('#meadow-allow').isChecked());
    await one('#meadow-provider').selectOption('local');
    for (const prompt of ['创建桌面', '再建一台']) {
      await message(prompt);
      await wait('[data-meadow=confirm]');
      await click('[data-meadow=confirm]');
      await wait('#meadow-new:enabled');
    }
    assert.equal(confirmed, 2);
    await click('#meadow-jobs');
    await wait('#meadow-job-list .meadow-job');
    assert.equal(await p.locator('#meadow-job-list .meadow-job').count(), 2);
    allowJobs = true;
    await wait('#meadow-job-list .status.ready');
    await wait('#meadow-job-list .status.error');
    await shot('meadow-results');
    state.instances = [{
      id,
      name: 'studio-1',
      status: 'running',
      desktop: true,
      workstation: true,
      setup: 'ready',
      ready: true,
      imageId: 'alpine-3.25.1',
      cpus: 2,
      memoryMiB: 1536,
      diskGiB: 8,
    }];
    await click('#refresh');
    await wait('.instance');
    await click('#meadow-job-list a');
    await wait('#desktop-status.running');
    await click('#meadow-jobs');
    await wait('#meadow-context');
    await message('打开它的桌面');
    await wait('[data-meadow=confirm]');
    assert.equal(seen.at(-1).instanceId, id);
    await click('#meadow-close');
    await click('#ask-meadow');
    await click('#meadow-context');
    await message('看看现在有什么环境');
    await wait('#meadow-feed a[href$="/desktop"]');
    assert.equal(seen.at(-1).instanceId, undefined);
    assert.equal(seen.at(-1).detached, true);
    assert.equal(await p.evaluate(() => viewerStats.mounts), 1);
    await p.setViewportSize({ width: 375, height: 760 });
    await shot('meadow-mobile');
    await p.keyboard.press('Escape');
    await one('#meadow').waitFor({ state: 'hidden' });
    await click('#ask-meadow');
    await click('#meadow-new');
    await shot('meadow-mobile-empty');
    const storage = await p.evaluate(() => JSON.stringify({ a: localStorage, b: sessionStorage }));
    assert.ok(
      !storage.includes('studio-1') && !storage.includes('创建桌面') && !storage.includes('test-session'),
    );
    assert.deepEqual(errors, []);
    console.log(
      'PASS chat context, consent, replacement, cancel, expiry, two jobs, links, desktop continuity, compact UI',
    );
  } finally {
    await p.close();
  }
}
(async () => {
  if (shots) fs.mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.MEADOWVM_CHROMIUM || undefined,
  });
  try {
    await test(browser);
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
