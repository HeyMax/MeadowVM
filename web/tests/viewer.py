"""Exercise the actual bundled noVNC client against an isolated QEMU instance."""
import hashlib
import os
import sys
from playwright.sync_api import sync_playwright

with sync_playwright() as pw:
    browser = pw.chromium.launch(headless=True, executable_path=os.getenv("MEADOWVM_CHROMIUM"))
    try:
        tab = browser.new_page(viewport={"width": 1040, "height": 770})
        errors = []
        tab.on("pageerror", lambda e: errors.append(str(e)))
        tab.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" else None)
        tab.goto(sys.argv[1], wait_until="networkidle")
        print("browser", browser.version, "buttons", tab.get_by_role("button").all_text_contents(), flush=True)
        tab.locator('output[data-online="true"]').wait_for()
        canvas = tab.locator("#stage canvas")
        canvas.wait_for()
        tab.wait_for_function("""() => {
            const c=document.querySelector('canvas');
            if (!c || c.width < 500 || c.height < 320) return false;
            const ctx=c.getContext('2d');
            return ctx.getImageData(0,0,24,24).data.some((v,i)=>i%4!==3 && v>48);
        }""")
        bounds = canvas.bounding_box()
        assert 400 < bounds["width"] <= 621 and bounds["height"] <= 421, bounds
        assert canvas.evaluate("(el)=>document.activeElement===el")
        initial = canvas.evaluate("c=>c.toDataURL()")
        canvas.click()
        tab.keyboard.type("MeadowVM")
        tab.wait_for_function("""old => {
            const c = document.querySelector('canvas');
            return c.toDataURL() !== old &&
                   c.getContext('2d').getImageData(24,0,38,20).data.some((v,i)=>i%4!==3 && v>48);
        }""", arg=initial)
        frame = canvas.screenshot()
        print("real RFB keyboard echo", bounds, hashlib.sha256(frame).hexdigest()[:16], flush=True)
        tab.locator("#outside").fill("local")
        tab.locator("#outside").press("End")
        tab.keyboard.type("-only")
        assert tab.locator("#outside").input_value()=="local-only"
        tab.get_by_role("button",name="Full screen").click()
        tab.wait_for_function("() => document.fullscreenElement && document.querySelector('canvas').getBoundingClientRect().width>700")
        tab.evaluate("document.exitFullscreen()")
        tab.get_by_role("button",name="Disconnect").click()
        tab.locator('output[data-online="false"]').wait_for()
        assert canvas.count()==0
        tab.get_by_role("button",name="Reconnect").click()
        tab.locator('output[data-online="true"][data-requests="2"]').wait_for()
        assert canvas.count()==1
        tab.get_by_role("button",name="CAD").click()
        tab.get_by_role("button",name="Disconnect").click()
        if os.getenv("MEADOWVM_EXPECT_AUTH"):
            assert tab.locator("output").get_attribute("data-prompts")=="2"
            tab.evaluate("next = 'cancel'")
            tab.get_by_role("button",name="Reconnect").click()
            tab.locator('output[data-prompts="3"][data-online="false"]').wait_for()
            assert tab.locator("output").inner_text()=="已取消连接"
            assert canvas.count()==0
            assert tab.evaluate("localStorage.length + sessionStorage.length")==0
            print("PASS: on-demand credentials, new prompt after reconnect, cancellation, no storage")
        # A cancelled ticket request must not resurrect a closed session.
        state = tab.evaluate("""async () => {
            let late;
            const pending = window.attachDesktop(stage, {
                request: () => new Promise(resolve => { late=resolve; }),
                onStatus: (text, online) => { output.textContent=text; }
            });
            pending.disconnect();
            late({ticket:'unused'});
            await Promise.resolve();
            await Promise.resolve();
            return [stage.childElementCount, output.textContent];
        }""")
        assert state == [0, "已断开"], state
        assert not errors, errors
        print("PASS: pointer, focus scope, scale, fullscreen, disconnect, new ticket, reconnect, CAD")
    finally:
        browser.close()
