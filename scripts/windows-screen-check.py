"""Opt-in local browser test of the verified Microsoft ARM64 setup launcher only.
This test does NOT install an operating system or accept any agreement.
"""
import os,pathlib,time,secrets,subprocess,json
from playwright.sync_api import sync_playwright,expect
root=pathlib.Path(__file__).resolve().parents[1]
lab=root/'.local/preview3'
assert lab.is_dir() and not lab.is_symlink()
os.environ.update(MEADOWVM_HOME=str(lab),MEADOWVM_NO_BROWSER="1")
def cli(*args):
    return subprocess.check_output([str(root/'.build/meadowvm'),*args],text=True,timeout=30).strip()
name="winpe-"+secrets.token_hex(2)
s=json.loads(cli('status'))
iso=next(i for i in s['media'] if i['windows'] and i['sha256']=='cd573df724862300895d0f5d0836e663756d22cc4e964c752efdc05b4fc09e8b')
assert s['host']['arch']=='arm64' and not s['host']['windowsProblem']
def read():
    return next(v for v in json.loads(cli('status'))['instances'] if v['name']==name)
with sync_playwright() as pw:
    opts={'headless':True}
    if os.getenv('MEADOWVM_CHROMIUM'): opts['executable_path']=os.environ['MEADOWVM_CHROMIUM']
    browser=pw.chromium.launch(**opts)
    p=browser.new_page(viewport={'width':1400,'height':980})
    p.set_default_timeout(30000)
    errors=[]
    p.on('pageerror',lambda e:errors.append(str(e)))
    try:
        assert not s["host"]["secureBootProblem"],"Prepare secure firmware first"
        p.goto(cli("url"),wait_until="networkidle")
        p.locator('#nav a[href="#images"]').click()
        p.locator(".media-row").filter(has_text=iso['name']).get_by_role('button',name='安装系统').click()
        p.locator('#create-network').select_option('isolated')
        p.locator('dialog input[name="name"]').fill(name)
        p.locator('dialog input[name="cpus"]').fill("2")
        p.locator('dialog input[name="memoryMiB"]').fill("4096")
        p.locator('dialog input[name="diskGiB"]').fill("64")
        p.screenshot(path=str(lab/'win-form.png'))
        with p.expect_response(lambda r:r.request.method=='POST' and r.url.endswith('/api/instances')) as job:
            p.locator('dialog button[type="submit"]').click()
        v=job.value.json()
        assert v['windows'] and v['secureBoot'] and v['name']==name and v['network']=='isolated' and v['mediaAttached']
        print("New blank Windows installer",v['id'],name,flush=True)
        deadline=time.monotonic()+100
        while time.monotonic()<deadline:
            x=read()
            if x['status']=='running':break
            assert x['status']!='error',x['error']
            p.wait_for_timeout(180)
        assert x['status']=='running'
        boot=time.monotonic()
        expect(p.locator('#desktop-status')).to_have_text('已连接',timeout=7000)
        canvas=p.locator("#desktop-screen canvas")
        canvas.focus()
        while time.monotonic()-boot<6.95:p.wait_for_timeout(60)
        # Send a single printable letter on the optical boot prompt of this
        # newly-created guest. Never click through setup or send Enter.
        p.keyboard.press("x")
        p.wait_for_timeout(26000)
        expect(canvas).to_be_visible()
        p.screenshot(path=str(lab/'win-screen.png'))
        cli("screenshot",v['id'],str(lab/(name+'.png')))
        print('Captured. Inspect win-screen.png to confirm setup stage.',errors,flush=True)
        assert not errors
        if os.getenv('MEADOWVM_TEST_SETUP_SHUTDOWN')=='1':
            assert read().get('setupStopAvailable') and read()['id']==v['id']
            p.locator('.heading [data-action=stop]').click()
            expect(p.locator('input[name=exitInstaller]')).to_be_checked()
            p.locator('input[name=exitInstaller]').uncheck()
            with p.expect_response(lambda r:r.url.endswith('/stop')):
                p.locator('dialog button[type=submit]').click()
            p.locator('#nav a[href="#home"]').click()
            confirm=p.locator(f'.shutdown-help [data-action=stop-setup][data-id="{v["id"]}"]')
            expect(confirm).to_be_visible(timeout=68000)
            assert read()['shutdownPending'] and read()['status']=='running'
            p.screenshot(path=str(lab/'win-timeout.png'))
            confirm.click()
            with p.expect_response(lambda r:r.url.endswith('/stop-setup')) as submitted:
                p.locator('dialog button[type=submit]').click()
            assert submitted.value.status==202
            deadline=time.monotonic()+60
            while time.monotonic()<deadline and read()['status']!='stopped':
                time.sleep(.4)
            final=read()
            assert final['status']=='stopped' and not final.get('shutdownPending') and not final['error']
            expect(confirm).to_have_count(0)
            p.screenshot(path=str(lab/'win-stopped.png'))
            print('PASS Windows installer guest shutdown, no forced power-off')
    except Exception:
        p.screenshot(path=str(lab/'win-browser-failure.png'))
        raise
    finally:
        browser.close()
