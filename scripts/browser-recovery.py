"""Run on the private project test home, with the Debian image cached."""
from playwright.sync_api import sync_playwright,expect
from pathlib import Path
import json,os,subprocess,secrets,time
root=Path(__file__).resolve().parents[1]
home=root/".local"
assert home.is_dir() and not home.is_symlink()
os.environ.update(MEADOWVM_HOME=str(home),MEADOWVM_NO_BROWSER="1")
name="rescue-"+secrets.token_hex(3)
def cli(*args):
    return subprocess.check_output([str(root/".build/meadowvm"),*args],text=True,timeout=20).strip()
def state():return json.loads(cli("status"))
def confirm():
    p.locator('dialog button[type="submit"]').click()
    expect(p.locator("dialog")).not_to_be_visible()
def action(what):
    p.locator('#main [data-action="'+what+'"]').click()
def nav(what):
    p.locator('#nav [href="#'+what+'"]').click()
if (home/"endpoint.json").exists():
    cli("down")
    for i in range(40):
        if not (home/"endpoint.json").exists():break
        time.sleep(.2)
url=cli("up")
assert not state()["instances"] and not state()["backups"] and not state()["volumes"]
with sync_playwright() as pw:
    options={"headless":True}
    if os.getenv("MEADOWVM_CHROMIUM"):options["executable_path"]=os.environ["MEADOWVM_CHROMIUM"]
    b=pw.chromium.launch(**options)
    p=b.new_page(viewport={"width":1330,"height":810})
    errors=[]
    p.on("pageerror",lambda e:errors.append(str(e)))
    p.on("response",lambda r:errors.append((r.status,r.url.split("#")[0])) if r.status>=400 else None)
    p.set_default_timeout(15000)
    try:
        p.goto(url,wait_until="networkidle")
        p.locator("#nav-create").click()
        if p.locator('label[for="purpose-server"]').count():p.locator('label[for="purpose-server"]').click()
        p.locator('dialog input[name="name"]').fill(name)
        p.locator("#image-select").select_option("debian-13-20260712-2537")
        p.locator("#create-network").select_option("isolated")
        expect(p.locator('input[name="diskGiB"]')).to_have_attribute("min","3")
        confirm()
        expect(p.locator("#main")).to_contain_text(name)
        expect(p.locator("#main .status").first).to_have_text("运行中",timeout=135000)
        assert cli("ssh",name,"hostname")==name
        print("Debian verified",cli("ssh",name,"cat /etc/debian_version; sudo -n id -u; echo recovered > ~/recovery-test; sync"),flush=True)
        action("stop");confirm()
        expect(p.locator('#main [data-action="configure"]')).to_be_enabled(timeout=65000)
        action("configure");p.locator('dialog input[name="cpus"]').fill("2")
        p.locator('dialog select[name="network"]').select_option("nat")
        expect(p.locator('dialog [type="submit"]')).to_be_disabled()
        p.locator('dialog select[name="network"]').select_option("isolated")
        confirm()
        assert state()["instances"][0]["cpus"]==2
        nav("volumes");action("create-volume");confirm()
        action("attach");confirm()
        assert state()["volumes"][0]["instanceId"]==state()["instances"][0]["id"]
        action("detach");confirm();action("delete-volume");confirm()
        print("PASS real UI: offline edit, NAT interlock, volume create/attach/detach/delete",flush=True)
        nav("backups");action("backup");confirm()
        restore=p.locator('#main [data-action="restore-backup"]')
        expect(restore).to_be_visible(timeout=60000)
        expect(restore).to_be_disabled()
        p.screenshot(path=str(home/"backup-real.png"))
        nav("home");p.locator("#main .row-more").click()
        action("delete");confirm()
        nav("backups");expect(restore).to_be_enabled()
        action("restore-backup");confirm()
        expect(p.locator("#main")).to_contain_text("原云主机仍存在",timeout=60000)
        nav("home");p.locator("#main .row-more").click()
        action("start")
        expect(p.locator("#main .status").first).to_have_text("运行中",timeout=100000)
        assert cli("ssh",name,"cat ~/recovery-test")=="recovered"
        p.screenshot(path=str(home/"restored-real.png"))
        action("stop");confirm()
        expect(p.locator('#main [data-action="delete"]')).to_be_enabled(timeout=65000)
        action("delete");confirm();nav("backups");action("delete-backup");confirm()
        assert not state()["instances"] and not state()["volumes"] and not state()["backups"]
        assert not errors,errors
        print("PASS browser cold backup, remove original, restore, verify Debian data, teardown")
    except Exception:
        p.screenshot(path=str(home/'recovery-error.png'))
        print("browser errors",errors,flush=True)
        raise
    finally:b.close()
