'use strict';

// Isolated UI smoke test. See README.md. Intercept every request, including static files.
const assert = require('node:assert/strict');
const path = require('node:path');
const fs = require('node:fs');
const { chromium } = require('playwright');
const root = path.resolve(__dirname, '..');
const origin = 'http://127.0.0.1:18997';
const output = process.env.MEADOWVM_UI_SCREENSHOTS;
const now = '2026-03-04T05:06:07Z';

function fixture() {
  const image = {
    id: 'alpine-3.25.1',
    name: 'Alpine Linux 3.25.1',
    family: 'Alpine',
    support: 'tested',
    source: 'https://alpinelinux.org/',
    published: '2026-12-15',
    references: 0,
    cachedBytes: 0,
    minMemoryMiB: 512,
    minDiskGiB: 2,
    arch: 'arm64',
    status: 'missing',
    size: 64 * 1024 * 1024,
    user: 'demo',
  };
  const host = {
    name: 'meadowvm.test',
    cpus: 8,
    memoryMiB: 16384,
    freeDiskGiB: 323,
    os: 'linux',
    arch: 'arm64',
    accelerator: 'kvm',
    version: 'test',
  };
  const state = {
    host,
    images: [image],
    instances: [],
    volumes: [],
    backups: [],
    media: [],
    csrf: 'test-csrf',
  };
  const writes = [], errors = [];
  let saved = null;
  const flags = { expire: false, conflict: false };
  async function serve(route) {
    const req = route.request(), uri = new URL(req.url()), url = uri.pathname, method = req.method();
    assert.equal(uri.origin, origin);
    if (!url.startsWith('/api/')) {
      const name = url === '/' ? 'index.html' : url.slice(1);
      if (name === 'viewer.js') return route.fulfill({ path: path.join(__dirname, 'fake-desktop.js') });
      assert.ok(['index.html', 'app.js', 'style.css', 'mark.svg', 'meadow.js', 'meadow.css', 'agents.js', 'agents.css'].includes(name));
      return route.fulfill({
        path: path.join(root, name),
        headers: {
          'Content-Security-Policy':
            "default-src 'self';object-src 'none';form-action 'none';frame-ancestors 'none'",
        },
      });
    }
    const data = req.headers()['content-type'] === 'application/octet-stream' ? null : req.postDataJSON();
    if (url === '/api/session') {
      assert.equal(method, 'POST');
      assert.deepEqual(data, { token: 'ticket' });
      return route.fulfill({ json: { accessToken: 'test-access' } });
    }
    assert.equal(req.headers().authorization, 'Bearer test-access');
    if (flags.expire) return route.fulfill({ status: 401, json: { error: 'test: expired' } });
    if (method === 'GET') {
      if (url === '/api/agents') return route.fulfill({ json: { clients: [], proposals: [] } });
      if (url === '/api/macos') {
        if (flags.native) return route.fulfill({ json: { available: true, installed: false, running: false } });
        return route.fulfill({ json: { available: false, reason: '仅支持预装原生组件的 Apple 芯片 Mac。' } });
      }
      if (url === '/api/state') {
        if (flags.delayInventory > 0) {
          flags.delayInventory--;
          return route.fulfill({ json: { ...state, instances: [] } });
        }
        return route.fulfill({ json: state });
      }
      if (url === '/api/events') {
        return route.fulfill({ json: { events: [{ id: 'v-1', time: now, action: 'start', result: 'ok' }] } });
      }
      if (url === '/api/instances/v-1/log') {
        return route.fulfill({ json: { log: '\x1b[1mReady\x1b[0m\n<img src=x onerror=alert(1)>' } });
      }
      assert.fail('Unexpected GET ' + url);
    }
    assert.equal(req.headers()['x-meadowvm-csrf'], state.csrf);
    if (url === '/api/images/test-os/import') {
      assert.equal(req.headers()['content-type'], 'application/octet-stream');
      writes.push('POST ' + url);
      const img = state.images.find((i) => i.id === 'test-os');
      img.cachedBytes = 65536;
      img.status = 'ready';
      img.verifiedAt = now;
      return route.fulfill({ json: { ok: true } });
    }
    if (url === '/api/instances/v-1/payload' && method === 'POST') {
      assert.equal(req.headers()['content-type'], 'application/octet-stream');
      const vm = state.instances[0];
      assert.equal(vm.status, 'stopped');
      assert.ok(!vm.payloadBytes);
      vm.payloadBytes = 2048;
      writes.push('POST ' + url);
      return route.fulfill({ json: { ok: true } });
    }
    if (url === '/api/media') {
      assert.equal(req.headers()['content-type'], 'application/octet-stream');
      assert.equal(uri.searchParams.get('name'), 'Win11 ARM.iso');
      assert.equal(uri.searchParams.get('windows'), 'true');
      const item = {
        id: 'iso-win',
        arch: host.arch,
        name: 'Win11 ARM.iso',
        size: 4096,
        sha256: 'a'.repeat(64),
        windows: true,
      };
      state.media.push(item);
      writes.push('POST /api/media');
      return route.fulfill({ json: item });
    }
    assert.equal(req.headers()['content-type'], 'application/json');
    if (flags.conflict) return route.fulfill({ status: 409, json: { error: '测试冲突，应保留表单' } });
    const key = method + ' ' + url, v = state.instances[0], disk = state.volumes[0];
    writes.push(key);
    switch (key) {
      case 'POST /api/macos/open':
        assert.ok(flags.native);
        break;
      case 'POST /api/windows-driver':
        state.media.push({id: 'iso-59aeb6a680cb7ffc', name:'NetKVM.iso', arch:'arm64', windows:false, size:581632});
        break;
      case 'POST /api/secure-boot':
        host.secureBootPreparing = true;
        host.secureBootError = '';
        break;
      case 'POST /api/images/test-os/verify':
        state.images.find((i) => i.id === 'test-os').status = 'verifying';
        break;
      case 'DELETE /api/images/test-os': {
        const image = state.images.find((i) => i.id === 'test-os');
        assert.equal(image.references, 0);
        image.cachedBytes = 0;
        image.status = 'missing';
        break;
      }
      case 'POST /api/instances/v-1/setup':
        assert.equal(v.setup, 'error');
        assert.equal(v.status, 'running');
        v.setup = 'waiting';
        v.setupMessage = '等待 SSH 就绪';
        break;
      case 'POST /api/instances':
        if (data.workstation) {
          assert.deepEqual(data, {
            name: 'studio-1',
            imageId: 'alpine-3.25.1',
            cpus: 2,
            memoryMiB: 1536,
            diskGiB: 8,
            workstation: true,
            desktop: true,
          });
          state.instances = [{
            ...data,
            id: 'v-1',
            createdAt: now,
            status: 'running',
            ready: false,
            setup: 'waiting',
            setupMessage: '正在准备 Linux 系统',
            network: 'isolated',
            snapshots: [],
            ports: [],
            sshPort: 2250,
          }];
          return route.fulfill({ status: 202, json: state.instances[0] });
        }
        if (data.imageId === 'iso-win') {
          assert.deepEqual(data, {
            name: 'cloud-1',
            imageId: 'iso-win',
            useNetKVM: true,
            desktop: true,
            cpus: 4,
            memoryMiB: 8192,
            diskGiB: 80,
          });
          flags.delayInventory = 2;
          state.instances = [{
            ...data,
            id: 'v-1',
            createdAt: now,
            status: 'running',
            iso: true,
            windows: true,
            ready: false,
            mediaAttached: true,
            ports: [],
            snapshots: [],
            network: 'isolated',
          }];
          return route.fulfill({ status: 202, json: state.instances[0] });
        }
        assert.deepEqual(data, {
          name: 'cloud-1',
          imageId: image.id,
          cpus: 1,
          memoryMiB: 1024,
          diskGiB: 8,
          ...(flags.cloudDesktop ? { desktop: true } : {}),
        });
        state.instances.push({
          ...data,
          id: 'v-1',
          createdAt: now,
          status: 'running',
          ready: true,
          sshPort: 2222,
          sshCommand: 'ssh demo@127.0.0.1 -p 2222',
          usedBytes: 5000000,
          snapshots: [],
          ports: [],
          network: 'isolated',
        });
        return route.fulfill({ status: 202, json: state.instances[0] });
      case 'DELETE /api/instances/v-1/payload':
        assert.equal(v.payloadBytes, 2048);
        v.payloadBytes = 0;
        break;
      case 'POST /api/instances/v-0123456789ab/desktop':
      case 'POST /api/instances/v-1/desktop':
        assert.equal(v.desktop, true);
        return route.fulfill({ json: { ticket: flags.failViewer ? '' : 'test-viewer' } });
      case 'POST /api/instances/v-1/eject':
        assert.equal(v.status, 'stopped');
        v.mediaAttached = false;
        break;
      case 'DELETE /api/media/iso-win':
        assert.ok(!v.mediaAttached);
        state.media = [];
        break;
      case 'PATCH /api/instances/v-1':
        assert.equal(v.status, 'stopped');
        if (v.windows) {
          assert.equal(data.windowsNIC, 'virtio');
          assert.equal(data.driverImageId, 'iso-driver');
          assert.equal(data.network, 'isolated');
          Object.assign(v, data);
          break;
        }
        assert.deepEqual(data, {
          cpus: 2,
          memoryMiB: 2048,
          network: 'nat',
          ports: [{ host: 18080, guest: 80 }],
        });
        Object.assign(v, data);
        break;
      case 'POST /api/instances/v-1/backups':
        assert.equal(v.status, 'stopped');
        assert.deepEqual(data, { name: '备份 1' });
        saved = structuredClone(v);
        state.backups.push({
          id: 'b-1',
          name: data.name,
          instanceId: v.id,
          instanceName: v.name,
          createdAt: now,
          usedBytes: 4000000,
          status: 'ready',
        });
        break;
      case 'POST /api/backups/b-1/restore':
        assert.equal(state.instances.length, 0);
        assert.deepEqual(data, {});
        state.instances.push({
          ...saved,
          sshPort: 2223,
          sshCommand: 'ssh demo@127.0.0.1 -p 2223',
          network: 'isolated',
          ports: [],
          snapshots: [],
          status: 'stopped',
          ready: false,
        });
        break;
      case 'DELETE /api/backups/b-1':
        state.backups = [];
        break;
      case 'POST /api/instances/v-1/stop-setup':
        assert.deepEqual(data,{confirmInstance:v.id});
        assert.ok(v.setupStopAvailable && v.windows && v.mediaAttached);
        v.status='stopped';
        v.ready=false;
        v.shutdownPending=false;
        v.setupStopAvailable=false;
        v.error='';
        break;
      case 'POST /api/instances/v-1/stop':
      case 'POST /api/instances/v-1/force-stop':
        v.status = 'stopped';
        v.ready = false;
        break;
      case 'POST /api/instances/v-1/start':
      case 'POST /api/instances/v-1/restart':
        v.status = 'running';
        v.error = '';
        v.ready = true;
        break;
      case 'POST /api/instances/v-1/snapshots':
        assert.equal(v.status, 'stopped');
        assert.equal(data.name, '快照 1');
        v.snapshots.push({ ...data, id: 's-1', createdAt: now });
        break;
      case 'POST /api/instances/v-1/snapshots/s-1/restore':
        assert.equal(v.status, 'stopped');
        assert.equal(v.snapshots.length, 1);
        break;
      case 'DELETE /api/instances/v-1/snapshots/s-1':
        v.snapshots = [];
        break;
      case 'POST /api/volumes':
        assert.deepEqual(data, { name: 'data-1', sizeGiB: 10 });
        state.volumes.push({ ...data, id: 'd-1', usedBytes: 30000, createdAt: now });
        break;
      case 'POST /api/volumes/d-1/resize':
        assert.equal(data.sizeGiB, 20);
        disk.sizeGiB = data.sizeGiB;
        break;
      case 'POST /api/volumes/d-1/attach':
        assert.equal(data.instanceId, 'v-1');
        assert.equal(v.status, 'stopped');
        disk.instanceId = data.instanceId;
        break;
      case 'POST /api/volumes/d-1/detach':
        assert.equal(v.status, 'stopped');
        disk.instanceId = '';
        break;
      case 'DELETE /api/volumes/d-1':
        assert.ok(!disk.instanceId);
        state.volumes = [];
        break;
      case 'POST /api/images/alpine-3.25.1/download':
        image.status = 'downloading';
        image.downloaded = 1000000;
        break;
      case 'DELETE /api/instances/v-1':
        assert.equal(v.status, 'stopped');
        state.instances = [];
        break;
      default:
        assert.fail('Unexpected write ' + key);
    }
    return route.fulfill({ json: { ok: true } });
  }
  return {
    state,
    writes,
    errors,
    flags,
    async handle(route) {
      try {
        await serve(route);
      } catch (e) {
        errors.push(e);
        await route.abort();
      }
    },
  };
}

async function test(browser) {
  const page = await browser.newPage({
    viewport: { width: 1330, height: 812 },
    locale: 'zh-CN',
    colorScheme: 'light',
    reducedMotion: 'reduce',
    serviceWorkers: 'block',
  });
  const { state, writes, errors, flags, handle } = fixture();
  page.setDefaultTimeout(5000);
  page.on('pageerror', (e) => errors.push(e));
  page.on('dialog', async (d) => {
    errors.push(new Error('Unexpected dialog ' + d.message()));
    await d.dismiss();
  });
  await page.route('**/*', handle);
  const get = (selector) => page.locator(selector).first();
  const click = (selector) => get(selector).click();
  const action = (name) => click('[data-action="' + name + '"]');
  const tab = (name) => click('.tabs [href$="/' + name + '"]');
  const nav = async (name) => {
    if (page.viewportSize().width <= 760 && await get('#expand').isVisible()) await click('#expand');
    await click('#nav [href="#' + name + '"]');
    await page.waitForURL(origin + '/#' + name);
    await get('#nav [href="#' + name + '"][aria-current]').waitFor({ state: 'attached' });
  };
  const shot = async (name) => {
    const sizes = await page.evaluate(
      () => [document.documentElement.clientWidth, document.documentElement.scrollWidth],
    );
    assert.equal(sizes[0], sizes[1], name + ' horizontal overflow');
    if (output) {
      await page.screenshot({
        path: path.join(output, name + '.png'),
        fullPage: !(await get('dialog').isVisible()),
        animations: 'disabled',
      });
    }
  };
  const submit = async () => {
    await click('dialog button[type=submit]');
    await get('dialog').waitFor({ state: 'hidden' });
  };
  const guarded = async (name, wording) => {
    const before = writes.length;
    await action(name);
    await get('dialog[open]').waitFor();
    assert.match(await get('dialog').innerText(), wording);
    if (
      ['restore', 'detach', 'delete-snapshot', 'delete-volume', 'restore-backup', 'delete-backup', 'delete']
        .includes(name)
    ) {
      await shot('confirm-' + name);
    }
    await click('dialog .modal-foot [data-action=cancel]');
    assert.equal(writes.length, before, name + ' mutated on cancel');
    await action(name);
    await submit();
    assert.equal(writes.length, before + 1, name + ' did not submit exactly once');
  };
  const sync = async () => {
    const response = page.waitForResponse(origin + '/api/state');
    await action('refresh');
    await response;
  };
  try {
    await page.goto(origin + '/#token=ticket');
    await page.waitForLoadState('networkidle');
    assert.equal(page.url(), origin + '/');
    assert.equal(await page.evaluate(() => sessionStorage.getItem('meadowvm.session')), 'test-access');
    await shot('empty');
    await click('[data-theme=dark]');
    await shot('empty-dark');
    await click('[data-theme=light]');
    await click('main [data-action=create]');
    assert.ok(await get('#purpose-desktop').isChecked());
    assert.equal(await get('[name=name]').inputValue(), 'studio-1');
    await shot('form');
    await get('#purpose-desktop').focus();
    await page.keyboard.press('ArrowRight');
    assert.ok(await get('#purpose-server').isChecked());
    await page.keyboard.press('ArrowRight');
    assert.ok(await get('#purpose-iso').isChecked());
    await get('.no-media').waitFor();
    await page.keyboard.press('ArrowLeft');
    assert.ok(await get('#purpose-server').isChecked());
    assert.equal(await get('[name=name]').inputValue(), 'cloud-1');
    await shot('form-server');
    await get('[name=name]').fill('Bad name');
    await click('dialog button[type=submit]');
    assert.ok(await get('#form-error').isVisible());
    assert.equal(writes.length, 0);
    await get('[name=name]').fill('cloud-1');
    flags.conflict = true;
    await click('dialog button[type=submit]');
    await page.getByText('测试冲突，应保留表单').waitFor();
    assert.equal(await get('[name=name]').inputValue(), 'cloud-1');
    flags.conflict = false;
    await submit();
    await get('.tabs').waitFor();
    await shot('detail');
    assert.ok(await get('[data-action=configure]').isDisabled());
    assert.ok(await get('[data-action=backup]').isDisabled());
    await tab('ssh');
    await shot('ssh');
    await action('copy');
    await tab('log');
    await page.getByText(/Ready/).waitFor();
    await shot('log');
    assert.equal(await page.locator('#log img').count(), 0);
    assert.equal(await get('#log').innerText(), 'Ready\n<img src=x onerror=alert(1)>');
    await tab('snapshots');
    assert.ok(await get('[data-action=snapshot]').isDisabled());
    await guarded('restart', /重启/);
    await guarded('stop', /关机/);
    await action('snapshot');
    await submit();
    await get('.snap-row').waitFor();
    await shot('snapshots');
    await guarded('restore', /当前系统盘状态将被覆盖/);
    await guarded('delete-snapshot', /无法再通过该快照/);
    await tab('overview');
    await action('configure');
    const save = get('dialog button[type=submit]');
    assert.equal(await get('select[name=network]').inputValue(), 'isolated');
    await get('[name=cpus]').fill('2');
    await get('[name=memoryMiB]').fill('2048');
    await get('[name=network]').selectOption('nat');
    assert.ok(await save.isDisabled());
    assert.match(await get('.nat-warning').innerText(), /外网、宿主机和局域网/);
    await get('[name=trust]').check();
    await get('[name=network]').selectOption('isolated');
    assert.ok(await save.isEnabled());
    await get('[name=network]').selectOption('nat');
    assert.ok(await save.isDisabled());
    await get('[name=trust]').check();
    await action('add-port');
    await get('[name=host]').fill('2222');
    await get('[name=guest]').fill('80');
    await save.click();
    await page.getByText(/2222 已被占用/).waitFor();
    await get('[name=host]').fill('18080');
    await action('add-port');
    await page.locator('[name=host]').nth(1).fill('18080');
    await page.locator('[name=guest]').nth(1).fill('81');
    await save.click();
    await page.getByText(/18080 已被占用/).waitFor();
    await action('add-port');
    await action('add-port');
    assert.ok(await get('[data-action=add-port]').isDisabled());
    for (let i = 0; i < 3; i++) await page.locator('[data-action=remove-port]').last().click();
    await shot('network');
    await submit();
    await page.getByText('127.0.0.1:18080').waitFor();
    await tab('ssh');
    await get('.network-info').waitFor();
    assert.match(await get('.network-info').innerText(), /允许访问外网/);
    await tab('overview');
    await action('configure');
    assert.ok(await save.isDisabled());
    await page.keyboard.press('Escape');
    await action('backup');
    await shot('backup-create');
    await submit();
    await get('.backup-row').waitFor();
    assert.ok(await get('[data-action=restore-backup]').isDisabled());
    await shot('backup-locked');
    await nav('volumes');
    await action('create-volume');
    await submit();
    await guarded('resize', /扩容无法撤销/);
    await guarded('attach', /选择已关机的云主机/);
    await get('[data-action=detach]').waitFor();
    await shot('volumes');
    assert.equal(await page.locator('[data-action=delete-volume]').count(), 0);
    await nav('home');
    await shot('home');
    await page.fill('#query', 'nonexistent');
    assert.equal(await page.locator('.instance').count(), 0);
    await action('reset-filter');
    assert.equal(await page.locator('.instance').count(), 1);
    await click('main .identity');
    assert.ok(await get('[data-action=delete]').isDisabled());
    await action('start');
    await get('[data-action=stop]').waitFor();
    await nav('volumes');
    assert.ok(await get('[data-action=detach]').isDisabled());
    await nav('home');
    await click('main .identity');
    await guarded('force-stop', /直接断电/);
    await nav('volumes');
    flags.conflict = true;
    await action('detach');
    await click('dialog button[type=submit]');
    await page.getByText('测试冲突，应保留表单').waitFor();
    assert.equal(state.volumes[0].instanceId, 'v-1');
    assert.ok(await get('dialog button[type=submit]').isEnabled());
    await page.keyboard.press('Escape');
    flags.conflict = false;
    await guarded('detach', /数据会保留/);
    await guarded('delete-volume', /永久删除/);
    await nav('events');
    await get('.event-row').waitFor();
    await shot('events');
    await nav('images');
    await shot('images');
    await action('download');
    await get('progress').waitFor();
    await nav('host');
    await shot('host');
    await nav('home');
    await page.setViewportSize({ width: 375, height: 780 });
    await shot('phone-list');
    await click('main .identity');
    await shot('phone-detail');
    state.instances[0].status = 'error';
    state.instances[0].error = '模拟启动失败';
    await sync();
    await page.getByText('模拟启动失败').waitFor();
    await shot('phone-retry');
    await action('start');
    await get('[data-action=stop]').waitFor();
    assert.equal(await page.getByText('模拟启动失败').count(), 0);
    await guarded('stop', /关机/);
    await guarded('delete', /永久删除/);
    await get('.hero').waitFor();
    await shot('phone-empty');
    await click('main [data-action=create]');
    await shot('phone-form');
    await page.keyboard.press('Escape');
    await click('#expand');
    await nav('backups');
    await shot('phone-backups');
    state.instances = [{
      ...state.backups[0],
      name: 'cloud-1',
      id: 'v-collision',
      status: 'stopped',
      cpus: 1,
      memoryMiB: 1024,
      diskGiB: 8,
    }];
    await sync();
    await page.getByText('原名称已被占用').waitFor();
    assert.ok(await get('[data-action=restore-backup]').isDisabled());
    state.instances = [];
    await sync();
    await get('[data-action=restore-backup]:enabled').waitFor();
    await guarded('restore-backup', /端口映射将清空/);
    await page.getByText('原云主机仍存在').waitFor();
    await guarded('delete-backup', /永久删除/);
    await nav('home');
    await click('main .identity');
    assert.match(await get('.network-info').innerText(), /禁止出站/);
    assert.equal(await page.locator('.port-read').count(), 0);
    await action('configure');
    await action('add-port');
    await shot('phone-configure');
    await page.keyboard.press('Escape');
    await shot('phone-sidebar');
    await nav('volumes');
    state.volumes = [{
      name: 'long'.repeat(10),
      instanceId: null,
      id: 'd-2',
      sizeGiB: 512,
      usedBytes: 2345678,
    }];
    state.instances = [{
      name: 'cloud'.repeat(8),
      imageId: 'alpine-3.25.1',
      id: 'v-2',
      cpus: 6,
      memoryMiB: 16384,
      diskGiB: 50,
      status: 'creating',
      ready: false,
      sshPort: 44444,
      sshCommand: 'ssh ' + 'test'.repeat(100),
      snapshots: [],
      error: '<script>console.log(23)</script>',
    }];
    await sync();
    await get('.volume-row').waitFor();
    await shot('phone-volumes');
    await nav('home');
    await get('progress').waitFor();
    await shot('phone-progress');
    await click('main .identity');
    await shot('phone-progress-detail');
    await tab('ssh');
    await shot('phone-long-ssh');
    await page.setViewportSize({ width: 1220, height: 775 });
    await nav('home');
    await shot('progress');
    await click('[data-theme=dark]');
    await shot('progress-dark');
    await click('[data-theme=system]');
    state.instances = [];
    state.volumes = [];
    await sync();
    await get('.hero').waitFor();
    await action('quick-create');
    await get('.tabs').waitFor();
    assert.equal(state.instances[0].desktop, undefined);
    await guarded('stop', /关机/);
    await guarded('delete', /永久删除/);
    await get('.hero').waitFor();
    await click('main [data-action=create]');
    await get('#purpose-server').check();
    await get('input[name=desktop]').check();
    flags.cloudDesktop = true;
    flags.failViewer = true;
    await submit();
    await get('#desktop-status.error').waitFor();
    await shot('desktop-error');
    assert.ok(await get('[data-action=desktop-cad]').isDisabled());
    flags.failViewer = false;
    await action('desktop-reconnect');
    await get('#desktop-status.running').waitFor();
    await tab('ssh');
    await get('.command').waitFor();
    await tab('overview');
    await guarded('stop', /关机/);
    await guarded('delete', /永久删除/);
    await get('.hero').waitFor();
    await page.evaluate(() => {
      globalThis.viewerStats.mounts = 0;
      globalThis.viewerStats.disconnects = 0;
    });
    await nav('images');
    const dropped = await page.evaluateHandle(() => {
      const dt = new DataTransfer();
      dt.items.add(new File(['mock'], 'Linux.iso', { type: 'application/x-iso9660-image' }));
      return dt;
    });
    await page.dispatchEvent('.media-drop', 'drop', { dataTransfer: dropped });
    await get('dialog[open]').waitFor();
    assert.equal(await get('[name=windows]').isChecked(), false);
    await page.keyboard.press('Escape');
    await dropped.dispose();
    await page.locator('.media-drop input[type=file]').setInputFiles({
      name: 'Win11 ARM.iso',
      mimeType: 'application/x-iso9660-image',
      buffer: Buffer.alloc(4096),
    });
    assert.ok(await get('input[name=windows]').isChecked());
    await shot('import');
    await submit();
    await get('.media-row').waitFor();
    await shot('library');
    state.host.os = 'darwin';
    state.host.windowsAccelerator = 'tcg';
    state.host.windowsProblem = '缺少 swtpm';
    await sync();
    await page.getByText(/缺少 swtpm/).waitFor();
    assert.ok(await get('.media-row [data-action=create]').isDisabled());
    await shot('windows-disabled');
    state.host.windowsProblem = '';
    state.host.secureBootProblem = '缺少安全启动固件';
    await sync();
    await get('[data-action=secure-boot]').waitFor();
    assert.ok(await get('.media-row [data-action=create]').isDisabled());
    await action('secure-boot');
    await page.getByText('正在下载并校验固件…', { exact: true }).waitFor();
    assert.ok(await get('[data-action=secure-boot]').isDisabled());
    state.host.secureBootPreparing = false;
    state.host.secureBootError = '模拟校验失败';
    await sync();
    await get('.secure-error').waitFor();
    await shot('secure-error');
    await action('secure-boot');
    await page.getByText('正在下载并校验固件…', { exact: true }).waitFor();
    state.host.secureBootProblem = '';
    state.host.secureBootPreparing = false;
    await sync();
    await action('prepare-driver');
    await submit();
    await page.getByText(/VirtIO 驱动盘已就绪/).waitFor();
    assert.equal(await page.locator('[data-action=create][data-id=iso-59aeb6a680cb7ffc]').count(),0);
    await get('.media-row [data-action=create]:enabled').waitFor();
    await click('.media-row [data-action=create]');
    assert.ok(await get('input[name=desktop]').isChecked());
    assert.ok(await get('input[name=desktop]').isDisabled());
    assert.equal(await get('[name=memoryMiB]').getAttribute('min'), '4096');
    assert.equal(await get('[name=cpus]').getAttribute('min'), '2');
    assert.equal(await get('[name=diskGiB]').getAttribute('min'), '64');
    assert.match(await get('dialog').innerText(), /兼容模式.*软件模拟/);
    assert.ok(await get('input[name=useNetKVM]').isChecked());
    await shot('install-windows');
    await submit();
    await get('.windows-boot').waitFor();
    assert.match(page.url(), /#vm\/v-1\/desktop$/);
    assert.match(await get('.windows-boot').innerText(), /Press any key/);
    assert.ok(await get('.hero').isHidden());
    await shot('desktop-booting');
    await get('#desktop-status.running').waitFor();
    assert.equal(await page.locator('.tabs [href$="/ssh"],.tabs [href$="/snapshots"]').count(), 0);
    assert.ok(!(await get('main').innerText()).includes('等待 SSH'));
    assert.ok(await get('[data-action=stop]').isEnabled());
    await shot('desktop');
    await action('desktop-cad');
    await action('desktop-full');
    await get('.desktop-panel:fullscreen').waitFor();
    state.host.freeDiskGiB -= 10;
    state.instances[0].usedBytes = 1048576;
    await page.waitForResponse(origin + '/api/state', { timeout: 9000 });
    await shot('full');
    assert.equal(await page.evaluate(() => globalThis.viewerStats.mounts), 1);
    assert.equal(await page.evaluate(() => globalThis.viewerStats.cad), 1);
    assert.equal(await page.evaluate(() => Boolean(document.fullscreenElement)), true);
    await action('desktop-full');
    await get('.desktop-panel:fullscreen').waitFor({ state: 'detached' });
    await action('desktop-disconnect');
    await get('.screen-cover').waitFor();
    await action('desktop-reconnect');
    await get('#desktop-status.running').waitFor();
    await tab('overview');
    await get('[data-action=eject]').waitFor();
    assert.equal(await page.evaluate(() => globalThis.viewerStats.disconnects), 2);
    assert.ok(await get('[data-action=eject]').isDisabled());
    await page.getByText(/旧配置不支持安全启动/).waitFor();
    const oldWrites = writes.length;
    await page.getByRole('button', { name: '使用原安装盘新建安全虚拟机' }).click();
    assert.equal(await get('#image-select').inputValue(), state.instances[0].imageId);
    assert.notEqual(await get('dialog [name=name]').inputValue(), state.instances[0].name);
    assert.equal(await get('dialog [name=diskGiB]').getAttribute('min'), '64');
    await page.keyboard.press('Escape');
    assert.equal(writes.length, oldWrites);
    state.instances[0].secureBoot = true;
    await sync();
    await page.getByText('已配置安全启动固件', { exact: true }).waitFor();
    assert.equal(await page.locator('[data-action=backup]').count(), 0);
    state.instances[0].shutdownPending = true;
    state.instances[0].setupStopAvailable = true;
    state.instances[0].error = '关机请求已发送，虚拟机仍在运行';
    await sync();
    await nav('home');
    await get('.shutdown-help').waitFor();
    await shot('power-recovery');
    const priorWrites = writes.length;
    await click('.shutdown-help [data-action=force-stop]');
    assert.match(await get('dialog').innerText(), /直接断电/);
    await page.keyboard.press('Escape');
    await click('.shutdown-help [data-action=stop-setup]');
    assert.equal(await get('input[name=exitInstaller]').isChecked(),true);
    assert.match(await get('dialog').innerText(), /wpeutil shutdown/);
    await page.keyboard.press('Escape');
    assert.equal(writes.length,priorWrites);
    await click('main .identity');
    await guarded('stop', /退出 Windows 安装/);
    assert.equal(writes.at(-1),'POST /api/instances/v-1/stop-setup');
    await get('.shutdown-help').waitFor({state:'detached'});
    state.media.push({id:'iso-driver',name:'drivers.iso',arch:'arm64',windows:false});
    await sync();
    await action('configure');
    assert.equal(await get('[name=windowsNIC]').inputValue(), 'e1000e');
    await get('[name=windowsNIC]').selectOption('virtio');
    await get('[name=driverImageId]').selectOption('iso-driver');
    await shot('windows-network');
    await submit();
    await page.getByText(/网卡 · VirtIO/).waitFor();
    await nav('images');
    assert.ok(await get('[data-action=delete-media][data-id=iso-driver]').isDisabled());
    await nav('home');
    await click('main .identity');
    await tab('overview');
    state.instances[0].driverImageId = '';
    state.media.pop();
    await sync();
    await guarded('eject', /无法.*重新挂载/);
    await get('.game-payload input[type=file]').setInputFiles({
      name: 'build.zip',
      mimeType: 'application/zip',
      buffer: Buffer.alloc(2048),
    });
    await shot('payload-upload');
    await submit();
    await get('[data-action=remove-payload]').waitFor();
    assert.equal(await page.locator('[data-action=pick-payload]').count(), 0);
    await shot('payload');
    await guarded('remove-payload', /卸载测试光盘/);
    state.media = state.media.filter(m=>m.id!=='iso-59aeb6a680cb7ffc');
    await nav('images');
    await guarded('delete-media', /ISO 副本/);
    await nav('home');
    await click('main .identity');
    await guarded('delete', /永久删除/);
    await get('.hero').waitFor();
    await action('quick-desktop');
    await get('#desktop-status.running').waitFor();
    await get('.setup-waiting').waitFor();
    assert.equal(await get('.setup-info strong').innerText(), '等待桌面安装');
    await shot('desktop-waiting');
    const mounts = await page.evaluate(() => globalThis.viewerStats.mounts);
    const studio = state.instances[0];
    studio.ready = true;
    studio.setup = 'installing';
    studio.setupMessage = '正在准备桌面组件，首次安装需要几分钟';
    await sync();
    await page.getByText(/强制关机会中断/).waitFor();
    assert.ok(await get('[data-action=stop]').isDisabled());
    await shot('desktop-installing');
    await page.setViewportSize({ width: 375, height: 770 });
    await shot('phone-installing');
    studio.setup = 'error';
    studio.setupMessage = '请检查本机网络和数据目录中的 setup-v-1.log 后重试';
    await sync();
    await get('.setup-error').waitFor();
    await shot('phone-setup-error');
    await action('retry-setup');
    await get('.setup-waiting').waitFor();
    studio.setup = 'ready';
    studio.setupMessage = '桌面环境已准备好';
    await page.setViewportSize({ width: 1220, height: 775 });
    await sync();
    await get('.setup-ready').waitFor();
    assert.ok(await get('[data-action=stop]').isEnabled());
    assert.equal(await page.evaluate(() => globalThis.viewerStats.mounts), mounts);
    await shot('desktop-setup-ready');
    await tab('log');
    await page.getByText(/Ready/).waitFor();
    await tab('overview');
    await guarded('stop', /关机/);
    await guarded('delete', /永久删除/);
    await get('.hero').waitFor();
    state.instances = [{
      id: 'v-0123456789ab',
      name: 'demo',
      status: 'running',
      iso: true,
      desktop: true,
      ready: false,
      imageId: 'iso-win',
      mediaAttached: false,
    }];
    await page.goto(origin + '/index.html#token=ticket&desktop=v-0123456789ab', { waitUntil: 'networkidle' });
    await get('#desktop-status.running').waitFor();
    assert.equal(page.url(), origin + '/index.html#vm/v-0123456789ab/desktop');
    await page.goto(origin + '/#token=ticket&desktop=v-0123456789ab%2Fother', { waitUntil: 'networkidle' });
    assert.equal(page.url(), origin + '/');
    assert.equal(await page.locator('.desktop-panel').count(), 0);
    state.instances = [];
    flags.native = true;
    state.host.os = 'darwin';
    state.host.arch = 'arm64';
    state.images.push({
      ...state.images[0],
      family: 'ubuntu',
      id: 'ubuntu-26.04-test',
      status: 'missing',
      cachedBytes: 0,
      name: 'Ubuntu 26.04 LTS',
      minMemoryMiB: 1024,
      minDiskGiB: 4,
    }, {
      ...state.images[0],
      family: 'Demo',
      name: 'Demo 12',
      id: 'test-os',
      status: 'missing',
      size: 65536,
      support: 'preview',
      minMemoryMiB: 2048,
      minDiskGiB: 16,
      source: 'https://example.invalid/releases',
    }, {
      ...state.images[0],
      family: 'Demo',
      name: 'Demo 11',
      id: 'old-os',
      status: 'ready',
      deprecated: true,
      references: 2,
      cachedBytes: 4096,
      support: 'legacy',
      source: 'javascript:alert(1)',
    });
    await sync();
    await nav('images');
    await action('refresh');
    await get('#os-macos [data-action=open-mac]').waitFor();
    await action('open-mac');
    await get('#nav-create:enabled').waitFor();
    assert.equal(await page.locator('.catalog-row [href^=javascript]').count(), 0);
    await click('[data-action=create][data-id="ubuntu-26.04-test"]');
    assert.match(await get('dialog').innerText(), /等待网络就绪/);
    assert.equal(await get('[name=diskGiB]').inputValue(), '8');
    await page.keyboard.press('Escape');
    await get('#query').fill('demo');
    assert.equal(await page.locator('.catalog-row').count(), 2);
    await click('.catalog-row:has-text("Demo 11") summary');
    assert.ok(await get('[data-action=delete-image][data-id=old-os]').isDisabled());
    assert.equal(await page.locator('[data-action=create][data-id=old-os]').count(), 0);
    await click('[data-action=create][data-id=test-os]');
    assert.equal(await get('[name=memoryMiB]').getAttribute('min'), '2048');
    assert.equal(await get('[name=diskGiB]').inputValue(), '16');
    await page.keyboard.press('Escape');
    await click('.catalog-row:has-text("Demo 12") summary');
    await page.evaluate(() => scrollTo(0, 0));
    await shot('catalog-details');
    const picker = page.locator('.catalog-row:has-text("Demo 12") input[type=file]');
    await picker.setInputFiles({
      name: 'bad.qcow2',
      mimeType: 'application/octet-stream',
      buffer: Buffer.alloc(10),
    });
    assert.equal(await page.locator('dialog[open]').count(), 0);
    await picker.setInputFiles({
      name: 'test.qcow2',
      mimeType: 'application/octet-stream',
      buffer: Buffer.alloc(65536),
    });
    await submit();
    await get('[data-action=verify-image][data-id=test-os]:enabled').waitFor();
    await click('[data-action=verify-image][data-id=test-os]');
    await page.getByText('校验中', { exact: true }).waitFor();
    state.images.find((item) => item.id === 'test-os').status = 'ready';
    await sync();
    await get('[data-id=test-os][data-action=delete-image]:enabled').waitFor();
    await click('[data-id=test-os][data-action=delete-image]');
    await page.keyboard.press('Escape');
    assert.equal(state.images.find((item) => item.id === 'test-os').status, 'ready');
    await click('[data-id=test-os][data-action=delete-image]');
    await submit();
    await get('[data-action=download][data-id=test-os]').waitFor();
    await page.setViewportSize({ width: 375, height: 780 });
    await page.evaluate(() => scrollTo(0, 0));
    await shot('catalog-mobile');
    await page.setViewportSize({ width: 1220, height: 775 });
    await nav('home');
    state.host.problem = '环境测试，未安装 qemu-img';
    await sync();
    await get('.note').waitFor();
    await shot('environment');
    assert.ok(await get('#nav-create').isDisabled());
    await nav('host');
    await shot('host-warning');
    await page.reload({ waitUntil: 'networkidle' });
    assert.equal(await get('h1').textContent(), '宿主机');
    flags.expire = true;
    await action('refresh');
    await get('.login').waitFor();
    await shot('login');
    assert.equal(await page.evaluate(() => sessionStorage.getItem('meadowvm.session')), null);
    assert.equal(writes.filter((w) => w.startsWith('DELETE ')).length, 11);
    console.log(
      'PASS',
      writes.length,
      'writes, including',
      writes.filter((w) => w.startsWith('DELETE ')).length,
      'deletes',
    );
  } finally {
    await page.close();
    if (errors.length) throw new AggregateError(errors, 'Browser or mock API errors');
  }
}

(async () => {
  if (output) fs.mkdirSync(output, { recursive: true });
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.MEADOWVM_CHROMIUM || undefined,
  });
  console.log(
    'Node',
    process.version,
    'Playwright',
    require('playwright/package.json').version,
    'Chromium',
    browser.version(),
  );
  try {
    await test(browser);
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
