"""Use the real loopback API and a real short-lived guest in the project's test home."""
import os,subprocess,pathlib,secrets,sys
from playwright.sync_api import sync_playwright, expect
root=pathlib.Path(__file__).resolve().parents[1]
home=root/".local"
os.environ["MEADOWVM_HOME"]=str(home)
name="desk-"+secrets.token_hex(3)
def cli(*args):return subprocess.check_output([str(root/".build/meadowvm"),*args],text=True,timeout=15).strip()
def shot(label):
    page.screenshot(path=str(home/(label+".png")),animations="disabled")
with sync_playwright() as p:
    options={"headless":True}
    if os.getenv("MEADOWVM_CHROMIUM"):options["executable_path"]=os.environ["MEADOWVM_CHROMIUM"]
    browser=p.chromium.launch(**options)
    page=browser.new_page(viewport={"width":1330,"height":810})
    page.set_default_timeout(10000)
    errors=[]
    page.on("pageerror",lambda e:errors.append(str(e)))
    page.on("response",lambda r:errors.append(str(r.status)+" "+r.url.split("#")[0]) if r.status>=400 else None)
    try:
        page.goto(cli("url"),wait_until="networkidle")
        expect(page.locator("#nav-create")).to_be_enabled()
        assert "token=" not in page.url
        shot("console-real")
        page.locator("#nav-create").click()
        if page.locator('label[for="purpose-server"]').count():page.locator('label[for="purpose-server"]').click()
        page.locator('dialog input[name="name"]').fill(name)
        shot("console-create")
        with page.expect_response(lambda r:r.url.endswith("/api/instances") and r.request.method=="POST") as creation:
            page.get_by_role("button",name="创建并启动",exact=True).click()
        obj=creation.value.json()
        assert obj["name"]==name
        print("created",name,obj["id"],flush=True)
        page.locator('.tabs a[href$="/log"]').click()
        expect(page.locator("#log")).to_contain_text("Alpine",timeout=110000)
        page.locator('.tabs a[href$="/ssh"]').click()
        expect(page.locator("#main")).to_contain_text("在宿主机的终端执行",timeout=90000)
        assert cli("ssh",name,"hostname")==name
        print("SSH OK",cli("ssh",name,"doas -n cloud-init status --long || true"),flush=True)
        page.locator('[data-theme="dark"]').click()
        page.locator('.tabs a').first.click()
        shot("console-detail")
        page.locator('#main [data-action="stop"]').click()
        page.get_by_role("button",name="确认关机").click()
        expect(page.locator('#main [data-action="start"]')).to_be_visible(timeout=65000)
        page.locator('.tabs a[href$="/snapshots"]').click()
        page.locator('#main [data-action="snapshot"]').click()
        page.locator("dialog input").first.fill("安全检查点")
        page.locator("dialog").get_by_role("button",name="创建快照",exact=True).click()
        expect(page.locator('#main')).to_contain_text("安全检查点")
        shot("console-snapshot")
        page.locator('.tabs a').first.click()
        expect(page.locator("#main")).to_contain_text(name)
        page.locator('#main [data-action="delete"]').click()
        page.get_by_role("button",name="永久删除",exact=True).click()
        expect(page.locator("#main")).not_to_contain_text(name)
        page.locator('[data-theme="light"]').click()
        page.locator('a[href="#events"]').first.click()
        expect(page.locator('#events')).to_contain_text("删除云主机")
        assert not errors,errors
        print("PASS browser login, create, console, SSH, dark/light, ACPI, snapshot, delete, audit; no browser errors")
    except Exception:
        shot("console-failure")
        print("Errors",errors,flush=True)
        raise
    finally:browser.close()
