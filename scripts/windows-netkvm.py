#!/usr/bin/env python3
"""Build a read-only Windows 11 ARM64 NetKVM disc. No guest or host driver is run.

Pinned Fedora stable ISO 0.1.302-1, NETKVM/W11/ARM64. Only fetch the
listed byte ranges; validate each against the audited official files.
See docs/windows.md for origin, publisher, hash verification and scope.
"""
import argparse
import hashlib
import os
import pathlib
import struct
import tempfile
import urllib.request

URL = ("https://fedorapeople.org/groups/virt/virtio-win/direct-downloads/"
       "archive-virtio/virtio-win-0.1.302-1/virtio-win-0.1.302.iso")
TOTAL = 877373440
FILES = [
    ("LICENSE.TXT", 40425472, 1598, "accd84cb35eff899d619ff40e6fea8074305cdf0e7191db71a5d9c3a015e3b02"),
    ("NETKVM.CAT", 488486912, 12496, "c5fa8b6790e9c0dac8fd8848c617292230ecaba29a03cf1ad25bdf243970a722"),
    ("NETKVM.INF", 488501248, 18828, "4b56c2e399c5b1943a1e8bae5b4907ca06ebc76053df5cfdc628bcf68fa371fd"),
    ("NETKVM.SYS", 490287104, 200344, "118e6c7cad6f09b406f2b58dc9592ccbe1e803e751e5577b66ac180dbeacaabb"),
    ("NETKVMP.EXE", 504950784, 266904, "6abd66a785e0edd00ce91c09b207d3e67f5567d32cadd44c7d3363a9b1381a37"),
]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def fetch(offset, size):
    opener = urllib.request.build_opener(NoRedirect)
    result = bytearray()
    while len(result) < size:
        start = offset + len(result)
        n = min(size - len(result), 256 * 1024)
        end = start + n - 1
        request = urllib.request.Request(URL, headers={
            "Range": f"bytes={start}-{end}", "Accept-Encoding": "identity",
        })
        with opener.open(request, timeout=45) as response:
            expected = f"bytes {start}-{end}/{TOTAL}"
            if response.status != 206 or response.headers.get("Content-Range") != expected:
                raise ValueError("Fedora image range mismatch")
            part = response.read(n + 1)
            if len(part) != n:
                raise ValueError("Incomplete driver media")
            result.extend(part)
    return bytes(result)


def both(n, size=4):
    return n.to_bytes(size, "little") + n.to_bytes(size, "big")


def record(sector, size, name, folder=False):
    n = 33 + len(name) + (len(name) % 2 == 0)
    stamp = bytes([126, 8, 27, 23, 50, 52, 0])
    data = (bytes([n, 0]) + both(sector) + both(size) + stamp +
            bytes([2 if folder else 0, 0, 0]) + both(1, 2) + bytes([len(name)]) + name)
    return data.ljust(n, b"\0")


def iso9660(files):
    """Single-directory ISO 9660 Level 1; fixed metadata and no boot catalog."""
    block = 2048
    image = bytearray(21 * block)
    root = record(20, block, b"\0", True)
    directory = root + record(20, block, b"\1", True)
    for name, payload in files:
        directory += record(len(image) // block, len(payload), (name+";1").encode("ascii"))
        image.extend(payload)
        image.extend(bytes(-len(payload) % block))
    image.extend(bytes(16 * block))
    image[20 * block:21 * block] = directory.ljust(block, b"\0")
    pvd = memoryview(image)[16 * block:17 * block]
    pvd[:7] = b"\x01CD001\x01"
    pvd[8:40] = b"MEADOWVM".ljust(32)
    pvd[40:72] = b"NETKVMARM64".ljust(32)
    pvd[80:88] = both(len(image) // block)
    pvd[120:124] = pvd[124:128] = both(1, 2)
    pvd[128:132] = both(block, 2)
    pvd[132:140] = both(10)
    pvd[140:144] = struct.pack("<I", 18)
    pvd[148:152] = struct.pack(">I", 19)
    pvd[156:190] = root
    pvd[190:813] = b" " * 623
    for start in (813, 830, 847, 864):
        pvd[start:start + 17] = b"2026082723505200\0" if start != 847 else b"0000000000000000\0"
    pvd[881] = 1
    image[17 * block:17 * block + 7] = b"\xffCD001\x01"
    for sector, order in ((18, "<"), (19, ">")):
        image[sector * block:sector * block + 10] = struct.pack(order+"BBIHBB", 1, 0, 20, 1, 0, 0)
    return image


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=pathlib.Path)
    parser.add_argument("--source", type=pathlib.Path, help="local Fedora virtio-win-0.1.302.iso")
    args = parser.parse_args()
    dest = args.output.absolute()
    if dest.suffix.lower() != ".iso" or dest.exists():
        parser.error("choose a new .iso file")
    if args.source and (not args.source.is_file() or args.source.stat().st_size != TOTAL):
        parser.error("expected official virtio-win 0.1.302 ISO")
    files = []
    for name, offset, size, expected in FILES:
        if args.source:
            with args.source.open("rb") as f:
                f.seek(offset)
                data = f.read(size)
        else:
            data = fetch(offset, size)
        if len(data) != size or hashlib.sha256(data).hexdigest() != expected:
            raise ValueError(f"hash mismatch for {name}")
        files.append((name, data))
        print(f"{name} verified")
    data = iso9660(files)
    with tempfile.NamedTemporaryFile(dir=dest.parent) as out:
        out.write(data)
        out.flush()
        os.fsync(out.fileno())
        os.link(out.name, dest)
    print(f"{hashlib.sha256(data).hexdigest()}  {dest}")


if __name__ == "__main__":
    main()
