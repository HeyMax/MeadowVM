#!/usr/bin/env python3
"""Destructive only inside an explicitly authorized disposable Linux lab.

Run via .github/workflows/linux-lab.yml. Requires an already-built CLI, a
pre-verified Alpine amd64 image and private PID, network and mount namespaces.
The experiment never downloads anything. Only a synthetic HTTP server on
this namespace's loopback is used to test the guest's QEMU gateway alias.
"""
import argparse
import hashlib
import http.client
import http.server
import json
import os
from pathlib import Path
import platform
import re
import secrets
import shlex
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time


IMAGE_ID = "alpine-3.25.1"
IMAGE_NAME = IMAGE_ID + "-amd64.qcow2"
IMAGE_BYTES = 172359680
IMAGE_SHA = "d4b629ff291d20b96d4d8a2bd136bdd355faee3e48fe4352926f68c2a8503c58"
LOOPBACK = "127.0.0.1"
GATEWAY = "10.0.2.2"  # Only reachable from the guest, via QEMU user networking.
ALLOW = "MEADOWVM_DISPOSABLE_LINUX_LAB"


class Failure(Exception):
    """Only literal test labels and numeric status codes may appear in logs."""


def check(ok, label):
    if not ok:
        raise Failure(label)


def ok(label):
    print("PASS", label, flush=True)


def until(probe, why, timeout=240):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = probe()
        if result:
            return result
        time.sleep(1)
    raise Failure("timeout: " + why)


def guard(args):
    # PID 1 is mandatory. Even setsid() children die at namespace teardown.
    check(args.disposable and os.getenv(ALLOW) == "yes", "explicit disposable-runner opt-in required")
    check(sys.platform == "linux" and platform.machine() == "x86_64", "requires Linux x86-64")
    check(os.getuid() != 0 and os.geteuid() != 0 and os.getpid() == 1,
          "requires unprivileged PID 1 in a private namespace")
    check([name for _, name in socket.if_nameindex()] == ["lo"], "network namespace must contain only lo")
    check(any(line.startswith("NoNewPrivs:") and line.split()[1] == "1"
              for line in Path("/proc/self/status").read_text().splitlines()), "no-new-privileges required")
    check(any(line.split()[1:3] == ["/tmp", "tmpfs"] for line in Path("/proc/mounts").read_text().splitlines()),
          "private tmpfs required")
    check(args.binary.is_file() and not args.binary.is_symlink() and os.access(args.binary, os.X_OK),
          "expected an executable lab build")
    check(args.image.is_file() and not args.image.is_symlink() and args.image.stat().st_size == IMAGE_BYTES,
          "unexpected image file or size")


def copy_verified(source, dest):
    digest = hashlib.sha256()
    with source.open("rb") as src, dest.open("xb") as out:
        for chunk in iter(lambda: src.read(1024 * 1024), b""):
            digest.update(chunk)
            out.write(chunk)
    check(digest.hexdigest() == IMAGE_SHA, "unexpected Alpine SHA-256")
    dest.chmod(0o444)


def listeners(port):
    """Inspect only sockets in our private network namespace."""
    bindings = []
    for table in [Path("/proc/net/tcp"), Path("/proc/net/tcp6")]:
        if not table.is_file():
            continue
        for line in table.read_text().splitlines()[1:]:
            fields = line.split()
            addr, raw_port = fields[1].split(":")
            if fields[3] == "0A" and int(raw_port, 16) == port:
                bindings.append(addr)
    return bindings


def only_loopback(port):
    check(listeners(port) == ["0100007F"], "missing or non-loopback TCP listener")


def accelerator(env):
    # Opening /dev/kvm alone is insufficient on hosts without usable nested KVM.
    if os.access("/dev/kvm", os.R_OK | os.W_OK):
        try:
            probe = subprocess.run([
                "qemu-system-x86_64", "-no-user-config", "-nodefaults", "-display", "none",
                "-monitor", "none", "-qmp", "stdio", "-machine", "q35", "-accel", "kvm",
                "-cpu", "host", "-S", "-m", "64",
            ], input=b'{"execute":"qmp_capabilities"}\n{"execute":"quit"}\n',
                capture_output=True, timeout=8, env=env)
            if probe.returncode == 0 and b'"return"' in probe.stdout:
                return "kvm"
        except (OSError, subprocess.TimeoutExpired):
            pass
    return "tcg"


class LocalTarget(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/" + self.server.nonce:
            self.send_error(404)
            return
        self.server.hits += 1
        body = self.server.nonce.encode("ascii")
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


# A guest transport error counts as isolation only if SSH returned normally.
# A missing interpreter, a broken command or an unexpected reply fails the lab.
GUEST_PROBE = f"""
import http.client,sys
port,nonce = sys.argv[1:]
c = http.client.HTTPConnection('{GATEWAY}', int(port), timeout=5)
try:
    c.request('GET','/'+nonce)
    r = c.getresponse()
    print('reachable' if r.status == 200 and r.read(128).decode('ascii') == nonce else 'unexpected')
except (OSError, http.client.RemoteDisconnected):
    print('blocked')
finally:
    c.close()
"""


class Lab:
    def __init__(self, root, args):
        self.root = root
        self.binary = str(args.binary.resolve(strict=True))
        self.home = root / "state"
        self.marker = secrets.token_hex(16)
        self.port = None
        self.token = self.csrf = ""
        self.ids = []
        self.server = self.target = self.thread = None
        # Keep all application state, sockets, guest identities and logs
        # private. Never inherit API keys, SSH agents or other controller state.
        self.env = {
            "PATH": "/usr/local/bin:/usr/bin:/bin",
            "LC_ALL": "C", "HOME": str(root), "TMPDIR": str(root),
            "MEADOWVM_HOME": str(self.home), "MEADOWVM_PORT": "0",
            "MEADOWVM_NO_BROWSER": "1", "MEADOWVM_HOST_LABEL": "Disposable lab",
        }

    def cli(self, *args, timeout=20):
        result = subprocess.run([self.binary, *args], cwd=self.root, env=self.env, stdin=subprocess.DEVNULL,
                                capture_output=True, timeout=timeout)
        check(result.returncode == 0, "local CLI " + args[0] + " failed")
        return result.stdout.decode("utf-8").strip()

    def request(self, method, path, data=None, expect=200, anonymous=False):
        check(path.startswith("/api/") and self.port, "invalid local API target")
        headers = {"Content-Type": "application/json", "Origin": f"http://127.0.0.1:{self.port}"}
        if not anonymous:
            headers["Authorization"] = "Bearer " + self.token
            if method != "GET":
                headers["X-MeadowVM-CSRF"] = self.csrf
        c = http.client.HTTPConnection(LOOPBACK, self.port, timeout=15)
        try:
            c.request(method, path, body=None if data is None else json.dumps(data).encode(), headers=headers)
            r = c.getresponse()
            section = path.split("/")[2]
            check(r.status == expect, f"{method} {section}: expected {expect}, received {r.status}")
            return json.loads(r.read(2 * 1024 * 1024))
        finally:
            c.close()

    def login(self):
        # The CLI asks the private control socket for a single-use browser ticket.
        # Neither the ticket nor the resulting bearer is printed or persisted.
        link = self.cli("url")
        m = re.fullmatch(r"http://127\.0\.0\.1:(\d+)/#token=([A-Za-z0-9_-]{16,160})", link)
        check(m, "invalid login URL")
        self.port = int(m[1])
        only_loopback(self.port)
        body = {"token": m[2]}
        result = self.request("POST", "/api/session", body, anonymous=True)
        self.token = result["accessToken"]
        self.request("POST", "/api/session", body, expect=401, anonymous=True)
        self.csrf = self.state()["csrf"]
        check(self.token and self.csrf, "missing browser session")

    def state(self):
        return self.request("GET", "/api/state")

    def current(self, key):
        vm = next((v for v in self.state()["instances"] if v["id"] == key), None)
        check(vm is not None, "missing lab guest")
        check(vm["status"] != "error" and not vm.get("shutdownPending"), "unexpected guest error")
        return vm

    def boot(self, key):
        def ready():
            v = self.current(key)
            return v if v["status"] == "running" and v.get("ready") else None
        vm = until(ready, "await SSH readiness")
        only_loopback(vm["sshPort"])
        output = self.cli("ssh", key,
                          "set -e; test $(id -un) = alpine; test $(uname -m) = x86_64; "
                          "test $(doas -n id -u) = 0; doas -n cloud-init status --wait >/dev/null; "
                          "cat /proc/sys/kernel/random/boot_id", timeout=120)
        check(re.fullmatch(r"[0-9a-f-]{36}", output), "SSH guest checks failed")
        return output

    def stopped(self, key):
        until(lambda: self.current(key)["status"] == "stopped", "normal shutdown", 75)

    def create(self, name):
        data = {"name": name, "imageId": IMAGE_ID, "cpus": 1, "memoryMiB": 768, "diskGiB": 3}
        v = self.request("POST", "/api/instances", data, expect=202)
        check(re.fullmatch(r"v-[a-f0-9]{12}", v["id"]), "invalid instance ID")
        self.ids.append(v["id"])
        check(all(v[k] == value for k, value in data.items()), "unexpected guest specification")
        check(v["network"] == "isolated" and not v.get("ports"), "unsafe initial network")
        return v["id"]

    def configure(self, key, mode, extra):
        check(key in self.ids and mode in ("isolated", "nat"), "invalid lab target")
        self.stopped(key)
        cfg = {"network": mode, "cpus": 1, "memoryMiB": 768, "ports": [{"host": extra, "guest": 22}]}
        self.request("PATCH", "/api/instances/" + key, cfg, expect=202)
        v = self.current(key)
        check(all(v[k] == value for k, value in cfg.items()), "network configuration readback")

    def mapped_ssh(self, key, port, boot_id):
        only_loopback(port)
        # A fresh host-port entry is permitted, but the generated identity must
        # actually log in and return the same boot ID as the default mapping.
        vm_dir = self.home / "vms" / key
        result = subprocess.run([
            "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
            "-o", "IdentityAgent=none", "-o", "ConnectTimeout=10", "-o", "StrictHostKeyChecking=accept-new",
            "-o", "UserKnownHostsFile=" + str(vm_dir / "known_hosts"),
            "-i", str(vm_dir / "id_ed25519"), "-p", str(port), "alpine@127.0.0.1",
            "cat /proc/sys/kernel/random/boot_id",
        ], env=self.env, cwd=self.root, stdin=subprocess.DEVNULL, capture_output=True, timeout=20)
        check(result.returncode == 0 and result.stdout.decode().strip() == boot_id, "TCP mapping SSH identity")

    def probe(self, key, reachable):
        nonce, port = self.target.nonce, self.target.server_port
        only_loopback(port)
        def local_check():
            c = http.client.HTTPConnection(LOOPBACK, port, timeout=3)
            try:
                c.request("GET", "/" + nonce)
                r = c.getresponse()
                check(r.status == 200 and r.read() == nonce.encode(), "loopback target is unavailable")
            finally:
                c.close()
        local_check()
        before = self.target.hits
        command = shlex.join(["python3", "-I", "-S", "-c", GUEST_PROBE, str(port), nonce])
        out = self.cli("ssh", key, command)
        check(out == ("reachable" if reachable else "blocked"), "guest gateway isolation mismatch")
        check(self.target.hits - before == int(reachable), "unexpected guest HTTP hit count")
        local_check()

    def batch(self, operation, targets, skipped=()):
        path = "/api/batches"
        plan = self.request("POST", path + "/preview", {"action": operation, "ids": targets})
        ident = plan["id"]
        check(re.fullmatch(r"[A-Za-z0-9_-]{1,128}", ident) and plan["action"] == operation, "bad preview")
        def verify(value, final):
            check(value["id"] == ident and value["action"] == operation, "different batch returned")
            items = value["items"]
            check(len(items) == len(targets) and {i["id"] for i in items} == set(targets), "different targets")
            for item in items:
                permitted = ({"skipped"} if item["id"] in skipped else
                             ({"succeeded"} if final else {"eligible"}))
                check(item["status"] in permitted and item["message"], "per-instance batch result mismatch")
        verify(plan, False)
        body = {"id": ident}
        accepted = self.request("POST", path + "/confirm", body, expect=202)
        check(accepted["id"] == ident, "different confirmation ID")
        self.request("POST", path + "/confirm", body, expect=409)
        def completed():
            status = self.request("GET", path + "/" + ident)
            return status if status["done"] else None
        final = until(completed, "batch completion", 180)
        verify(final, True)
        history = self.request("GET", path)["batches"]
        persisted = next((v for v in history if v["id"] == ident), None)
        check(persisted == final, "lost batch result on refresh")
        ok(f"batch {operation}: succeeded={len(targets)-len(skipped)} skipped={len(skipped)}; duplicate blocked")

    def run(self, image):
        (self.root / "owner").write_text(self.marker)
        directory = self.home / "images"
        directory.mkdir(mode=0o700, parents=True)
        copy_verified(image, directory / IMAGE_NAME)
        accel = accelerator(self.env)
        self.env["MEADOWVM_ACCEL"] = accel
        self.server = subprocess.Popen([self.binary, "serve"], cwd=self.root, env=self.env,
                                       stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                       stderr=subprocess.DEVNULL)
        until(lambda: (self.home / "endpoint.json").is_file(), "controller startup", 20)
        self.login()
        empty = self.state()
        check(not empty["instances"] and empty["host"]["accelerator"] == accel, "unexpected initial state")
        check(empty["host"]["freeDiskGiB"] >= 2, "insufficient temporary storage")
        until(lambda: any(x["id"] == IMAGE_ID and x["status"] == "ready" for x in self.state()["images"]),
              "offline image verification", 20)
        ok(f"empty Linux runner, one-time browser session, pinned image, {accel.upper()}")
        self.target = http.server.HTTPServer((LOOPBACK, 0), LocalTarget)
        self.target.nonce, self.target.hits = secrets.token_hex(16), 0
        self.thread = threading.Thread(target=self.target.serve_forever, daemon=True)
        self.thread.start()

        a, b = self.create("lab-a"), self.create("lab-b")
        first, second = self.boot(a), self.boot(b)
        check(first != second, "guest boot IDs must be unique")
        self.probe(b, False)
        ok("two independent 1 vCPU / 768 MiB guests, SSH and isolated egress blocked")
        self.request("POST", "/api/instances/" + b + "/stop", {}, 202)
        self.stopped(b)
        reserved = {v["sshPort"] for v in self.state()["instances"]}
        for _ in range(10):
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as reservation:
                reservation.bind((LOOPBACK, 0))
                extra = reservation.getsockname()[1]
            if extra not in reserved:
                break
        check(extra not in reserved, "no distinct forwarding port available")
        self.configure(b, "isolated", extra)
        self.batch("start", [a, b], skipped=[a])
        check(self.boot(a) == first, "skipped VM restarted unexpectedly")
        boot = self.boot(b)
        check(boot != second, "start failed to create a fresh boot")
        self.mapped_ssh(b, extra, boot)
        self.probe(b, False)
        ok("extra loopback-only SSH mapping under isolation")

        self.batch("restart", [a, b])
        check(self.boot(a) != first and self.boot(b) != boot, "restart failed to change guest boot IDs")
        self.batch("stop", [a, b])
        self.stopped(a)
        self.stopped(b)
        check(not listeners(extra), "forward remained after shutdown")

        self.configure(b, "nat", extra)
        self.batch("start", [b])
        boot = self.boot(b)
        self.mapped_ssh(b, extra, boot)
        self.probe(b, True)
        ok("NAT reached the private namespace HTTP target only")

        self.batch("stop", [b])
        self.configure(b, "isolated", extra)
        self.batch("start", [b])
        boot = self.boot(b)
        self.mapped_ssh(b, extra, boot)
        self.probe(b, False)
        ok("isolation restored; HTTP blocked, explicit SSH mapping still works")
        self.batch("stop", [a, b], skipped=[a])
        self.stopped(a)
        self.stopped(b)
        for key in self.ids:
            self.request("DELETE", "/api/instances/" + key, {}, expect=202)
        check(not self.state()["instances"] and not listeners(extra), "lab guests still present")
        self.ids.clear()
        ok("guests deleted, no forwarded listener remains")

    def close(self):
        if self.target:
            if self.thread and self.thread.is_alive():
                self.target.shutdown()
                self.thread.join(timeout=3)
            self.target.server_close()
        if not self.server:
            return
        try:
            if self.server.poll() is None and (self.root / "owner").read_text() == self.marker:
                # Emergency cleanup is confined to IDs returned by this run.
                for key in self.ids:
                    try:
                        self.cli("force-stop", key, timeout=4)
                    except Exception:
                        pass
        finally:
            if self.server.poll() is None:
                self.server.terminate()
                try:
                    self.server.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    self.server.kill()
                    self.server.wait(timeout=3)
        # Namespace PID 1 exiting is the final guard for detached QEMU processes.


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable", action="store_true")
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--image", type=Path, required=True)
    args = parser.parse_args()
    guard(args)
    os.umask(0o077)
    def stop(*_):
        raise Failure("lab interrupted or timed out")
    for sig in [signal.SIGTERM, signal.SIGINT, signal.SIGALRM]:
        signal.signal(sig, stop)
    signal.alarm(21 * 60)
    with tempfile.TemporaryDirectory(dir="/tmp", prefix="meadow-lab-") as directory:
        lab = Lab(Path(directory), args)
        try:
            lab.run(args.image)
        finally:
            signal.alarm(0)
            lab.close()
    ok("temporary test state removed")


if __name__ == "__main__":
    try:
        main()
    except Failure as err:
        print("FAIL", err, file=sys.stderr)
        sys.exit(1)
    except Exception as err:
        # Never dump response bodies, credentials, private paths or guest output.
        print("FAIL", type(err).__name__, file=sys.stderr)
        sys.exit(1)
