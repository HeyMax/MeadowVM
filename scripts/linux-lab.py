#!/usr/bin/env python3
"""Destructive only inside an explicitly authorized disposable Linux lab.

Run via .github/workflows/linux-lab.yml. Requires an already-built CLI, a
pre-verified Alpine amd64 image, an OpenSSH server executable and private PID,
network and mount namespaces. The separate opt-in HTTPS probe uses normal
runner egress to verify a public checksum. Both controllers, sshd and the
synthetic guest HTTP target bind only to loopback. The peer starts without
an image, and the source of a cold copy remains off until both are deleted.
"""
import argparse
import base64
import copy
import hashlib
import http.client
import http.server
import json
import os
from pathlib import Path
import platform
import pwd
import re
import secrets
import shlex
import shutil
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
SSH_USER = "mvssh"
REMOTE_ROOT = Path("/tmp/mvssh")
DISPATCH = "/api/dispatch"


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
    for exe in (args.binary, args.sshd):
        check(exe.is_absolute() and exe.is_file() and not exe.is_symlink() and os.access(exe, os.X_OK),
              "expected an executable lab input")
    account = pwd.getpwuid(os.getuid())
    check(account.pw_name == SSH_USER and account.pw_dir == str(REMOTE_ROOT)
          and os.path.samefile("/tmp/lab-passwd", "/etc/passwd"), "expected private lab user")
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


def sha256(path):
    check(path.is_file() and not path.is_symlink(), "expected a regular lab file")
    with path.open("rb") as data:
        return hashlib.file_digest(data, "sha256").hexdigest()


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


def start_sshd(local, remote, executable):
    # No daemon, keys, memberships or login settings survive the namespace.
    # Both processes use the lab UID. OpenSSH derives the remote HOME from
    # the private passwd mount; the local controller has an independent HOME.
    user_key = local.root / "login"
    host_key = remote.root / "host"
    for path in (user_key, host_key):
        p = subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-C", "meadowvm-lab", "-N", "", "-f", str(path)],
                           env=local.env, stdin=subprocess.DEVNULL, capture_output=True, timeout=10)
        check(p.returncode == 0 and path.stat().st_mode & 0o777 == 0o600, "generate disposable SSH key")
    with socket.socket() as s:
        s.bind((LOOPBACK, 0))
        port = s.getsockname()[1]
    known = local.root / "known_hosts"
    known.write_text(f"[{LOOPBACK}]:{port} " + host_key.with_suffix(".pub").read_text())
    local.env.update(MEADOWVM_SSH_IDENTITY=str(user_key), MEADOWVM_KNOWN_HOSTS=str(known))
    ssh = remote.root / ".ssh"
    ssh.mkdir(mode=0o700)
    (ssh / "authorized_keys").write_text(user_key.with_suffix(".pub").read_text())
    node = remote.root / ".local/bin/meadowvm"
    node.parent.mkdir(mode=0o700, parents=True)
    node.symlink_to(remote.binary)  # executable on the work mount, outside noexec /tmp
    config = remote.root / "sshd_config"
    config.write_text(f"""ListenAddress {LOOPBACK}:{port}
HostKey {host_key}
PidFile none
AllowUsers {SSH_USER}
AuthorizedKeysFile .ssh/authorized_keys
AuthenticationMethods publickey
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
PermitTTY no
AllowAgentForwarding no
AllowTcpForwarding local
AllowStreamLocalForwarding no
PermitOpen {LOOPBACK}:{remote.port}
UsePAM no
UseDNS no
""")
    daemon = subprocess.Popen([str(executable), "-D", "-e", "-f", str(config)], env=remote.env,
                              cwd=remote.root, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL)
    def ready():
        check(daemon.poll() is None, "disposable unprivileged sshd exited")
        return listeners(port)
    until(ready, "disposable sshd startup", 10)
    only_loopback(port)
    # Prove key authentication and login HOME independently of node discovery.
    probe = subprocess.run([
        "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
        "-o", "IdentityAgent=none", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=5",
        "-o", "UserKnownHostsFile=" + str(known), "-i", str(user_key), "-p", str(port),
        SSH_USER + "@" + LOOPBACK, 'test "$HOME" = /tmp/mvssh && test -x "$HOME/.local/bin/meadowvm"',
    ], env=local.env, stdin=subprocess.DEVNULL, capture_output=True, timeout=10)
    check(probe.returncode == 0, "pinned loopback SSH login and remote executable")
    ok("temporary non-root SSH user, ephemeral keys, pinned host, loopback only")
    return daemon, port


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



# Runs as root *inside the disposable guest*, via its generated SSH identity.
# No device names are supplied by the sender. Only the exact VM-bound QEMU
# USB serial is eligible, and the device is opened read-only. The root disk,
# even if it has a matching volume label, cannot be selected.
GUEST_DROP = r"""
import hashlib, json, os, re, stat, subprocess, sys, tempfile, time
from pathlib import Path


def require(condition):
    if not condition:
        raise ValueError('mismatch')


def inspect_fat(read, sectors):
    mbr = read(0, 512)
    u16 = lambda b, pos: int.from_bytes(b[pos:pos + 2], 'little')
    u32 = lambda b, pos: int.from_bytes(b[pos:pos + 4], 'little')
    start = u32(mbr, 454)
    require(mbr[510:] == b'\x55\xaa' and mbr[450] == 12 and start == 2048
            and start + u32(mbr, 458) == sectors)
    bpb = read(start * 512, 512)
    require(bpb[71:90] == b'MEADOWDROP FAT32   ' and bpb[510:] == b'\x55\xaa'
            and u16(bpb, 11) == 512 and u32(bpb, 32) == sectors - start)
    table, size = start + u16(bpb, 14), u32(bpb, 36)
    first, spc = table + bpb[16] * size, bpb[13]
    require(bpb[16] == 2 and spc in (1, 2, 4, 8) and 0 < size <= 8192 and first < sectors)
    fat = read(table * 512, size * 512)
    seen = set()

    def chain(cluster):
        result = bytearray()
        while cluster < 0x0ffffff8:
            require(2 <= cluster < min(len(fat) // 4, (sectors - first) // spc + 2)
                    and cluster not in seen and len(result) < 2 * 1024 * 1024)
            seen.add(cluster)
            result.extend(read((first + (cluster - 2) * spc) * 512, spc * 512))
            cluster = u32(fat, cluster * 4) & 0x0fffffff
        return result

    directory = chain(u32(bpb, 44))
    require(directory[:11] == b'MEADOWDROP ' and directory[11] == 8)
    names, long = {}, bytearray()
    for offset in range(32, len(directory), 32):
        entry = directory[offset:offset + 32]
        if not entry[0]:
            break
        if entry[11] == 15:
            long = entry[1:11] + entry[14:26] + entry[28:32] + long
            continue
        name = long.decode('utf-16le').split('\0', 1)[0]
        long.clear()
        length = u32(entry, 28)
        cluster = u16(entry, 20) << 16 | u16(entry, 26)
        require(entry[11] == 0x21 and name and name not in names and (cluster == 0) == (length == 0))
        content = chain(cluster) if cluster else b''
        require(length <= len(content) < length + spc * 512)
        names[name] = [length, hashlib.sha256(content[:length]).hexdigest()]
    return names


def module(name):
    try:
        subprocess.run(['modprobe', name], capture_output=True, timeout=4)
    except FileNotFoundError:
        pass


def probe():
    serial, boot, payload = sys.argv[1:]
    expected = json.loads(payload)
    if Path('/proc/sys/kernel/random/boot_id').read_text().strip() != boot:
        return 'rebooted'
    if expected:
        for driver in ('xhci_pci', 'usb_storage', 'sd_mod'):
            module(driver)
    until = time.monotonic() + 32
    while time.monotonic() < until:
        devices = []
        for path in Path('/sys/bus/usb/devices').glob('*/serial'):
            try:
                if path.read_text().strip() == serial:
                    devices.append(path.parent.resolve())
            except FileNotFoundError:
                pass
        if not devices and not expected:
            return 'absent'
        if expected and len(devices) == 1:
            drives = [p for p in Path('/sys/class/block').glob('sd*')
                      if re.fullmatch('sd[a-z]+', p.name) and devices[0] in p.resolve().parents]
            if len(drives) == 1:
                disk = drives[0]
                node = Path('/dev') / disk.name
                part = Path(str(node) + '1')
                if node.exists() and part.exists():
                    break
        time.sleep(.4)
    else:
        return 'usb-timeout' if not devices else 'block-timeout'
    require((disk / 'ro').read_text().strip() == '1')
    sectors = int((disk / 'size').read_text())
    require(65525 < sectors < 128 * 1024 * 2)
    devnum = lambda p: os.makedev(*map(int, (p / 'dev').read_text().split(':')))
    fd = os.open(node, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC)
    try:
        st = os.fstat(fd)
        require(stat.S_ISBLK(st.st_mode) and st.st_rdev == devnum(disk))
        require(inspect_fat(lambda off, n: os.pread(fd, n, off), sectors) == expected)
    finally:
        os.close(fd)
    module('vfat')
    if 'vfat' not in Path('/proc/filesystems').read_text().split():
        return 'raw-no-vfat'
    # Optional second check via the kernel filesystem driver. Never mount
    # anything until the serial, label, partition and raw content all match.
    p = Path('/sys/class/block') / part.name
    require(p.resolve().parent == disk.resolve() and int((p / 'start').read_text()) == 2048
            and stat.S_ISBLK(part.lstat().st_mode) and part.stat().st_rdev == devnum(p))
    point = Path(tempfile.mkdtemp(prefix='meadowdrop-'))
    try:
        mount = subprocess.run(['mount', '-t', 'vfat', '-o', 'ro,nosuid,nodev,noexec,utf8=1',
                                str(part), str(point)], capture_output=True, timeout=6)
        if mount.returncode:
            return 'raw-no-mount'
        try:
            require({f.name: [f.stat().st_size, hashlib.sha256(f.read_bytes()).hexdigest()]
                     for f in point.iterdir()} == expected)
        finally:
            subprocess.run(['umount', str(point)], check=True, capture_output=True, timeout=6)
    finally:
        point.rmdir()
    return 'mounted'


if __name__ == '__main__':
    try:
        print(probe())
    except Exception:
        print('verification-failed')
"""


class Lab:
    def __init__(self, root, args, remote=False):
        self.root = root
        self.binary = str(args.binary.resolve(strict=True))
        self.home = root / (".meadowvm" if remote else "state")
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
            "MEADOWVM_NO_BROWSER": "1", "MEADOWVM_HOST_LABEL": "SSH lab" if remote else "Disposable lab",
        }

    def cli(self, *args, timeout=20):
        result = subprocess.run([self.binary, *args], cwd=self.root, env=self.env, stdin=subprocess.DEVNULL,
                                capture_output=True, timeout=timeout)
        check(result.returncode == 0, "local CLI " + args[0] + " failed")
        return result.stdout.decode("utf-8").strip()

    def request(self, method, path, data=None, expect=200, anonymous=False):
        check(path.startswith("/api/") and self.port, "invalid local API target")
        media = "application/octet-stream" if isinstance(data, bytes) else "application/json"
        headers = {"Content-Type": media, "Origin": f"http://127.0.0.1:{self.port}"}
        if not anonymous:
            headers["Authorization"] = "Bearer " + self.token
            if method != "GET":
                headers["X-MeadowVM-CSRF"] = self.csrf
        timeout = 45 if path == DISPATCH + "/preview" else 15
        c = http.client.HTTPConnection(LOOPBACK, self.port, timeout=timeout)
        try:
            body = data if data is None or isinstance(data, bytes) else json.dumps(data).encode()
            c.request(method, path, body=body, headers=headers)
            r = c.getresponse()
            section = path.split("/")[2]
            if path.startswith(DISPATCH + "/"):
                section += "/" + path.split("/")[3]
            check(r.status == expect, f"{method} {section}: expected {expect}, received {r.status}")
            body = r.read(2 * 1024 * 1024)
            return json.loads(body) if r.status < 400 else None
        finally:
            c.close()

    def login(self, link=None):
        # The CLI asks the private control socket for a single-use browser ticket.
        # Neither the ticket nor the resulting bearer is printed or persisted.
        if link is None:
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

    def create(self, name, network=None, desktop=False):
        data = {"name": name, "imageId": IMAGE_ID, "cpus": 1, "memoryMiB": 768, "diskGiB": 3}
        if network is not None:
            data["network"] = network
        if desktop:
            data["desktop"] = True
        v = self.request("POST", "/api/instances", data, expect=202)
        check(re.fullmatch(r"v-[a-f0-9]{12}", v["id"]), "invalid instance ID")
        self.ids.append(v["id"])
        check(all(v[k] == value for k, value in data.items()), "unexpected guest specification")
        check(v["network"] == (network or "nat") and not v.get("ports"), "unexpected initial network")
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

    def catalog_entry(self):
        return next(item for item in self.state()["images"] if item["id"] == IMAGE_ID)

    def start(self, image=None):
        (self.root / "owner").write_text(self.marker)
        directory = self.home / "images"
        directory.mkdir(mode=0o700, parents=True)
        if image is not None:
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
        if image is None:
            check(not self.catalog_entry().get("cached") and not (directory / IMAGE_NAME).exists(),
                  "SSH peer must start with an empty image cache")
            ok(f"SSH peer, one-time browser session, empty image cache, {accel.upper()}")
        else:
            until(lambda: self.catalog_entry()["status"] == "ready", "offline image verification", 20)
            ok(f"empty Linux runner, one-time browser session, pinned image, {accel.upper()}")

    def desktop(self, key):
        # Read QEMU's RFB greeting through an actual browser-style WebSocket
        # upgrade on the SSH gateway, never through a direct VNC connection.
        ticket = self.request("POST", f"/api/instances/{key}/desktop", {})["ticket"]
        check(re.fullmatch(r"[A-Za-z0-9_-]{16,160}", ticket), "invalid desktop ticket")
        host = f"{LOOPBACK}:{self.port}"
        nonce = base64.b64encode(secrets.token_bytes(16)).decode()
        accept = hashlib.sha1((nonce + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest()
        request = (f"GET /api/desktop/{ticket} HTTP/1.1\r\nHost: {host}\r\nOrigin: http://{host}\r\n"
                   f"Upgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {nonce}\r\n"
                   "Sec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: binary\r\n\r\n")
        with socket.create_connection((LOOPBACK, self.port), timeout=12) as conn:
            conn.sendall(request.encode("ascii"))
            with http.client.HTTPResponse(conn) as res:
                res.begin()
                check(res.status == 101 and res.getheader("Sec-WebSocket-Protocol") == "binary"
                      and res.getheader("Sec-WebSocket-Accept") == base64.b64encode(accept).decode(),
                      "remote desktop WebSocket upgrade")
                banner = b""
                while len(banner) < 12:
                    header = res.fp.read(2)
                    check(len(header) == 2 and header[0] == 0x82 and 0 < header[1] <= 12 - len(banner),
                          "remote desktop binary framing")
                    fragment = res.fp.read(header[1])
                    check(len(fragment) == header[1], "short remote desktop greeting")
                    banner += fragment
                check(banner == b"RFB 003.008\n", "remote desktop RFB greeting")

    def dispatch(self, host, kind, expected_cache=None, **params):
        print("CHECK", kind, "dispatch preview and SSH confirmation", flush=True)
        if kind != "create":
            params["hostId"] = host
        plan = self.request("POST", DISPATCH + "/preview", {"kind": kind, **params})
        candidates = {c["hostId"]: c for c in plan["candidates"]}
        check(plan["kind"] == kind and plan["id"] and plan["expiresAt"]
              and len(candidates) == len(plan["candidates"]) and host in candidates
              and candidates[host]["eligible"] and candidates[host]["arch"] == "amd64",
              kind + " preview missing eligible SSH peer")
        if expected_cache is not None:
            check(candidates[host]["cached"] is expected_cache, "image preview reported wrong target cache")
        if kind == "create":
            # The two controllers see identical hardware, but only the local
            # one has a running guest. The idle peer should rank first.
            check(set(candidates) == {"local", host} and plan["recommended"] == host
                  and plan["candidates"][0]["hostId"] == host
                  and candidates[host]["availableMiB"] > candidates["local"]["availableMiB"],
                  "placement did not prefer the idle SSH peer")
            check(all(c["eligible"] and c["cached"] and c["availableMiB"] >= params["request"]["memoryMiB"]
                      and c["freeDiskGiB"] >= 2 for c in candidates.values()),
                  "placement omitted capacity or verified image")

        confirm = DISPATCH + "/confirm"
        body = {"id": plan["id"], "hostId": host}
        other = "0" * 32 if host != "0" * 32 else "1" * 32
        self.request("POST", confirm, {**body, "hostId": other}, expect=409)
        if kind == "create":
            outsider = copy.copy(self)
            outsider.login()
            check(not outsider.request("GET", DISPATCH)["jobs"], "dispatch history leaked across sessions")
            outsider.request("POST", confirm, body, expect=409)
        job = self.request("POST", confirm, body, expect=202)
        check(job["id"] and job["kind"] == kind and job["hostId"] == host,
              kind + " confirmation changed destination")
        self.request("POST", confirm, body, expect=409)

        def completed():
            matches = [j for j in self.request("GET", DISPATCH)["jobs"] if j["id"] == job["id"]]
            check(len(matches) == 1, kind + " dispatch job missing or duplicated")
            entry = matches[0]
            check(entry["kind"] == kind and entry["hostId"] == host
                  and entry["status"] in ("running", "succeeded"), kind + " SSH dispatch failed")
            return entry if entry["status"] == "succeeded" else None

        return until(completed, kind + " dispatch completion", 240)

    def sync_image(self, remote, host):
        image = remote.home / "images" / IMAGE_NAME
        check(not image.exists() and not remote.catalog_entry().get("cached"), "SSH peer cache not cold")
        job = self.dispatch(host, "image", expected_cache=False, imageId=IMAGE_ID)
        until(lambda: remote.catalog_entry()["status"] == "ready", "peer image verification", 30)
        check(job["bytes"] == IMAGE_BYTES and image.stat().st_size == IMAGE_BYTES
              and not image.samefile(self.home / "images" / IMAGE_NAME) and sha256(image) == IMAGE_SHA,
              "synced image size, independence or SHA-256")
        saved = image.stat()
        reused = self.dispatch(host, "image", expected_cache=True, imageId=IMAGE_ID)
        check(reused["bytes"] == 0 and os.path.samestat(saved, image.stat())
              and saved.st_mtime_ns == image.stat().st_mtime_ns and sha256(image) == IMAGE_SHA,
              "cached image was rewritten")
        ok("cold SSH image sync verified against pinned SHA-256; second sync reused cache")

    def identity(self, key):
        # Compare a per-run marker and the guest's own public SSH host key.
        # Neither the marker nor the key is emitted to the Actions log.
        value = self.cli("ssh", key, "set -e; cat ~/.lab-marker; doas -n cat /etc/ssh/ssh_host_ed25519_key.pub")
        check(re.fullmatch(r"[a-f0-9]{32}\nssh-ed25519 [^\n]+", value), "missing guest marker or SSH host key")
        return hashlib.sha256(value.encode()).digest()

    def migrate(self, proxy, host, key, identity):
        source = self.current(key)
        check(source["status"] == "stopped" and source["network"] == "nat"
              and not source.get("snapshots") and not source.get("payloadBytes") and not source.get("iso")
              and not any(v["id"] == key for v in proxy.state()["instances"]), "invalid cold-copy fixture")
        disk = self.home / "vms" / key / "system.qcow2"
        original = sha256(disk)
        job = self.dispatch(host, "migrate", instanceId=key)
        check(job["instanceId"] == key and job["bytes"] > 0, "cold migration job identity or size")
        proxy.ids.append(key)
        target = proxy.current(key)
        check(target["status"] == "stopped" and target["standalone"] and target["network"] == "isolated"
              and not target.get("ports") and not target.get("ready")
              and target["sshPort"] != source["sshPort"] and not listeners(target["sshPort"])
              and all(target[k] == source[k] for k in ("name", "id", "createdAt", "imageId", "cpus", "memoryMiB", "diskGiB"))
              and not disk.samefile(proxy.home / "vms" / key / "system.qcow2"), "unsafe cold migration target")
        self.stopped(key)
        instance = "/api/instances/" + key
        proxy.request("POST", instance + "/start", {}, 202)
        proxy.boot(key)
        check(proxy.identity(key) == identity, "migrated marker or SSH host identity changed")
        proxy.target = self.target
        proxy.probe(key, False)
        check(self.current(key)["status"] == "stopped", "duplicate live copy")
        proxy.request("POST", instance + "/stop", {}, 202)
        proxy.stopped(key)
        proxy.request("DELETE", instance, {}, 202)
        proxy.ids.remove(key)
        kept = self.current(key)
        check(all(kept[k] == source[k] for k in ("status", "network", "sshPort", "id"))
              and sha256(disk) == original and not listeners(target["sshPort"]), "source or cleanup mismatch")
        ok("cold copy: same ID, marker and SSH identity; new port, isolation, unchanged stopped source disk")


    def drop(self, key, boot, remote):
        """Use only the SSH gateway for mutation and check the peer independently."""
        check(key in remote.ids and self.port != remote.port and self.state()["remote"],
              "drop test must use the registered peer gateway")
        vm = self.current(key)
        check(vm["desktop"] and vm["status"] == "running", "drop needs running graphical Linux")
        path = f"/api/instances/{key}/drop"
        wrong = "v-" + ("0" if key[2] != "0" else "1") + key[3:]
        # Mirror vm.identity / dropSerial, not device enumeration order.
        ident = bytearray(hashlib.sha256(
            f"meadowvm-v1\0{key}\0{remote.home / 'vms' / key}".encode()).digest())
        ident[6] = ident[6] & 15 | 0x50
        serial = "MD" + ident[:8].hex()

        def post(batch, expect=200, *, client=self, anonymous=False, **changes):
            manifest = {"instanceId": key, "createdAt": vm["createdAt"],
                        "files": [{"name": name, "size": len(data)} for name, data in batch]}
            manifest.update(changes)
            data = json.dumps(manifest, ensure_ascii=False, separators=(",", ":")).encode() + b"\n"
            result = client.request("POST", path, data + b"".join(buf for _, buf in batch), expect, anonymous)
            if expect == 200:
                check(result == {"ok": True}, "drop response")

        def inventory(files):
            for endpoint in (self, remote):
                v = endpoint.current(key)
                check(v["status"] == "running" and v["createdAt"] == vm["createdAt"]
                      and v.get("dropAttached", False) == bool(files) and v.get("dropCount", 0) == len(files)
                      and v.get("dropBytes", 0) == sum(len(data) for _, data in files), "drop inventory mismatch")

        def guest(files):
            expected = {name: [len(data), hashlib.sha256(data).hexdigest()] for name, data in files}
            command = shlex.join(["doas", "-n", "python3", "-I", "-S", "-c", GUEST_DROP,
                                  serial, boot, json.dumps(expected)])
            result = remote.cli("ssh", key, command, timeout=75)
            if not files:
                check(result == "absent", "MEADOWDROP still present or guest restarted")
                return
            messages = {
                "mounted": "guest USB, FAT32 raw and read-only VFAT mount",
                "raw-no-vfat": "guest USB and raw FAT32 only (guest lacks vfat)",
                "raw-no-mount": "guest USB and raw FAT32 only (VFAT mount unavailable)",
            }
            if result in ("rebooted", "usb-timeout", "block-timeout", "verification-failed"):
                raise Failure("MEADOWDROP guest " + result)
            check(result in messages, "unexpected guest USB verifier response")
            ok("MEADOWDROP: " + messages[result] + ", exact filenames, sizes and SHA-256")

        inventory([])
        guest([])
        small = [("test.txt", b"no")]
        post(small, 401, anonymous=True)
        bad = copy.copy(self)
        bad.csrf = ""
        post(small, 403, client=bad)
        post(small, 400, instanceId=wrong)
        post(small, 409, createdAt="2000-01-01T00:00:00Z")
        post(small, 400, files=[{"name": "huge", "size": (2 << 30) + 1}])
        post(small, 400, files=[{"name": "short", "size": 1}])
        post([(f"file-{i}", b"") for i in range(33)], 400)
        post([("../escape", b"")], 400)
        post([("AutoRun.InF", b"")], 400)
        post([("same", b""), ("SAME", b"")], 400)
        inventory([])
        ok("gateway drops rejected without authorization/CSRF or with wrong identity, invalid names, lengths or count")
        for files in [
            [("MiXeD-文件传输.txt", secrets.token_bytes(69157)), ("empty.bin", b""),
             ("space and CASE.zip", secrets.token_bytes(513))],
            [("second-开箱.bin", secrets.token_bytes(8231))],
        ]:
            post(files)
            inventory(files)
            post(small, 409)
            self.request("DELETE", path, {"instanceId": wrong}, expect=403)
            bad.request("DELETE", path, {"instanceId": key}, expect=403)
            inventory(files)
            guest(files)
            check(self.request("DELETE", path, {"instanceId": key}) == {"ok": True}, "drop eject response")
            inventory([])
            guest([])
            self.request("DELETE", path, {"instanceId": key}, expect=409)
        check(remote.boot(key) == boot, "drop changed the remote guest boot ID")
        ok("SSH gateway MEADOWDROP: no overwrite, safe eject, reattach, guest disappearance and unchanged boot ID")

    def fleet(self, remote, ssh_port, local_id, source_id, identity):
        self.request("POST", f"/api/instances/{local_id}/start", {}, 202)
        local_boot = self.boot(local_id)
        before = {v["id"]: v["status"] for v in self.state()["instances"]}
        path = "/api/hosts"
        initial = self.request("GET", path)
        check(not initial["hosts"] and not initial.get("remote"), "expected empty local inventory")
        spec = {"label": "SSH lab", "address": LOOPBACK, "user": SSH_USER, "port": ssh_port}
        host = self.request("POST", path, spec)
        check(re.fullmatch(r"[A-Za-z0-9_-]{1,128}", host["id"]) and host["online"]
              and all(host[k] == v for k, v in spec.items()), "SSH registration")
        check([h["id"] for h in self.request("GET", path)["hosts"]] == [host["id"]], "saved SSH host")
        entry = path + "/" + host["id"]
        link = self.request("POST", entry + "/open", {})["url"]
        # Keep an independent direct session as the oracle for removal and
        # cleanup. The proxy shares the remote lab's guest ID cleanup list.
        proxy = copy.copy(remote)
        proxy.login(link)
        check(proxy.port not in (self.port, remote.port, ssh_port), "gateway must have its own port")
        state = proxy.state()
        check(state["remote"] and not state["instances"], "wrong remote controller")
        nested = proxy.request("GET", path)
        check(nested["remote"] and nested["hosts"] == [], "remote host inventory leaked")
        proxy.request("POST", path, spec, expect=403)
        check(not remote.request("GET", path)["hosts"], "second-hop registration persisted")
        ok("SSH host registered; gateway one-time login and second-hop denial")

        proxy.request("GET", DISPATCH, expect=403)
        proxy.request("POST", DISPATCH + "/preview", {"kind": "image", "hostId": host["id"],
                                                       "imageId": IMAGE_ID}, expect=403)
        proxy.request("POST", DISPATCH + "/confirm", {"id": "unused", "hostId": host["id"]}, expect=403)
        self.sync_image(remote, host["id"])
        request = {"name": "lab-remote", "imageId": IMAGE_ID, "cpus": 1, "memoryMiB": 768,
                   "diskGiB": 3, "network": "nat", "desktop": True}
        job = self.dispatch(host["id"], "create", request=request)
        key = job["instanceId"]
        check(re.fullmatch(r"v-[a-f0-9]{12}", key) and key not in self.ids, "invalid placement identity")
        remote.ids.append(key)
        placed = proxy.current(key)
        check(all(placed[k] == v for k, v in request.items()), "placement specification changed")
        proxy.request("POST", "/api/instances", request, expect=409)
        first = proxy.boot(key)
        check(first != local_boot and remote.current(key)["ready"], "wrong remote SSH guest")
        proxy.desktop(key)
        proxy.drop(key, first, remote)
        fresh = self.request("POST", entry + "/refresh", {})
        check(fresh["online"] and fresh["id"] == host["id"]
              and [v["id"] for v in fresh["instances"]] == [key], "refreshed remote inventory")
        ok("ranked local and SSH peer; remote creation, guest SSH, proxied WebSocket RFB and inventory")
        instance = "/api/instances/" + key
        proxy.request("POST", instance + "/stop", {}, 202)
        proxy.stopped(key)
        remote.stopped(key)
        self.request("POST", DISPATCH + "/preview",
                     {"kind": "migrate", "hostId": host["id"], "instanceId": local_id}, expect=409)
        ok("running source rejected at migration preview")
        self.migrate(proxy, host["id"], source_id, identity)
        ok("unlisted host, duplicate, cross-session and nested dispatch rejected; job history session-scoped")
        proxy.request("POST", instance + "/start", {}, 202)
        second = proxy.boot(key)
        check(first != second, "remote guest did not reboot")
        check(self.request("DELETE", entry, {})["ok"], "host removal")
        until(lambda: not listeners(proxy.port), "SSH gateway closure", 10)
        check(not self.request("GET", path)["hosts"], "host registration still present")
        check(remote.boot(key) == second, "host removal altered remote guest")
        check(self.boot(local_id) == local_boot and before == {v["id"]: v["status"] for v in self.state()["instances"]},
              "remote actions affected local guests")
        ok("remote stop/start; removal closed gateway, both guests retained original running boot IDs")
        remote.request("POST", instance + "/stop", {}, 202)
        remote.stopped(key)
        remote.request("DELETE", instance, {}, 202)
        check(not remote.state()["instances"], "remote guest cleanup")
        remote.ids.clear()
        self.request("POST", f"/api/instances/{local_id}/stop", {}, 202)
        self.stopped(local_id)

    def run(self, remote, ssh_port):
        self.target = http.server.HTTPServer((LOOPBACK, 0), LocalTarget)
        self.target.nonce, self.target.hits = secrets.token_hex(16), 0
        self.thread = threading.Thread(target=self.target.serve_forever, daemon=True)
        self.thread.start()

        a, b = self.create("lab-a"), self.create("lab-b", "isolated")
        first, second = self.boot(a), self.boot(b)
        check(first != second, "guest boot IDs must be unique")
        self.probe(a, True)
        self.probe(b, False)
        ok("two independent guests: default NAT reaches private HTTP; explicit isolation blocks it")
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
        self.cli("ssh", a, f"umask 077; echo {secrets.token_hex(16)} > ~/.lab-marker && sync")
        identity = self.identity(a)
        self.batch("stop", [a, b])
        self.stopped(a)
        self.stopped(b)
        check(not listeners(extra), "forward remained after shutdown")

        self.request("POST", "/api/instances/" + b + "/start-online", {"confirmInstance": a}, 403)
        check(self.current(b)["network"] == "isolated", "wrong confirmation changed networking")
        self.request("POST", "/api/instances/" + b + "/start-online", {"confirmInstance": b}, 202)
        boot = self.boot(b)
        check(self.current(b)["network"] == "nat", "online start failed")
        ok("isolated guest retained its mode until a matching online start confirmation")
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
        self.fleet(remote, ssh_port, b, a, identity)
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


def public_https(args):
    check(os.getenv("MEADOWVM_DISPOSABLE_HTTPS") == "yes" and not args.disposable and
          sys.platform == "linux" and platform.machine() == "x86_64" and os.getpid() == 1 and
          os.geteuid() != 0 and os.getuid() != 0, "requires unprivileged disposable runner")
    check(any(line.split()[1:3] == ["/tmp", "tmpfs"] for line in Path("/proc/mounts").read_text().splitlines()),
          "private tmpfs required")
    check("NoNewPrivs:\t1" in Path("/proc/self/status").read_text(), "no-new-privileges required")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(dir="/tmp", prefix="meadow-https-") as directory:
        lab = Lab(Path(directory), args)
        try:
            lab.start(args.image)
            key = lab.create("lab-https")
            lab.boot(key)
            script = """
import http.client, socket, ssl
host = 'dl-cdn.alpinelinux.org'
try:
    socket.getaddrinfo(host, 443, socket.AF_INET, socket.SOCK_STREAM)
    c = http.client.HTTPSConnection(host, timeout=12, context=ssl.create_default_context())
    c.request('GET', '/alpine/v3.25/releases/cloud/alpine-3.25.1-x86_64-cloudinit-r0.qcow2.sha512')
    r = c.getresponse()
    print(r.read(1024).split()[0].decode('ascii') if r.status == 200 else 'http')
    c.close()
except socket.gaierror:
    print('dns')
except ssl.SSLError:
    print('tls')
except OSError:
    print('socket')
"""
            for _ in range(3):
                result = lab.cli("ssh", key, shlex.join(["python3", "-I", "-S", "-c", script]), timeout=45)
                if result == "4d63904efaf98fa2ac46b15a5ba5260e961e8638c328705ff410aa7246211d4c68c91b736d2a442b562cf3521ea7428b107a08d97b7de60db2610db8fd5bf641":
                    break
                time.sleep(2)
            else:
                stage = result if result in ("dns", "tls", "socket", "http") else "checksum"
                raise Failure("public guest probe: " + stage)
            ok("default NAT guest resolved public DNS and verified Alpine HTTPS certificate and SHA-512 response")
            path = "/api/instances/" + key
            lab.request("POST", path + "/stop", {}, 202)
            lab.stopped(key)
            lab.request("DELETE", path, {}, 202)
            check(not lab.state()["instances"], "public guest cleanup")
            lab.ids.clear()
        finally:
            lab.close()
    ok("public HTTPS test guest and temporary state removed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--disposable", action="store_true")
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--image", type=Path, required=True)
    parser.add_argument("--sshd", type=Path)
    parser.add_argument("--public-https", action="store_true")
    args = parser.parse_args()
    if args.public_https:
        return public_https(args)
    guard(args)
    os.umask(0o077)
    def stop(*_):
        raise Failure("lab interrupted or timed out")
    for sig in [signal.SIGTERM, signal.SIGINT, signal.SIGALRM]:
        signal.signal(sig, stop)
    signal.alarm(33 * 60)
    with tempfile.TemporaryDirectory(dir="/tmp", prefix="meadow-lab-") as directory:
        lab = Lab(Path(directory), args)
        REMOTE_ROOT.mkdir(mode=0o700)
        remote = Lab(REMOTE_ROOT, args, remote=True)
        daemon = None
        try:
            remote.start()
            daemon, ssh_port = start_sshd(lab, remote, args.sshd)
            lab.start(args.image)
            lab.run(remote, ssh_port)
        finally:
            signal.alarm(0)
            lab.close()
            remote.close()
            if daemon and daemon.poll() is None:
                daemon.terminate()
                daemon.wait(timeout=5)
            shutil.rmtree(REMOTE_ROOT)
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
