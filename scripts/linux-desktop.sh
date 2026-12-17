#!/bin/sh
# Start a dedicated, unprivileged IceWM session on an Alpine cloud guest.
# No change to the guest's network mode. No host-side root access.
set -eu
umask 077
ctl=${MEADOWVM_BIN:-meadowvm}
mode=start
case "${1:-}" in
    --install) mode=install; shift ;;
    --stop) mode=stop; shift ;;
esac
if [ "$#" -ne 1 ]; then
    echo "Usage: $0 [--install|--stop] VM_NAME" >&2
    exit 2
fi
name=$1
case "$name" in ''|-*|*[!a-z0-9-]*) echo "Invalid VM name" >&2; exit 2 ;; esac
name=$("$ctl" status </dev/null | python3 -c '
import sys,json
vm = next((v for v in json.load(sys.stdin)["instances"] if sys.argv[1] in (v["id"], v["name"])),None)
if not vm or not vm.get("desktop") or vm.get("imageId")!="alpine-3.25.1" or vm.get("iso") or vm["status"]!="running":
    sys.exit("Choose a running Alpine 3.25.1 cloud instance created with --desktop.")
print(vm["id"])
' "$name")
"$ctl" wait "$name" 120 </dev/null
guest() { "$ctl" ssh "$name" "$@"; }

# Only --install may use the network. The guest always sees signed local
# repositories through SSH. Its network mode and APK configuration stay intact.
if [ "$mode" = install ]; then
    python3 -u - "$ctl" "$name" <<'PACKAGES'
import concurrent.futures, os, pathlib, re, subprocess, sys, tempfile

ctl, vm = sys.argv[1:]
packages = ("xorg-server xf86-input-libinput xf86-video-fbdev xauth xinit xterm "
            "icewm eudev xset xsetroot xrandr xprop xkeyboard-config font-dejavu "
            "font-misc-misc dbus dbus-x11 pcmanfm mousepad adwaita-icon-theme")
def ssh(cmd, **kwargs):
    return subprocess.run([ctl, 'ssh', vm, cmd], **kwargs)

def text(cmd):
    return ssh(cmd, check=True, stdout=subprocess.PIPE, stdin=subprocess.DEVNULL,
               text=True).stdout.strip()

arch = text("case $(cat /etc/alpine-release) in 3.25.*) apk --print-arch ;; *) exit 1 ;; esac")
if arch not in ("aarch64","x86_64"):
    sys.exit("Unsupported guest architecture.")
if text("if apk info -e "+packages+" >/dev/null; then echo ready; fi")=="ready":
    print("桌面软件已安装，跳过下载。")
    sys.exit(0)
base = "https://dl-cdn.alpinelinux.org/alpine/v3.25/"
home = pathlib.Path(os.getenv("MEADOWVM_HOME") or pathlib.Path.home()/".meadowvm")
cache = home/"desktop-cache"/"v3.25"
for component in ("main","community"):
    (cache/component/arch).mkdir(mode=0o700, parents=True, exist_ok=True)

# Every filename is validated before it can be used as part of a host path
# or URL. Never follow redirects to another server. apk verifies repository
# signatures and hashes in the guest, even for packages already in the cache.
def download(path):
    dst = cache/path
    if dst.is_symlink():
        raise RuntimeError("Unsafe cache path")
    if dst.is_file() and path.endswith(".apk"):
        return
    with tempfile.TemporaryDirectory() as tmp:
        partial = pathlib.Path(tmp)/"payload"
        subprocess.run(["curl","-q","--fail","--silent","--show-error","--retry","3",
                        "--max-time","240","--proto","=https","--max-filesize","167772160",
                        "--output",str(partial),base+path],check=True)
        # Never publish a partially downloaded package. Support TMPDIR on
        # another filesystem by staging the final rename under the cache.
        import shutil
        with tempfile.NamedTemporaryFile(dir=dst.parent,delete=False) as staged:
            with partial.open("rb") as f:
                shutil.copyfileobj(f,staged)
        os.replace(staged.name,dst)

target = text("doas -n mktemp -d /var/cache/meadowvm.XXXXXXXX")
if not re.fullmatch(r"/var/cache/meadowvm\.[a-zA-Z0-9]{8}",target):
    sys.exit("Unexpected staging path")
def upload(paths):
    env = dict(os.environ,COPYFILE_DISABLE="1")
    with subprocess.Popen(["tar","-C",str(cache),"-cf","-",*paths],stdout=subprocess.PIPE,env=env) as tar:
        result = ssh("doas -n tar -C "+target+" -xf -",stdin=tar.stdout)
        tar.stdout.close()
        if tar.wait() or result.returncode:
            raise RuntimeError("Sending local APK files failed")

try:
    print("获取并验证 Alpine 官方软件索引…")
    indexes = [f"{repo}/{arch}/APKINDEX.tar.gz" for repo in ("main","community")]
    for path in indexes:
        download(path)
    upload(indexes)
    plan = """
set -eu
cd TARGET
printf '%s\\n' TARGET/main TARGET/community >repos
apk add --no-network --repositories-file TARGET/repos --simulate PACKAGES >plan 2>&1 || { cat plan >&2; exit 1; }
# apk pads the counter to the width of the total. Strip through Installing,
# then explicitly include all install-if packages chosen by the solver.
more=$(awk '/ Installing /{sub(/^.* Installing /,"");print $1}' plan)
apk fetch --simulate --url --recursive --no-network --repositories-file TARGET/repos PACKAGES $more
""".replace("TARGET",target).replace("PACKAGES",packages)
    stage = ssh("doas -n /bin/sh -se",input=plan,capture_output=True,text=True)
    if stage.returncode:
        sys.exit("Alpine package resolution failed: " + stage.stderr[-600:])
    paths = []
    for item in sorted(set(stage.stdout.splitlines())):
        m = re.fullmatch(re.escape(target)+r"/((?:main|community)/"+arch+r"/[A-Za-z0-9][A-Za-z0-9._+@~-]*\.apk)",item)
        if not m: sys.exit("Unexpected package path")
        paths.append(m[1])
    if not 0<len(paths)<=400:
        sys.exit("Unexpected package count")
    print(f"准备 {len(paths)} 个安装包，下载源为 dl-cdn.alpinelinux.org…")
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
        for i,_ in enumerate(pool.map(download,paths),1):
            if i%20==0 or i==len(paths):
                print(f"软件包就绪 {i}/{len(paths)}")
    print("通过 SSH 传输依赖，客机离线安装…")
    upload(paths)
    ssh("doas -n apk add --no-network --repositories-file "+target+"/repos "+packages,
        check=True,stdin=subprocess.DEVNULL)
finally:
    ssh("doas -n rm -rf "+target,stdin=subprocess.DEVNULL)
PACKAGES
fi

if [ "$mode" = stop ]; then
    guest 'doas -n rc-service meadowvm-desktop stop' </dev/null
    exit 0
fi

if [ -n "${MEADOWVM_WALLPAPER:-}" ]; then
    wall=$MEADOWVM_WALLPAPER
    [ -f "$wall" ] && [ ! -L "$wall" ] && [ "$(wc -c < "$wall")" -le 4194304 ] || {
        echo "Invalid desktop wallpaper. Use an XPM file no larger than 4 MiB." >&2
        exit 1
    }
    guest 'doas -n /bin/sh -ec "mkdir -p /usr/local/share/meadowvm; cd /usr/local/share/meadowvm; cat >wallpaper.xpm.new; chmod 0644 wallpaper.xpm.new; mv -f wallpaper.xpm.new wallpaper.xpm"' < "$wall"
fi

guest "doas -n /bin/sh -se -- $mode" <<'GUEST'
set -eu
if [ "$1" = install ]; then
    umask 022
    mkdir -p /usr/local/libexec
    cat >/usr/local/libexec/meadowvm-desktop.new <<'DESKTOP'
#!/bin/sh
set -eu
dir=/run/meadowvm-ui
auth=$dir/Xauthority
log=/var/log/meadowvm-ui.log
export DISPLAY=:0 XAUTHORITY="$auth"
user=meadowdesk
if [ "$1" = stop ]; then
    if [ -s "$dir/xorg.pid" ]; then
        start-stop-daemon --stop --pidfile "$dir/xorg.pid" --exec /usr/libexec/Xorg --retry TERM/5/KILL/2
        rm -f "$dir/xorg.pid"
    fi
    exit 0
fi
for tool in xauth xprop icewm xterm dbus-run-session pcmanfm mousepad udevadm; do
    command -v "$tool" >/dev/null || { echo "Missing $tool. Run with --install." >&2; exit 1; }
done
if [ -s "$dir/xorg.pid" ] && xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id'; then
    echo "IceWM is already running."
    exit 0
fi
if [ -e /tmp/.X0-lock ] || [ -S /tmp/.X11-unix/X0 ]; then
    echo 'Display :0 is already in use. No existing display has been changed.' >&2
    exit 1
fi
if ! id "$user" >/dev/null 2>&1; then
    adduser -D -s /sbin/nologin -g 'MeadowVM desktop' "$user"
fi
[ "$(id -u "$user")" != 0 ] && grep -q '^meadowdesk:[^:]*:[0-9]*:[0-9]*:MeadowVM desktop:/home/meadowdesk:/sbin/nologin$' /etc/passwd || { echo 'The desktop account is already in use.' >&2; exit 1; }
case " $(id -Gn "$user") " in *" wheel "*|*" sudo "*) echo 'Refusing a privileged desktop account.' >&2; exit 1;; esac
mkdir -p "$dir"
chmod 0711 "$dir"
mkdir -p "$dir/runtime"
chmod 0700 "$dir/runtime"
chown "$user" "$dir/runtime"
if [ ! -S /run/udev/control ]; then
    /sbin/udevd --daemon
fi
udevadm trigger --subsystem-match=input --action=add
udevadm trigger --subsystem-match=drm --action=add
udevadm settle --timeout=10
umask 077
rm -f "$auth"
touch "$auth"
cookie=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
printf 'add :0 . %s\n' "$cookie" | xauth -f "$auth" source -
unset cookie
chown root:"$user" "$auth"
chmod 0640 "$auth"
cat > "$dir/xorg.conf" <<'XCONF'
Section "Device"
    Identifier "MeadowVM"
    Driver "modesetting"
    Option "AccelMethod" "none"
EndSection
XCONF
start-stop-daemon --start --background --make-pidfile --pidfile "$dir/xorg.pid" \
    --exec /usr/libexec/Xorg -- :0 vt7 -noreset -nolisten tcp -auth "$auth" \
    -config "$dir/xorg.conf" -logfile "$dir/xorg.log"
i=0
until xprop -root >/dev/null 2>&1; do
    i=$((i+1))
    if [ "$i" -gt 12 ]; then tail -30 "$dir/xorg.log" >&2; exit 1; fi
    sleep 1
done
cat > "$dir/session" <<'SESSION'
#!/bin/sh
set -eu
export HOME=/home/meadowdesk USER=meadowdesk LOGNAME=meadowdesk
export DISPLAY=:0 XAUTHORITY=/run/meadowvm-ui/Xauthority
export XDG_RUNTIME_DIR=/run/meadowvm-ui/runtime
export LANG=C.UTF-8
cd "$HOME"
if [ "$#" -eq 0 ]; then exec dbus-run-session -- "$0" run; fi
mkdir -p "$HOME/.icewm" "$HOME/Documents"
if [ ! -e "$HOME/.icewm/preferences" ]; then
cat > "$HOME/.icewm/preferences" <<'END'
WorkspaceNames="1","2","3","4"
TaskBarShowNetStatus=0
TaskBarShowCPUStatus=0
TaskBarShowMailboxStatus=0
TaskBarShowAPMStatus=0
TaskBarShowCollapseButton=0
TimeFormat="%H:%M"
END
echo 'Theme="NanoBlue/default.theme"' > "$HOME/.icewm/theme"
cat > "$HOME/.icewm/menu" <<'END'
prog "Terminal" xterm xterm -fa "DejaVu Sans Mono" -fs 12 -bg "#102335" -fg "#dcecf5" -b 12
prog "Files" system-file-manager pcmanfm
prog "Text Editor" accessories-text-editor mousepad
END
cp "$HOME/.icewm/menu" "$HOME/.icewm/toolbar"
fi
xset s off
xset -dpms 2>/dev/null || :
xsetroot -solid '#1b4353'
wall=/usr/local/share/meadowvm/wallpaper.xpm
if [ -r "$wall" ]; then
    icewmbg -k '#1b4353' -e 0 -a 1 -i "$wall" &
fi
(
sleep 1
exec xterm -T 'MeadowVM  /  Alpine Linux' -fa 'DejaVu Sans Mono' -fs 12 \
    -bg '#102335' -fg '#dcecf5' -cr '#72e2bd' -b 16 -geometry 65x17+60+65 \
    -e /bin/sh -c 'printf "\033[1;36mMeadowVM\033[0m    Alpine Linux %s    %s\n\n" "$(cat /etc/alpine-release)" "$(uname -m)"; printf "Right-click the desktop for Terminal, Files and Text Editor.\n\n"; exec /bin/ash -i'
) &
exec icewm
SESSION
chmod 0755 "$dir/session"
setsid su -s /bin/sh -c "exec $dir/session" "$user" </dev/null >"$log" 2>&1 &
i=0
until xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id'; do
    i=$((i+1))
    if [ "$i" -gt 12 ]; then tail -30 "$log" >&2; exit 1; fi
    sleep 1
done
xrandr --current | head -2
echo "IceWM ready, running as $user."
DESKTOP
    chmod 0755 /usr/local/libexec/meadowvm-desktop.new
    mv -f /usr/local/libexec/meadowvm-desktop.new /usr/local/libexec/meadowvm-desktop
    cat > /etc/init.d/meadowvm-desktop.new <<'SERVICE'
#!/sbin/openrc-run
description="MeadowVM private graphical console"
depend() {
    need localmount
    after bootmisc
}
start() {
    /usr/local/libexec/meadowvm-desktop start
}
stop() {
    /usr/local/libexec/meadowvm-desktop stop
}
SERVICE
    chmod 0755 /etc/init.d/meadowvm-desktop.new
    mv -f /etc/init.d/meadowvm-desktop.new /etc/init.d/meadowvm-desktop
    rc-update add meadowvm-desktop default
fi
if [ ! -x /etc/init.d/meadowvm-desktop ]; then
    echo "Install first with --install." >&2
    exit 1
fi
if rc-service meadowvm-desktop status >/dev/null 2>&1; then
    echo "IceWM is already running."
else
    rc-service meadowvm-desktop start
fi
GUEST
printf 'Open the desktop with: %s desktop %s\n' "$ctl" "$name"
