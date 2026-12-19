'use strict';

// Full interception: both the display and the guest are fixtures. The upload
// still passes through the browser's real File, Blob and XMLHttpRequest APIs.
const assert = require('node:assert/strict');
const path = require('node:path');

module.exports = async function testDrop(browser, fixture, origin, output) {
  const {state, handle, errors} = fixture();
  const id = 'v-0123456789ab', endpoint = '/api/instances/' + id + '/drop';
  const vm = {
    id, name:'studio-1', status:'running', createdAt:'2026-10-22T07:03:25.67892347Z',
    desktop:true, ready:true, imageId:state.images[0].id, cpus:2, memoryMiB:2048,
    diskGiB:16, network:'isolated', snapshots:[], ports:[], dropAttached:false,
  };
  state.instances = [vm];
  const p = await browser.newPage({
    viewport:{width:1330,height:860},locale:'zh-CN',reducedMotion:'reduce',serviceWorkers:'block',
  });
  p.setDefaultTimeout(5000);
  p.on('pageerror', err=>errors.push(err));
  p.on('dialog', async dialog=>{errors.push(new Error('unexpected native prompt'));await dialog.dismiss();});
  const manifests = [];
  let rejectUpload = false, rejectEject = false, expire = false, ejected = 0, held = null;
  const expected = [];
  await p.route('**/*',async route=>{
    try {
      const req=route.request(), url=new URL(req.url());
      assert.equal(url.origin,origin);
      if(url.pathname!==endpoint) return handle(route);
      assert(!url.search);
      assert.equal(req.headers().authorization,'Bearer test-access');
      assert.equal(req.headers()['x-meadowvm-csrf'],state.csrf);
      assert(vm.status==='running' && vm.desktop);
      const reply=(json,status=200)=>route.fulfill({json,status});
      if(req.method()==='DELETE'){
        assert(vm.dropAttached);
        assert.deepEqual(req.postDataJSON(),{instanceId:id});
        assert.match(req.headers()['content-type'],/^application\/json/);
        if(rejectEject)return reply({error:'仍在读取，请稍后再试'},409);
        Object.assign(vm,{dropAttached:false,dropCount:0,dropBytes:0});
        ejected++;
        return reply({ok:true});
      }
      assert(!vm.dropAttached);
      assert.equal(req.method(),'POST');
      assert.equal(req.headers()['content-type'],'application/octet-stream');
      const body=req.postDataBuffer(), end=body.indexOf(10);
      assert(end>0 && end<65536);
      const manifest=JSON.parse(body.subarray(0,end).toString('utf8'));
      const files=expected.shift();
      assert(files,'unexpected upload');
      assert.deepEqual(manifest,{files:files.map(({name,buffer})=>({name,size:buffer.length})),instanceId:id,createdAt:vm.createdAt});
      assert.deepEqual(body.subarray(end+1),Buffer.concat(files.map(f=>f.buffer)));
      manifests.push(manifest);
      if(held) {
        held.started();
        await held.release;
        return route.abort().catch(()=>{});
      }
      if(expire)return reply({error:'test expired'},401);
      if(rejectUpload)return reply({error:'模拟设备连接失败 <b>重试</b>'},409);
      Object.assign(vm,{dropAttached:true,dropCount:files.length,dropBytes:body.length-end-1});
      return reply({ok:true});
    } catch(e) {
      errors.push(e);
      await route.abort().catch(()=>{});
    }
  });
  const get=selector=>p.locator(selector);
  const bar=get('.desktop-dropbar');
  const phase=name=>get('.desktop-dropbar[data-phase='+name+']').waitFor();
  const act=name=>get('[data-action='+name+']').click();
  const picker=get('.desktop-dropbar input[type=file]');
  const make=(name,content='')=>({name,mimeType:'application/octet-stream',buffer:Buffer.from(content)});
  const pair=[make('季度 计划.文本','第一行\n下一行'), make('archive.bin',[0,1,255,10,0,32,200])];
  const empty=[make('empty.txt')];
  const canvas=get('#desktop-screen canvas');
  const count=()=>p.evaluate(()=>viewerStats.mounts);
  const drag=async files=>p.evaluateHandle(payload=>{
    const dt=new DataTransfer();
    for(const f of payload)dt.items.add(new File([new Uint8Array(f.data)],f.name));
    return dt;
  },files.map(f=>({name:f.name,data:[...f.buffer]})));
  const drop=async files=>{
    const dt=await drag(files);
    await canvas.dispatchEvent('drop',{dataTransfer:dt});
    await dt.dispose();
  };
  const shot=async name=>{
    assert(await p.evaluate(()=>document.documentElement.scrollWidth===document.documentElement.clientWidth));
    if(output) await p.screenshot({path:path.join(output,name+'.png'),animations:'disabled'});
  };
  const sync=async()=>{
    const changed=p.waitForResponse(r=>r.url()===origin+'/api/state');
    await act('refresh');
    await changed;
  };
  const gate=()=>{
    let started, resolve;
    const wait=new Promise((resolve,reject)=>{
      const timer=setTimeout(()=>reject(new Error('Expected intercepted upload')),5000);
      started=()=>{clearTimeout(timer);resolve();};
    });
    const release=new Promise(r=>resolve=r);
    held={started,release};
    return {wait,resume:()=>{held=null;resolve();}};
  };
  try {
    await p.goto(origin+'/#token=ticket&desktop='+id,{waitUntil:'networkidle'});
    await get('#desktop-status.running').waitFor();
    assert.equal(await count(),1);
    assert(await bar.evaluate(n=>n.getBoundingClientRect().bottom<=innerHeight));
    assert.equal(await picker.getAttribute('multiple'),'');
    await shot('drop-idle');
    for(const [list,hint] of [
      [[make('A.txt'),make('a.TXT')],/同名/],
      [[make('Autorun.INF')],/文件名/],
      [[make('nul.txt')],/文件名/],
      [[make('x'.repeat(256))],/文件名/],
      [Array.from({length:33},(_,i)=>make(i+'.txt')),/一次最多/],
    ]){
      await drop(list);
      assert.match(await bar.innerText(),hint);
    }
    await canvas.evaluate(node=>{
      const dt=new DataTransfer();
      dt.items.add(new File([],'Folder'));
      const original=DataTransferItem.prototype.webkitGetAsEntry;
      DataTransferItem.prototype.webkitGetAsEntry=()=>({isDirectory:true});
      try {
        node.dispatchEvent(new DragEvent('drop',{dataTransfer:dt,bubbles:true,cancelable:true}));
      } finally {
        DataTransferItem.prototype.webkitGetAsEntry=original;
      }
    });
    assert.match(await bar.innerText(),/文件夹/);
    // Override only the test File size. Do not allocate or transmit 2 GiB.
    await picker.evaluate(input=>{
      const file=new File([],'large.bin');
      Object.defineProperty(file,'size',{value:2**31+1});
      Object.defineProperty(input,'files',{value:[file],configurable:true});
      input.dispatchEvent(new Event('change'));
      delete input.files;
    });
    assert.match(await bar.innerText(),/合计超过/);
    assert.equal(manifests.length,0);
    const dt=await drag(pair);
    await act('desktop-full');
    await get('.desktop-panel:fullscreen').waitFor();
    await canvas.dispatchEvent('dragenter',{dataTransfer:dt});
    await canvas.dispatchEvent('dragover',{dataTransfer:dt});
    await get('.drop-overlay').waitFor();
    assert.match(await get('.drop-overlay').innerText(),/studio-1/);
    await shot('drop-target-fullscreen');
    await canvas.dispatchEvent('dragleave',{dataTransfer:dt});
    assert(await get('.drop-overlay').isHidden());
    expected.push(pair);
    await canvas.dispatchEvent('drop',{dataTransfer:dt});
    await dt.dispose();
    await phase('attached');
    assert.match(await bar.innerText(),/MEADOWDROP.*只读 USB.*2 个文件.*Linux/s);
    assert.equal(await count(),1);
    assert(await get('.desktop-panel:fullscreen').isVisible());
    await shot('drop-mounted-fullscreen');
    await drop(pair);
    assert.equal(manifests.length,1);
    rejectEject=true;
    await act('drop-eject');
    await p.getByText('仍在读取，请稍后再试').waitFor();
    assert(vm.dropAttached);
    rejectEject=false;
    await act('drop-eject');
    await phase('idle');
    assert.equal(ejected,1);
    await act('desktop-full');
    await get('.desktop-panel:fullscreen').waitFor({state:'detached'});

    vm.windows=true;
    vm.iso=true;
    await sync();
    const chooser=p.waitForEvent('filechooser');
    await act('drop-pick');
    expected.push(empty);
    await (await chooser).setFiles(empty);
    await phase('attached');
    assert(vm.dropAttached && vm.dropBytes===0);
    assert.match(await bar.innerText(),/0 B.*此电脑/s);
    await act('drop-eject');
    await phase('idle');

    rejectUpload=true;
    expected.push(pair);
    await picker.setInputFiles(pair);
    await phase('error');
    assert.match(await bar.innerText(),/模拟设备连接失败/);
    assert.equal(await bar.locator('b').count(),0);
    rejectUpload=false;
    const delayed=gate();
    expected.push(pair);
    await picker.setInputFiles(pair);
    await delayed.wait;
    await phase('upload');
    assert(await bar.locator('progress').isVisible());
    await shot('drop-progress');
    await act('drop-cancel');
    delayed.resume();
    await phase('idle');
    assert.match(await bar.innerText(),/已取消/);
    assert(!vm.dropAttached);
    await act('desktop-disconnect');
    await drop(pair);
    assert(await get('[data-action=drop-pick]').isDisabled());
    await act('desktop-reconnect');
    await get('#desktop-status.running').waitFor();

    state.remote=true;
    state.host.name='remote.test';
    await sync();
    await get('#remote-context').waitFor();
    await get('#desktop-status.running').waitFor();
    const prior=manifests.length;
    await drop(pair);
    await phase('confirm');
    assert.match(await bar.innerText(),/remote.test.*studio-1.*季度 计划.文本.*archive.bin/s);
    assert.equal(manifests.length,prior);
    await p.setViewportSize({width:360,height:740});
    await bar.scrollIntoViewIfNeeded();
    assert(await get('[data-action=drop-confirm]').evaluate(n=>{
      const b=n.getBoundingClientRect();
      return n.contains(document.elementFromPoint(b.left+b.width/2,b.top+b.height/2));
    }));
    await shot('drop-remote-mobile');
    await act('drop-cancel');
    await phase('idle');
    assert.equal(manifests.length,prior);
    await p.setViewportSize({width:1330,height:860});
    await drop(empty);
    await phase('confirm');
    const oldButton=await get('[data-action=drop-confirm]').elementHandle();
    vm.createdAt='2026-12-01T00:00:01Z';
    await sync();
    await phase('idle');
    await oldButton.evaluate(b=>b.click());
    assert.equal(manifests.length,prior);
    await get('#desktop-status.running').waitFor();
    expected.push(pair);
    await drop(pair);
    await phase('confirm');
    await get('[data-action=drop-confirm]').evaluate(b=>{b.click();b.click();});
    await phase('attached');
    assert.equal(manifests.length,prior+1);
    await act('drop-eject');
    await phase('idle');
    const pending=gate();
    expected.push(empty);
    await drop(empty);
    await phase('confirm');
    await act('drop-confirm');
    await pending.wait;
    vm.status='stopped';
    await sync();
    await bar.waitFor({state:'detached'});
    pending.resume();
    assert(!vm.dropAttached);
    vm.status='running';
    await sync();
    await get('#desktop-status.running').waitFor();
    await phase('idle');
    expire=true;
    expected.push(empty);
    await drop(empty);
    await phase('confirm');
    await act('drop-confirm');
    await get('.login').waitFor();
    assert.equal(await bar.count(),0);
    assert.equal(expected.length,0);
    console.log('PASS desktop files, byte order, fullscreen, empty file, name and size rules, cancellation, eject, remote consent, stale-session guard and logout');
  } finally {
    await p.close();
    if(errors.length) throw new AggregateError(errors,'drop browser or fixture errors');
  }
};
