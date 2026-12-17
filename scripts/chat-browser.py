"""Real assistant actions in the dedicated preview3 test environment, never ~/.meadowvm."""
import os,pathlib,subprocess,json,time,secrets
from playwright.sync_api import sync_playwright,expect
root=pathlib.Path(__file__).resolve().parents[1]
home=root/'.local/preview3'
assert home.is_dir() and home.resolve()==home
os.environ.update(MEADOWVM_HOME=str(home),MEADOWVM_NO_BROWSER='1',MEADOWVM_PORT='17952',MEADOWVM_HOST_LABEL="Meadow Lab",MEADOWVM_SECURE_FIRMWARE_DIR=str(home/"firmware"))
def cli(*a):
    return subprocess.check_output([str(root/'.build/meadowvm'),*a],text=True,timeout=25).strip()
def state():return json.loads(cli('status'))
name='paper-'+secrets.token_hex(2)
def submit(text):
    box=p.locator('#meadow-input')
    box.fill(text)
    with p.expect_response(lambda r:r.url.endswith('/api/meadow/chat'),timeout=80000) as result:
        box.press("Enter")
    answer=result.value.json()
    if answer.get("error"):raise AssertionError(answer["error"])
    print(text,answer.get("provider"),answer["kind"],answer.get("plan",{}).get("title",""),flush=True)
    return answer
def confirm():
    with p.expect_response(lambda r:r.url.endswith('/api/meadow/confirm')) as req:
        p.locator('[data-meadow=confirm]:enabled').last.click()
    assert req.value.json()["kind"]=="accepted"
    node=p.locator('#meadow-feed .meadow-job').last
    expect(node).to_contain_text("已完成",timeout=260000)
def shot(name):p.screenshot(path=str(home/(name+".png")),animations='disabled')
if (home/'endpoint.json').exists():
    assert not state()['instances']
    cli("down");time.sleep(.8)
url=cli("up")
with sync_playwright() as pw:
    opts={"headless":True}
    if os.getenv("MEADOWVM_CHROMIUM"):opts["executable_path"]=os.getenv("MEADOWVM_CHROMIUM")
    b=pw.chromium.launch(**opts)
    p=b.new_page(viewport={"width":1440,"height":922})
    p.set_default_timeout(18000)
    err=[]
    p.on('pageerror',lambda e:err.append(str(e)))
    try:
        p.goto(url,wait_until="networkidle")
        p.locator("#ask-meadow").click()
        provider=p.locator('#meadow-provider')
        expect(provider).to_be_enabled(timeout=15000)
        print('default',provider.input_value())
        assert provider.input_value() in ('local','tiny','apple')
        shot("assistant")
        if provider.locator('option[value=tiny]:enabled').count():
            provider.select_option("tiny")
        q=submit("帮我建一台 Debian 编译环境，2 核 2G，叫 "+name)
        assert q["kind"]=="plan" and not state()["instances"]
        q=submit("先用 1 核，内存改成 1024 MiB")
        assert q["kind"]=="plan" and name in q["plan"]["title"]
        shot('proposal');confirm()
        assert cli('ssh',name,'hostname')==name
        print('PASS host identity, before and after sizes',state()['instances'][0]['memoryMiB'])
        assert state()['instances'][0]['memoryMiB']==1024
        q=submit("怎么连接它")
        assert q["kind"]=="answer" and q["links"][0]["href"].endswith('/ssh')
        shot("connected")
        q=submit("关掉它")
        assert q["kind"]=="plan"
        p.locator('[data-meadow=cancel]:enabled').last.click()
        expect(p.locator('#meadow-feed')).to_contain_text("方案已取消")
        assert state()['instances'][0]['status']=="running"
        submit("关掉它");confirm()
        assert state()['instances'][0]['status']=="stopped"
        cli("rm",name,"--yes")
        p.locator("#meadow-close").click()
        p.locator('#nav [href="#images"]').click()
        expect(p.locator('#main')).to_contain_text('Ubuntu')
        shot("images")
        verify=p.locator('[data-action=verify-image][data-id="alpine-3.25.1"]')
        verify.locator("xpath=ancestor::details").locator("summary").click()
        with p.expect_response(lambda r:r.url.endswith('/verify')) as check:
            verify.click()
        assert check.value.ok
        shot('maintenance')
        p.wait_for_timeout(2200)
        assert state()['images'][0]['status']=='ready'
        p.set_viewport_size({'width':390,'height':844})
        p.locator('#ask-meadow').click()
        shot("phone")
        assert p.evaluate("document.documentElement.scrollWidth <= innerWidth")
        assert not err,err
        print("PASS assistant UI real VM, image verify, mobile")
    except Exception:
        shot("failed");print('errors',err)
        raise
    finally:b.close()
