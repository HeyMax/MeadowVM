"""End-to-end first-use test on the project's private test home. Requires no existing VMs."""
import json, os, pathlib, subprocess, time
from playwright.sync_api import sync_playwright,expect
root=pathlib.Path(__file__).resolve().parents[1]
home=root/'.local'
assert home.is_dir() and not home.is_symlink()
os.environ.update(MEADOWVM_HOME=str(home),MEADOWVM_NO_BROWSER='1',MEADOWVM_HOST_LABEL='Meadow Lab')
def cli(*args):
    return subprocess.check_output([str(root/'.build/meadowvm'),*args],text=True,timeout=20).strip()
def state():return json.loads(cli('status'))
if (home/'endpoint.json').exists():
    assert not state()['instances']
    cli('down')
    time.sleep(1)
url=cli('up')
assert not state()['instances']
with sync_playwright() as pw:
    opts={"headless":True}
    if os.getenv("MEADOWVM_CHROMIUM"):opts["executable_path"]=os.environ["MEADOWVM_CHROMIUM"]
    b=pw.chromium.launch(**opts)
    p=b.new_page(viewport={'width':1400,'height':920})
    p.set_default_timeout(25000)
    errors=[]
    p.on('pageerror',lambda e:errors.append(str(e)))
    try:
        p.goto(url,wait_until='networkidle')
        quick=p.locator('[data-action="quick-desktop"]')
        expect(quick).to_be_enabled()
        p.locator('#quick-network').select_option('isolated')
        assert 'token=' not in p.url
        p.screenshot(path=str(home/'welcome.png'))
        with p.expect_response(lambda r:r.url.endswith('/api/instances') and r.request.method=='POST') as r:
            quick.click()
        v=r.value.json();assert v['workstation'] and v['desktop'] and v['network']=='isolated'
        print('one click',v['id'],v['name'],flush=True)
        end=time.monotonic()+980
        previous=None
        while time.monotonic()<end:
            current=next(x for x in state()['instances'] if x['id']==v['id'])
            step=current['setup']
            if previous!=step:
                print(step,current.get('setupMessage',''),flush=True);previous=step
            if step=='ready':break
            assert step!='error' and current['status']!='error',current['error']
            p.wait_for_timeout(1400)
        assert step=='ready'
        expect(p.locator('#desktop-status')).to_contain_text('已连接')
        canvas=p.locator('#desktop-screen canvas')
        expect(canvas).to_be_visible()
        p.wait_for_timeout(2500)
        print('session owner',cli('ssh',v['id'],'id meadowdesk; doas -n rc-service meadowvm-desktop status'))
        p.screenshot(path=str(home/'studio.png'))
        p.locator('[data-theme="dark"]').click()
        p.wait_for_timeout(700)
        p.screenshot(path=str(home/'studio-dark.png'))
        print('console errors',errors)
        assert not errors
    except Exception:
        p.screenshot(path=str(home/'workstation-failure.png'))
        raise
    finally:b.close()
