'use strict';
// This suite shares the console fixture. Intercept at context level so even
// the very first request from each popup is fulfilled locally.
const assert = require('node:assert/strict');
const path = require('node:path');

module.exports = async function testFleet(browser, fixture, origin, output) {
  const {state, handle, errors, flags} = fixture();
  const context = await browser.newContext({
    viewport: {width: 1270, height: 880}, reducedMotion: 'reduce', locale: 'zh-CN', serviceWorkers: 'block',
  });
  const p = await context.newPage();
  p.setDefaultTimeout(5000);
  p.on('pageerror', error => errors.push(error));
  const guest = 'v-0123456789ab';
  const endpoint = '/api/hosts/h-test';
  const target = 'http://127.0.0.1:38001';
  const cfg = {label: '开发机', address: 'office.example.invalid', user: 'demo', port: 22};
  const host = {id:'h-test', ...cfg, version:'0.6.0-preview', arch:'amd64', os:'linux', accelerator:'kvm',
    cpus:16, memoryMiB:32768, freeDiskGiB:127, online:true, checkedAt:'2026-03-04T05:06:07Z', instances:[
      {id: guest, name: 'desktop', status:'running', desktop:true, network:'nat', cpus:2, memoryMiB:2048, diskGiB:32},
      {id:'v-23456789abca', name: 'worker-02', status:'stopped', network:'isolated', cpus:1, memoryMiB:768, diskGiB:8},
    ]};
  const calls = [], opens = [];
  let hosts = [], listFailure = true, failure = true, offline = false, bad = '', localStarts = 0;
  const token = 'a'.repeat(64);
  const stopped = (id, name) => ({
    id, name, imageId:state.images[0].id, status:'stopped', network:'isolated', cpus:1,
    memoryMiB:768, diskGiB:8, ports:[], snapshots:[], createdAt:host.checkedAt,
  });
  const vm = stopped('v-000000000001','existing');
  state.instances = [vm, stopped('v-000000000002','leave-alone')];
  await context.route('**/*', async route => {
    try {
      const req = route.request(), url = new URL(req.url()), method = req.method(), name = url.pathname;
      if (url.origin === target) {
        assert.equal(name, '/');
        assert(!url.search && !req.headers().authorization);
        opens.push(true);
        return route.fulfill({contentType:'text/html',body:'<title>Mock remote</title><p>Remote</p>'});
      }
      assert.ok(url.origin === origin, 'unexpected navigation outside the intercepted fixture');
      if (!name.startsWith('/api/hosts') && !name.startsWith('/api/instances/' + vm.id + '/')) return handle(route);
      calls.push(method + ' ' + name);
      assert.equal(req.headers().authorization,'Bearer test-access');
      if (method !== 'GET') assert.equal(req.headers()['x-meadowvm-csrf'], state.csrf);
      const reply = (json, status=200) => route.fulfill({json,status});
      const data = req.postDataJSON();
      if (name === '/api/instances/' + vm.id + '/start-online') {
        assert.deepEqual(data,{confirmInstance:vm.id});
        localStarts++;
        vm.network = 'nat';
        vm.status = 'running';
        return reply({ok:true},202);
      }
      if (name === '/api/instances/' + vm.id + '/start') {
        assert.deepEqual(data,{});
        vm.status = 'running';
        return reply({ok:true},202);
      }
      if (name === '/api/hosts' && method === 'GET') {
        return listFailure ? reply({error:'模拟列表错误'},503) : reply({hosts,remote:false});
      }
      if (name === '/api/hosts' && method === 'POST') {
        assert.deepEqual(data,cfg);
        if (failure) return reply({error:'请先确认 SSH 主机指纹'},409);
        hosts = [host];
        return reply(host);
      }
      if (name === endpoint + '/refresh' && method === 'POST') {
        assert.deepEqual(data,{});
        hosts = [{...host,online:!offline,error:offline?'SSH <b>连接失败</b>':''}];
        return reply(hosts[0]);
      }
      if (name === endpoint + '/open' && method === 'POST') {
        assert.deepEqual(data,data.instanceId ? {instanceId:guest} : {});
        if (bad === 'error') return reply({error:'invalid #' + token},502);
        return reply({url:bad || target + '/#token=' + token + (data.instanceId ? '&desktop=' + guest : '')});
      }
      if (name === endpoint && method === 'DELETE') {
        assert.deepEqual(data,{});
        hosts = [];
        return reply({ok:true});
      }
      assert.fail('unexpected API route in fleet scenario');
    } catch (e) {
      errors.push(e);
      await route.abort();
    }
  });
  const get = selector => p.locator(selector);
  const act = kind => get('[data-action=fleet-' + kind + ']').click();
  const submit = () => get('dialog button[type=submit]').click();
  const sync = async () => {
    const res = p.waitForResponse(r => r.url() === origin + '/api/state');
    await get('#refresh').click();
    await res;
  };
  const capture = async name => {
    assert(await p.evaluate(() => document.documentElement.scrollWidth === document.documentElement.clientWidth));
    if (output) await p.screenshot({path:path.join(output,name+'.png'),fullPage:true,animations:'disabled'});
  };
  try {
    await p.goto(origin + '/#token=ticket',{waitUntil:'networkidle'});
    assert.equal(calls.length,0,'do not load hosts outside the host page');
    await get('main .identity[href="#vm/' + vm.id + '"]').click();
    await get('[data-action=start-online]').click();
    assert.match(await get('dialog').innerText(), /仅将这台.*NAT.*下次启动/s);
    await p.keyboard.press('Escape');
    assert.equal(calls.length,0);
    await get('.heading [data-action=start]').click();
    await get('.heading [data-action=stop]').waitFor();
    assert.equal(vm.network,'isolated');
    vm.status='stopped';
    await sync();
    await get('[data-action=start-online]').click();
    vm.status='starting';
    // Mimic a concurrent change while the dialog remains open. Let the
    // inventory poll observe it without interacting with an inert background.
    await get('.heading [data-action=start-online]').waitFor({state:'detached', timeout:7000});
    await submit();
    await get('#form-error').waitFor();
    assert.equal(localStarts,0);
    await p.keyboard.press('Escape');
    vm.status='stopped';
    await sync();
    await get('[data-action=start-online]').click();
    await submit();
    await get('.heading [data-action=stop]').waitFor();
    assert.equal(localStarts,1);
    assert.equal(vm.network,'nat');
    assert.equal(state.instances[1].network,'isolated');
    await get('#nav [href="#host"]').click();
    await p.getByText('模拟列表错误').waitFor();
    listFailure=false;
    await act('retry');
    await get('.fleet-empty').waitFor();
    await act('add');
    for(const key of ['label','address','user']) await get('dialog [name='+key+']').fill(cfg[key]);
    await get('dialog [name=address]').fill('ssh://example.invalid:22');
    await submit();
    await p.getByText('请只填写 IP 或域名，端口请单独填写。').waitFor();
    assert(!calls.includes('POST /api/hosts'));
    await get('dialog [name=address]').fill(cfg.address);
    await get('dialog [name=user]').fill('root');
    await submit();
    await get('#form-error').getByText(/不能使用 root/).waitFor();
    assert(!calls.includes('POST /api/hosts'));
    await get('dialog [name=user]').fill(cfg.user);
    await capture('fleet-add');
    await submit();
    await p.getByText('请先确认 SSH 主机指纹').waitFor();
    assert.equal(hosts.length,0);
    failure=false;
    await submit();
    await get('.fleet-card').waitFor();
    // The server persists connection metadata, not live guest inventory.
    hosts = [{...cfg, id:host.id, online:false, instances:[]}];
    await p.reload({waitUntil:'networkidle'});
    await get('.fleet-card').waitFor();
    assert.match(await get('.fleet-card').innerText(),/待检查/);
    assert.equal(calls.filter(c=>c.endsWith('/refresh')).length,0);
    await act('refresh');
    await get('.fleet-machines').waitFor();
    assert.match(await get('.fleet-card').innerText(),/16 核.*32 GiB.*127 GiB/s);
    await get('.fleet-machines summary').click();
    assert.equal(await get('.fleet-vm').count(),2);
    assert.equal(await get('[data-action=fleet-desktop]').count(),1);
    if (output) await get('#toast').waitFor({state:'hidden', timeout:9000});
    await capture('fleet');
    await get('[data-theme=dark]').click();
    await p.setViewportSize({width:360,height:740});
    await capture('fleet-mobile');
    await p.setViewportSize({width:1270,height:880});
    offline=true;
    await act('refresh');
    await get('.fleet-card .inline-error').waitFor();
    assert.equal(await get('.fleet-card .inline-error b').count(),0);
    assert.equal(await get('[data-action=fleet-desktop]').count(),0);
    offline=false;
    await act('refresh');
    await get('[data-action=fleet-desktop]').waitFor();
    for(const type of ['open','desktop']){
      const popup=context.waitForEvent('page');
      await act(type);
      const tab=await popup;
      await tab.getByText('Remote',{exact:true}).waitFor({timeout:4000});
      assert.equal(await tab.evaluate(()=>window.opener===null),true);
      assert.equal(new URL(tab.url()).hash.includes('&desktop='+guest),type==='desktop');
      await tab.close();
    }
    assert.equal(opens.length,2);
    for(const unsafe of ['error','https://example.invalid/','http://127.0.0.1:70000/#token='+token,
       target+'/#token='+token+'&desktop='+guest,target+'/#token='+token+'x',target+'/?q=1#token='+token]){
      bad=unsafe;
      const popup=context.waitForEvent('page');
      await act('open');
      const tab=await popup;
      if(!tab.isClosed()) await tab.waitForEvent('close',{timeout:3500});
      assert.equal(opens.length,2,'malformed open link was navigated');
      assert(!(await get('body').innerText()).includes(token));
    }
    bad='';
    await act('forget');
    assert.match(await get('dialog').innerText(),/仅删除本机.*都会保留/s);
    await p.keyboard.press('Escape');
    assert.equal(hosts.length,1);
    await act('forget');
    await submit();
    await get('.fleet-empty').waitFor();
    assert.equal(calls.filter(c=>c.startsWith('DELETE ')).length,1);
    const count=calls.length;
    state.remote=true;
    await p.reload({waitUntil:'networkidle'});
    await get('#remote-context').waitFor();
    assert.match(await get('#remote-context').innerText(),/远端控制台.*meadowvm.test/);
    assert.equal(await get('[data-action=fleet-add]').count(),0);
    assert.equal(calls.length,count,'remote controller must not chain another host');
    await capture('fleet-remote');
    await get('#nav [href="#home"]').click();
    await get('main .identity[href="#vm/' + vm.id + '"]').click();
    await get('#main a[href="#vm/' + vm.id + '/ssh"]').first().click();
    await p.getByText('远端宿主机地址',{exact:true}).waitFor();
    await p.getByText(/这里的 127.*指远端宿主机/).waitFor();
    flags.native=true;
    await get('#nav [href="#images"]').click();
    await get('#os-macos').waitFor();
    assert.match(await get('#os-macos').innerText(),/在远端 Mac 上直接打开/);
    assert.equal(await get('#os-macos [data-action=open-mac]').count(),0);
    flags.expire=true;
    await sync();
    await p.getByText('远端会话已结束').waitFor();
    assert.equal(await get('#remote-context').isVisible(),false);
    console.log('PASS local default/online start, guarded fleet setup, persistence, manual refresh, remote popup, invalid targets, mobile and forget');
  } finally {
    await context.close();
    if(errors.length) throw new AggregateError(errors,'fleet browser or fixture errors');
  }
};
