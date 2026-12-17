"""Browser probe for a disposable Alpine standard live ISO, no network needed.
Fixture: a running VM named meadow-screen with the test-only BUILD.ZIP attached.
Do not point this at a regular deployment.
"""
import os, pathlib, subprocess, time,json
from playwright.sync_api import sync_playwright,expect
base=pathlib.Path(__file__).resolve().parents[1]
lab=base/".local"
os.environ.update(MEADOWVM_HOME=str(lab),MEADOWVM_NO_BROWSER="1")
def command(*args):
    return subprocess.check_output([str(base/".build/meadowvm"),*args],text=True).strip()
s=json.loads(command("status"))
v=next(x for x in s["instances"] if x["name"]=="meadow-screen")
assert v["iso"] and v["imageId"]=="iso-81f50cab6bf7737a" and v["network"]=="isolated" and v["payloadBytes"]>0
with sync_playwright() as pw:
    options={"headless":True}
    if os.getenv("MEADOWVM_CHROMIUM"):options["executable_path"]=os.environ["MEADOWVM_CHROMIUM"]
    browser=pw.chromium.launch(**options)
    page=browser.new_page(viewport={"width":1440,"height":956})
    errors=[]
    page.on("pageerror",lambda e:errors.append(str(e)))
    page.set_default_timeout(14000)
    try:
        page.goto(command("desktop",v["id"]),wait_until="networkidle")
        assert 'token=' not in page.url
        badge=page.locator("#desktop-status")
        expect(badge).to_have_text("已连接")
        canvas=page.locator("#desktop-screen canvas")
        expect(canvas).to_be_visible()
        canvas.click()
        def line(text):
            page.keyboard.type(text,delay=38)
            page.keyboard.press("Enter")
            page.wait_for_timeout(650)
        line("root")
        line("clear")
        line("hostname")
        line("lsblk /dev/sr0 /dev/sr1")
        line("mkdir -p /mnt/build")
        line("mountpoint -q /mnt/build || mount -r /dev/sr1 /mnt/build")
        line("ls /mnt/build")
        line("unzip -p /mnt/build/build.zip")
        line("echo")
        line("echo meadowvm-desktop")
        page.screenshot(path=str(lab/"desktop-connected.png"))
        page.locator('[data-action="desktop-full"]').click()
        expect(page.locator(".desktop-panel:fullscreen")).to_be_visible()
        expect(canvas).to_be_visible()
        page.locator('[data-action="desktop-full"]').click()
        page.locator('[data-action="desktop-disconnect"]').click()
        expect(badge).to_have_text("已断开")
        page.locator('[data-action="desktop-reconnect"]').click()
        expect(badge).to_have_text("已连接")
        page.wait_for_timeout(2500)
        expect(canvas).to_be_visible()
        print('PASS real RFB, login, keyboard, fullscreen, disconnect, reconnect, polling; errors:',errors)
        assert not errors
    except Exception:
        print('errors',errors)
        page.screenshot(path=str(lab/"desktop-failed.png"))
        raise
    finally: browser.close()
