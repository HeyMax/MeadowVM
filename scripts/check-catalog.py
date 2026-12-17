#!/usr/bin/env python3
"""Read-only catalog audit. Never trust or automatically install a new release."""
import argparse
import concurrent.futures
import datetime
import functools
import hashlib
import json
import pathlib
import re
import struct
import sys
import time
import urllib.parse
import urllib.request

FILE = pathlib.Path(__file__).resolve().parents[1] / "internal/images/catalog.json"
ORIGINS = {
    "alpine": ["dl-cdn.alpinelinux.org"],
    "debian": ["cloud.debian.org"],
    "ubuntu": ["cloud-images.ubuntu.com"],
    "fedora": ["dl.fedoraproject.org"],
    "rocky": ["dl.rockylinux.org"],
    "almalinux": ["repo.almalinux.org"],
    "opensuse": ["downloadcontent.opensuse.org", "download.opensuse.org"],
}
HOSTS = {h for group in ORIGINS.values() for h in group}


def require(condition, message):
    if not condition:
        raise ValueError(message)


class HTTPSOnly(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        dst = urllib.parse.urlsplit(newurl)
        # Debian cloud images may redirect to the official Debian mirror in Umeå.
        mirror = (urllib.parse.urlsplit(req.full_url).hostname == "cloud.debian.org"
                  and (dst.hostname or "").endswith(".ftp.acc.umu.se"))
        require(dst.scheme == "https" and (dst.netloc in HOSTS or
                (mirror and dst.netloc == dst.hostname)), "unexpected redirect target")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def fetch(url, image=False):
    headers = {"User-Agent": "MeadowVM-catalog-check/1", "Accept-Encoding": "identity"}
    if image:
        headers["Range"] = "bytes=0-255"
    for attempt in range(3):
        try:
            with urllib.request.build_opener(HTTPSOnly).open(
                    urllib.request.Request(url, headers=headers), timeout=25) as response:
                if image:
                    match = re.fullmatch(r"bytes 0-255/(\d+)", response.headers.get("Content-Range", ""))
                    if response.status == 206 and match:
                        size = int(match[1])
                    else:
                        require(response.status == 200, "invalid byte range")
                        size = int(response.headers["Content-Length"])
                    return size, response.read(256)
                data = response.read(4*1024*1024+1)
                require(len(data) <= 4*1024*1024, "oversized release index")
                return data.decode("utf-8", errors="replace")
        except OSError:
            if attempt == 2:
                raise
            time.sleep(attempt+1)


@functools.lru_cache(maxsize=None)
def text(url):
    return fetch(url)


def source_digest(item):
    name = re.escape(item["url"].rsplit("/", 1)[1])
    data = text(item["checksumURL"])
    alg = "sha512" if "sha512" in item else "sha256"
    digest = item[alg]
    for line in data.splitlines():
        line = line.strip()
        if item["family"] == "alpine" and line == digest:
            return
        if (re.fullmatch(digest+r"\s+\*?"+name, line) or
                re.fullmatch(alg.upper()+r" \("+name+r"\)\s*=\s*"+digest, line)):
            return
    raise ValueError("upstream checksum or file name changed")


def validate(item):
    for key in ("url", "source", "checksumURL"):
        address = urllib.parse.urlsplit(item[key])
        require(address.scheme == "https" and address.netloc in ORIGINS[item["family"]]
                and not address.query and not address.fragment and ".." not in address.path.split("/")
                and "latest" not in address.path.lower(), "untrusted or floating URL")
    require(re.fullmatch(r"[a-z0-9][a-z0-9.-]{1,90}", item["id"]), "bad image ID")
    require(item["arch"] in ("amd64", "arm64"), "unknown architecture")
    require(item["support"] in ("tested","preview","legacy"), "bad support status")
    require(item["deprecated"] == (item["support"] == "legacy"), "legacy flag mismatch")
    datetime.date.fromisoformat(item["published"])
    require(re.fullmatch(r"[a-f0-9]{64}", item["sha256"]), "invalid SHA-256")
    if "sha512" in item:
        require(re.fullmatch(r"[a-f0-9]{128}", item["sha512"]), "invalid SHA-512")
    require(item["size"]>0 and 0<item["virtualBytes"]<=item["minDiskGiB"]*2**30,
            "invalid size or minimum disk")
    require(item["minMemoryMiB"]>=512 and re.fullmatch(r"[a-z][a-z0-9_-]+",item["user"]),
            "invalid minimum RAM or login")


def check(item, args):
    name = item["id"]+"-"+item["arch"]
    validate(item)
    checks = ["pinned"]
    if not args.offline:
        source_digest(item)
        size,header = fetch(item["url"], True)
        require(size == item["size"], f"byte count changed ({size})")
        require(len(header)==256 and header[:4]==b"QFI\xfb" and
                struct.unpack(">I",header[4:8])[0] in (2,3), "invalid QCOW2 header")
        require(not any(header[8:20]) and not any(header[32:36]), "backing image or encryption")
        require(header[7]!=3 or not (header[79]&4), "external data file")
        require(struct.unpack(">Q",header[24:32])[0]==item["virtualBytes"],"virtual capacity changed")
        checks.append("checksum manifest + QCOW2 header")
    if args.cache:
        path = args.cache/(name+".qcow2")
        if path.is_symlink():
            raise ValueError("cache entry is a symlink")
        if path.exists():
            require(path.is_file() and path.stat().st_size==item["size"],"cache entry size mismatch")
            hashes = {algo:hashlib.new(algo) for algo in ("sha256","sha512") if algo in item}
            with path.open("rb") as f:
                for chunk in iter(lambda: f.read(1024*1024),b""):
                    for h in hashes.values():
                        h.update(chunk)
            for algo,h in hashes.items():
                require(h.hexdigest()==item[algo],f"cached file {algo} mismatch")
            checks.append("full cache hash")
        else:
            require(not args.require_cache,"cache file missing")
            checks.append("not cached")
    return ", ".join(checks)


def numbers(value):
    return tuple(int(n) for n in re.findall(r"\d+",value))


def latest(item):
    family,source=item["family"],item["source"]
    arch="aarch64" if item["arch"]=="arm64" else "x86_64"
    filename=item["url"].rsplit("/",1)[1]
    if family in ("debian","ubuntu"):
        key=source.rstrip("/").rsplit("/",1)[1]
        index=source.rstrip("/").rsplit("/",1)[0]+"/"
        pattern=r'release-\d{8}(?:\.\d+)?' if family=="ubuntu" else r"\d{8}-\d+"
    elif family=="fedora":
        index="https://dl.fedoraproject.org/pub/fedora/linux/releases/"
        key=source[len(index):].split("/")[0]
        pattern=r"\d+"
    else:
        index=source
        key=filename
        pattern={
            "alpine":r"alpine-3\.25\.\d+-"+arch+r"-cloudinit-r\d+\.qcow2",
            "opensuse":r"Leap-16\.0-Minimal-VM\."+arch+r"-Cloud-Build[\d.]+\.qcow2",
            "rocky":r"Rocky-9-GenericCloud-Base-[\d.-]+\."+arch+r"\.qcow2",
            "almalinux":r"AlmaLinux-9-GenericCloud-[\d.-]+\."+arch+r"\.qcow2",
        }[family]
    candidates=[]
    if family=="opensuse":
        # MirrorCache serves a separate JSON table even when the HTML index is unavailable.
        try:
            mirror=index.replace("https://download.opensuse.org/", "https://mirrorcache.opensuse.org/")
            rows=json.loads(text(mirror+"?jsontable"))["data"]
            candidates=[r["name"] for r in rows if re.fullmatch(pattern,r["name"],re.I)]
        except (OSError,KeyError,TypeError,ValueError):
            pass
    if not candidates:
        candidates=re.findall(r'href=["\'](?:\./)?('+pattern+r')/?["\']',text(index),re.I)
    require(candidates,"release index has no matching artifacts")
    newest=max(candidates,key=numbers)
    return (index,newest) if numbers(newest)>numbers(key) else None


def main():
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--pins-only",action="store_true",help="check pinned artifacts without querying newer releases")
    cli.add_argument("--offline",action="store_true",help="skip every network request")
    cli.add_argument("--arch",choices=["arm64","amd64"])
    cli.add_argument("--family",choices=sorted(ORIGINS))
    cli.add_argument("--id",help="only audit this immutable catalog ID")
    cli.add_argument("--cache",type=pathlib.Path,help="also verify cached files in this images directory")
    cli.add_argument("--require-cache",action="store_true",help="fail if a selected cache file is absent")
    cli.add_argument("--fail-on-update",action="store_true")
    args=cli.parse_args()
    if args.require_cache and not args.cache:cli.error("--require-cache needs --cache")
    if args.fail_on_update and (args.offline or args.pins_only):cli.error("--fail-on-update needs release discovery")
    items=json.loads(FILE.read_text(encoding="utf-8"))
    if len(set((i["id"],i["arch"]) for i in items))!=len(items):
        cli.error("duplicate catalog pin")
    items=[i for i in items if (not args.arch or i["arch"]==args.arch) and
           (not args.family or i["family"]==args.family) and (not args.id or i["id"]==args.id)]
    if not items:cli.error("no matching image")
    failures=0;updates=set()
    def probe(item):
        result=check(item,args)
        try:
            update=latest(item) if not args.offline and not args.pins_only and not item["deprecated"] else None
        except Exception as exc:
            raise ValueError(f"pinned image OK, release index unavailable: {exc}") from exc
        return result,update
    with concurrent.futures.ThreadPoolExecutor(max_workers=5) as pool:
        jobs={pool.submit(probe,i):i for i in items}
        for job in concurrent.futures.as_completed(jobs):
            item=jobs[job]
            name=item["id"]+"/"+item["arch"]
            try:
                summary,update=job.result()
                print("OK",name,summary,flush=True)
                if update:updates.add(update)
            except Exception as exc:
                failures+=1
                print("FAIL",name,str(exc),file=sys.stderr,flush=True)
    for url,new in sorted(updates):
        print("UPDATE (manual review)",url,new)
    print(f"checked={len(items)} failures={failures} candidates={len(updates)}")
    return 1 if failures else (2 if updates and args.fail_on_update else 0)

if __name__=="__main__":
    sys.exit(main())
