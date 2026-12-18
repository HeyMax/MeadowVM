#!/usr/bin/env python3
"""Exercise MeadowVM stdio, console review and a real isolated guest.

No third-party client is invoked and no cloud request is made. Pass an existing
verified Alpine file and a local MeadowVM binary. The test never reuses a data
directory. On failure it leaves the test home available for inspection.
"""
import argparse
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time

from playwright.sync_api import sync_playwright, expect


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image", type=Path, help="cached official Alpine 3.25.1 QCOW2 for this host")
    parser.add_argument("--binary", type=Path, default=Path(".build/meadowvm"))
    parser.add_argument("--evidence", type=Path, help="optional directory for isolated console screenshots")
    args = parser.parse_args()
    binary = str(args.binary.resolve(strict=True))
    image = args.image.resolve(strict=True)
    if not image.is_file():
        parser.error("please provide the actual QCOW2")
    home = Path(tempfile.mkdtemp(prefix="meadow-check-")).resolve()
    print("Isolated home", home, flush=True)
    env = dict(os.environ, MEADOWVM_HOME=str(home), MEADOWVM_PORT="0",
               MEADOWVM_NO_BROWSER="1", MEADOWVM_HOST_LABEL="Integration lab")

    def cli(*params):
        return subprocess.check_output([binary, *params], env=env, text=True, timeout=75).strip()

    def state():
        return json.loads(cli("status"))

    def tool(tool_name, **arguments):
        records = [
            {"id": 1, "method": "initialize",
             "params": {"protocolVersion": "2025-06-18", "capabilities": {},
                        "clientInfo": {"name": "isolated-smoke", "version": "1"}}},
            {"method": "notifications/initialized"},
            {"id": 2, "method": "tools/call", "params": {"name": tool_name, "arguments": arguments}},
        ]
        body = "".join(json.dumps(dict(d, jsonrpc="2.0"))+"\n" for d in records)
        run = subprocess.run([binary, "mcp", "--client", "codex"], input=body, env=env,
                             capture_output=True, text=True, check=True, timeout=25)
        result = json.loads(run.stdout.splitlines()[-1])["result"]
        if result["isError"]:
            raise ValueError(result["content"][0]["text"])
        return json.loads(result["content"][0]["text"])

    def shot(page, label):
        if args.evidence:
            args.evidence.mkdir(parents=True, exist_ok=True)
            page.locator("#agent-review" if label=="review" else "#agent-tasks").screenshot(
                path=str(args.evidence/(label+".png")), animations="disabled")

    url = cli("up")
    if not url.startswith("http://127.0.0.1:") or state()["instances"]:
        raise RuntimeError("expected a new, empty local service")
    image_id = "alpine-3.25.1"
    cli("image", "import", image_id, str(image))
    inventory = tool("environment_list")
    assert not inventory["instances"] and any(
        im["id"] == image_id and im["status"] == "ready" for im in inventory["images"])
    name = "test-" + secrets.token_hex(3)
    req = dict(action="create", name=name, imageId=image_id, network="isolated", cpus=1, memoryMiB=768, diskGiB=3)
    first = tool("environment_propose", **req)
    assert first["status"]=="pending" and not state()["instances"]
    with sync_playwright() as pw:
        options = {"headless": True}
        if os.getenv("MEADOWVM_CHROMIUM"):
            options["executable_path"] = os.environ["MEADOWVM_CHROMIUM"]
        browser = pw.chromium.launch(**options)
        page = browser.new_page(viewport={"width": 1390, "height": 960})
        page.set_default_timeout(20000)
        page.goto(url, wait_until="networkidle")
        page.locator("#agent-alert a").click()
        page.locator('[data-agent-cancel="'+first["requestId"]+'"]').click()
        expect(page.locator('[data-agent-cancel="'+first["requestId"]+'"]')).to_have_count(0)
        assert tool("environment_request_status",requestId=first["requestId"])["status"]=="cancelled"
        assert not state()["instances"]
        second = tool("environment_propose", **req)
        request_id = second["requestId"]
        assert request_id!=first["requestId"]
        page.locator("[data-agent-refresh]").click()
        confirm = page.locator('[data-agent-confirm="'+request_id+'"]')
        expect(confirm).to_be_enabled()
        shot(page,"review")
        with page.expect_response(lambda r:r.url.endswith("/api/agents/confirm")) as response:
            confirm.click()
        assert response.value.json()["kind"]=="accepted"
        deadline = time.monotonic()+240
        while time.monotonic()<deadline:
            status=tool("environment_request_status",requestId=request_id)["status"]
            if status in ("done","failed"):
                break
            page.wait_for_timeout(1500)
        assert status=="done",status
        expect(page.locator("[data-agent-job]").first).to_contain_text("SSH",timeout=12000)
        shot(page,"done")
        browser.close()

    guest, = state()["instances"]
    if guest["name"]!=name or guest["network"]!="isolated" or cli("ssh",name,"hostname")!=name:
        raise RuntimeError("unexpected guest identity or network")
    cli("stop",guest["id"])
    for _ in range(70):
        if state()["instances"][0]["status"]=="stopped":
            break
        time.sleep(1)
    cli("rm",guest["id"],"--yes")
    assert not state()["instances"]
    cli("down")
    for _ in range(60):
        if not (home/"endpoint.json").exists():
            break
        time.sleep(.2)
    if (home/"endpoint.json").exists() or any((home/"vms").iterdir()):
        raise RuntimeError("cleanup not confirmed")
    shutil.rmtree(home)
    print("PASS isolated MCP → reject → repropose → browser approval → SSH identity → cleanup")


if __name__=="__main__":
    main()
