'use strict';
// No analytics, SSH, QEMU or daemon. Fulfil every browser request here or
// in the existing console fixture, including all scripts and styles.
const assert = require('node:assert/strict');
const path = require('node:path');

module.exports = async function testDispatch(browser, fixture, origin, output) {
  const {state, handle, errors} = fixture();
  const p = await browser.newPage({
    viewport:{width:1250,height:880}, locale:'zh-CN', reducedMotion:'reduce', serviceWorkers:'block',
  });
  p.setDefaultTimeout(5500);
  p.on('pageerror', err => errors.push(err));
  const peers = ['开发机','归档机'].map((label,index) => ({
    id:'h-' + index, label, address:'peer-' + index + '.example.invalid', user:'demo',port:22,online:false,
  }));
  const image = state.images[0];
  image.status = 'ready';
  image.cached = true;
  image.verifiedAt = new Date().toISOString();
  state.images.push({...image, id:'large', name:'Linux Large', minMemoryMiB:4096,minDiskGiB:12,
    status:'missing',cached:false,verifiedAt:null});
  state.images.push({...image,id:'old',name:'Retired',deprecated:true});
  const vm = (n, fields={}) => ({
    id:'v-00000000000' + n, name:'linux-' + n, status:'stopped', cpus:1, memoryMiB:1024, diskGiB:8,
    imageId:image.id, network:'nat',snapshots:[],...fields,
  });
  state.instances = [vm(1),vm(2,{status:'running'}),vm(3,{iso:true}),vm(4,{snapshots:[{id:'s-1'}]}),
    vm(5,{payloadBytes:201}),vm(6),vm(7,{shutdownPending:true}),vm(8,{workstation:true,setup:'error'})];
  state.volumes=[{id:'d-1', instanceId:state.instances[5].id}];
  let expired=false, wrong=false, fail=false, listError=false;
  let previewCount=0, reads=0;
  const plans = new Map(), confirmed=[], jobs=[];
  const candidate = (hostId, label, eligible=true) => ({
    hostId,label,eligible,arch:eligible?'arm64':'amd64',cached:true, availableMiB:4096,
    freeDiskGiB:40,reason:eligible?'':'不兼容的架构 <b>amd64</b>',
  });
  await p.route('**/*',async route => {
    const req=route.request(), url=new URL(req.url()), name=url.pathname;
    try {
      assert.equal(url.origin,origin);
      if (name!=='/api/hosts' && !name.startsWith('/api/dispatch')) return handle(route);
      assert.equal(req.headers().authorization,'Bearer test-access');
      const reply=(json,status=200)=>route.fulfill({json,status});
      if (name === '/api/hosts') {
        assert.equal(req.method(),'GET');
        return reply({hosts:peers,remote:false});
      }
      assert(!state.remote, 'the dispatch API is local only');
      if(name==='/api/dispatch'){
        reads++;
        assert.equal(req.method(),'GET');
        return listError?reply({error:'任务读取失败'},503):reply({jobs});
      }
      assert.equal(req.method(),'POST');
      assert.equal(req.headers()['x-meadowvm-csrf'],state.csrf);
      const data=req.postDataJSON();
      if(name==='/api/dispatch/preview'){
        const candidates=[candidate('h-0','开发机'),candidate('h-1','归档机',false)];
        if(data.kind==='create'){
          assert.deepEqual(data,{kind:'create',request:{
            name:'compile',imageId:'large',cpus:2,memoryMiB:4096,diskGiB:12,network:'isolated',desktop:true,
          }});
          candidates.unshift(candidate('local','本机'));
        }else{
          assert.deepEqual(data,data.kind==='image'?{kind:'image',imageId:image.id,hostId:'h-1'}:
            {kind:'migrate',instanceId:state.instances[0].id,hostId:'h-0'});
          candidates.splice(0,candidates.length,candidate(wrong?'local':data.hostId,'指定目标'));
        }
        const plan={kind:data.kind,id:'p'+(++previewCount),candidates,
          expiresAt:new Date(Date.now()+(expired?800:180000)).toISOString(),
          recommended:data.kind==='create'?'local':data.hostId};
        plans.set(plan.id,plan);
        return reply(plan);
      }
      assert.equal(name,'/api/dispatch/confirm');
      const plan=plans.get(data.id);
      assert(plan && !confirmed.includes(data.id));
      assert.deepEqual(data,{id:plan.id,hostId:plan.kind==='image'?'h-1':'h-0'});
      confirmed.push(data.id);
      if(fail)return reply({error:'已过期，需要重新预览'},409);
      const next={id:'job-'+jobs.length,kind:plan.kind,hostId:data.hostId,label:'目标',
        status:'running',message:'正在处理',bytes:1024};
      jobs.unshift(next);
      return reply(next,202);
    } catch (e) {
      errors.push(e);
      await route.abort();
    }
  });
  const get=selector=>p.locator(selector);
  const choose=kind=>get('[data-action=fleet-dispatch-'+kind+']').click();
  const go=get('dialog button[type=submit]');
  const target=id=>get('dialog [name=candidate][value="'+id+'"]');
  const submit=()=>go.click();
  const cancel=()=>p.keyboard.press('Escape');
  const back=()=>get('[data-action=dispatch-back]').click();
  const shot=async name=>{
    assert(await p.evaluate(()=>document.documentElement.scrollWidth<=document.documentElement.clientWidth &&
      [...document.querySelectorAll('dialog[open]')].every(d=>d.scrollWidth<=d.clientWidth)));
    if(output)await p.screenshot({path:path.join(output,name+'.png'),animations:'disabled'});
  };
  try{
    await p.goto(origin+'/#token=ticket',{waitUntil:'networkidle'});
    await get('#nav [href="#host"]').click();
    await get('.dispatch-tools').waitFor();
    assert.equal(previewCount+confirmed.length,0);
    await shot('dispatch');
    await choose('create');
    assert.equal(await get('dialog [name=network]').inputValue(),'nat');
    assert.equal(await get('dialog [value=old]').count(),0);
    await get('dialog [name=name]').fill('compile');
    await get('dialog [name=imageId]').selectOption('large');
    assert.equal(await get('dialog [name=memoryMiB]').inputValue(),'4096');
    await get('dialog [name=cpus]').fill('2');
    await get('dialog [name=network]').selectOption('isolated');
    await get('dialog [name=desktop]').check();
    assert.equal(previewCount,0);
    await submit();
    await get('.dispatch-pick').waitFor();
    assert(await target('local').isChecked());
    assert(await target('h-1').isDisabled());
    assert.equal(await get('.dispatch-options b').count(),0);
    await shot('dispatch-plan');
    await back();
    assert.equal(await get('dialog [name=name]').inputValue(),'compile');
    await submit();
    await target('h-0').check();
    await p.getByText('将在「开发机」创建并启动。').waitFor();
    await go.evaluate(node=>{node.click();node.click();});
    await get('[data-job=job-0][data-status=running]').waitFor();
    assert.equal(confirmed.length,1);
    await p.reload({waitUntil:'networkidle'});
    await get('[data-job=job-0][data-status=running]').waitFor();
    assert(reads>=2);
    Object.assign(jobs[0],{status:'failed',message:'远端可用内存不足'});
    await p.getByText('远端可用内存不足',{exact:false}).waitFor();
    listError=true;
    await get('[data-action=dispatch-reload]').click();
    await p.getByText(/任务读取失败/).waitFor();
    listError=false;
    await get('[data-action=dispatch-reload]').click();
    await get('#dispatch-jobs .inline-error').waitFor({state:'detached'});

    await choose('image');
    assert(await get('dialog option[value=large]').evaluate(el=>el.disabled));
    await get('dialog [name=hostId]').selectOption('h-1');
    wrong=true;
    await submit();
    await p.getByText(/预览与所选操作不一致/).waitFor();
    wrong=false;
    expired=true;
    await submit();
    await p.getByText(/预览已过期或来源/).waitFor();
    assert(await go.isDisabled());
    assert.equal(confirmed.length,1);
    await back();
    expired=false;
    await submit();
    await p.getByText(/已有镜像/).waitFor();
    await submit();
    await get('[data-job=job-1]').waitFor();
    Object.assign(jobs[0],{status:'succeeded',message:'已校验',bytes:1048576});
    await get('[data-action=dispatch-reload]').click();
    await get('[data-job=job-1][data-status=succeeded]').waitFor();
    assert.match(await get('[data-job=job-1]').innerText(),/1 MiB/);

    await choose('migrate');
    assert.equal(await get('dialog [name=instanceId] option:disabled').count(),7);
    await submit();
    await get('dialog [name=trusted]').waitFor();
    assert(await go.isDisabled());
    assert.match(await get('dialog').innerText(),/隔离.*SSH.*原机保留.*SSH 私钥.*不会同时启动/s);
    await cancel();
    assert.equal(confirmed.length,2);
    await p.setViewportSize({width:360,height:760});
    await shot('dispatch-mobile');
    await choose('migrate');
    await submit();
    await get('dialog [name=trusted]').check();
    await shot('dispatch-migration-mobile');
    fail=true;
    await submit();
    await p.getByText(/不会自动重发/).waitFor();
    assert.equal(confirmed.length,3);
    fail=false;
    await choose('migrate');
    await submit();
    await get('dialog [name=trusted]').check();
    await submit();
    await get('[data-job=job-2]').waitFor();
    Object.assign(jobs[0],{status:'succeeded',message:'副本已创建'});
    await get('[data-action=dispatch-reload]').click();
    await p.getByText(/原机仍保留/).waitFor();
    assert.equal(confirmed.length,4);
    assert.equal(state.instances[0].status,'stopped');
    state.remote=true;
    await p.reload({waitUntil:'networkidle'});
    assert.equal(await get('.dispatch-tools, #dispatch-jobs').count(),0);
    console.log('PASS placement, alternate host, image sync, expiry, cold copy, one-use confirmation, job progress, errors and remote guard');
  } finally {
    await p.close();
    if(errors.length)throw new AggregateError(errors,'dispatch fixture errors');
  }
};
