"""Exercise real QEMU guests in a private test home, never an installed deployment."""
import sys, os, json, pathlib, subprocess, urllib.request, urllib.error, time, re, secrets
root=pathlib.Path(__file__).resolve().parents[1]
home=root/".local"
binary=root/".build/meadowvm"
os.environ.update(MEADOWVM_HOME=str(home),MEADOWVM_NO_BROWSER="1")
def cli(*args):
    return subprocess.check_output([str(binary),*args],text=True,timeout=60).strip()
def wait(condition,what,timeout=95):
    until=time.monotonic()+timeout
    while time.monotonic()<until:
        result=condition()
        if result:return result
        time.sleep(.6)
    raise AssertionError(what)
def start():
    if (home/"endpoint.json").exists():
        cli("down")
        wait(lambda:not (home/"endpoint.json").exists(),"shutdown")
    cli("up")
def state():return json.loads(cli("status"))
def find(name):
    return next(v for v in state()["instances"] if v["name"]==name)
def ready(name):
    v=find(name)
    if v["status"]=="error":raise RuntimeError(v["error"])
    return v["ready"]
def stopped(name):return find(name)["status"]=="stopped"
def session():
    global base,token,csrf
    base,ticket=cli("url").split("/#token=")
    token=csrf=""
    token=api("/session",{"token":ticket})["accessToken"]
    api("/session",{"token":ticket},expect=401)
    csrf=api("/state")["csrf"]
def api(path,data=None,method=None,expect=200):
    headers={"Content-Type":"application/json","Authorization":"Bearer "+token,"X-MeadowVM-CSRF":csrf}
    req=urllib.request.Request(base+"/api"+path, data=None if data is None else json.dumps(data).encode(),headers=headers,method=method)
    try:
        r=urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req,timeout=10)
    except urllib.error.HTTPError as e:r=e
    v=json.load(r)
    assert r.status==expect,(path,r.status,v.get("error"))
    return v

def test():
    assert home.is_dir() and not home.is_symlink()
    start()
    session()
    name="audit-"+secrets.token_hex(3)
    vm=api("/instances",{"name":name,"network":"isolated","cpus":1,"diskGiB":3,"memoryMiB":768,"imageId":state()["images"][0]["id"]},expect=202)
    path="/instances/"+vm["id"]
    first=time.monotonic()
    wait(lambda:ready(name),"first SSH")
    print("PASS real guest",round(time.monotonic()-first,2),"s",cli("ssh",name,"hostname; uname -m; doas -n id -u; doas -n cloud-init status --long || true"),flush=True)
    print(cli("ssh",name,"doas -n /usr/sbin/sshd -T | grep -iE '^(authenticationmethods|passwordauthentication|permitrootlogin|kbdinteractiveauthentication) '; df -h /"),flush=True)
    api(path,{},"DELETE",409)
    cli("ssh",name,"echo baseline > ~/proof; sync")
    start();session()
    wait(lambda:ready(name),"reconnect")
    assert cli("ssh",name,"cat ~/proof")=="baseline"
    print("PASS control-plane restart, authenticated reconnect, online delete denied",flush=True)
    cli("stop",name);wait(lambda:stopped(name),"ACPI")
    cli("snapshot",name,"baseline")
    wait(lambda:stopped(name) and len(find(name)["snapshots"])==1,"snapshot")
    snap=find(name)["snapshots"][0]["id"]
    vol=api("/volumes",{"name":name+"-disk","sizeGiB":1})
    v="/volumes/"+vol["id"]
    api(v+"/resize",{"sizeGiB":2})
    api(v+"/resize",{"sizeGiB":1},expect=409)
    api(v+"/attach",{"instanceId":vm["id"]})
    api(v,{},"DELETE",409)
    api(path,{},"DELETE",409)
    cli("start",name);wait(lambda:ready(name),"boot with disk")
    assert vol["id"] in cli("ssh",name,"cat /sys/block/vd*/serial")
    assert cli("ssh",name,"cat /sys/block/vdc/size")=="4194304"
    api(v+"/detach",{},expect=409)
    cli("ssh",name,"echo changed > ~/proof; sync")
    assert cli("ssh",name,"cat ~/proof")=="changed"
    print("PASS new disk, grow to 2 GiB, actual serial, protection for shrink/online detach/delete",flush=True)
    cli("restart",name);wait(lambda:ready(name),"restart")
    assert cli("ssh",name,"cat ~/proof")=="changed"
    cli("stop",name);wait(lambda:stopped(name),"ACPI 2")
    api(v+"/detach",{})
    api(v,{},"DELETE")
    cli("restore",name,snap,"--yes");wait(lambda:stopped(name),"restore")
    cli("start",name);wait(lambda:ready(name),"boot restored")
    assert cli("ssh",name,"cat ~/proof")=="baseline"
    print("PASS reboot, snapshot, mutate, restore and verify baseline within guest",flush=True)
    cli("stop",name);wait(lambda:stopped(name),"ACPI 3")
    api(path+"/snapshots/"+snap,{},"DELETE",202);wait(lambda:stopped(name) and not find(name)["snapshots"],"snap delete")
    import socket
    with socket.socket() as probe:
        probe.bind(("127.0.0.1",0));extra=probe.getsockname()[1]
    config={"cpus":2,"memoryMiB":896,"network":"isolated","ports":[{"host":extra,"guest":22}]}
    api(path,dict(config,network="other"),"PATCH",409)
    api(path,dict(config,ports=config["ports"]*2),"PATCH",409)
    api(path,config,"PATCH",202)
    assert find(name)["cpus"]==2
    cli("start",name);wait(lambda:ready(name),"boot after resize")
    assert cli("ssh",name,"nproc")=="2"
    with socket.create_connection(("127.0.0.1",extra),timeout=8) as tunnel:
        assert tunnel.recv(40).startswith(b"SSH-")
    api(path,config,"PATCH",409)
    cli("stop",name);wait(lambda:stopped(name),"shutdown before export")
    api(path+"/backups",{"name":name+"-recovery"},expect=202)
    wait(lambda:stopped(name),"backup export")
    saved=next(x for x in state()["backups"] if x["instanceId"]==vm["id"])
    assert saved["status"]=="ready",saved.get("error")
    backup="/backups/"+saved["id"]
    api(backup+"/restore",{},expect=409)
    print("PASS CPU resize, isolated port forwarding, backup and restore overwrite protection",flush=True)
    cli("rm",name,"--yes")
    start();session()
    api(backup+"/restore",{},expect=202)
    wait(lambda:stopped(name),"cold backup recovery")
    restored=find(name)
    assert restored["standalone"] and restored["network"]=="isolated" and not restored["ports"]
    cli("start",name);wait(lambda:ready(name),"standalone boot")
    assert cli("ssh",name,"cat ~/proof")=="baseline"
    print("PASS delete original + restart management + restore standalone + SSH and content",flush=True)
    cli("stop",name);wait(lambda:stopped(name),"final shutdown")
    cli("rm",name,"--yes")
    api(backup,{},"DELETE",202)
    assert not (home/"vms"/vm["id"]).exists() and not (home/"volumes"/vol["id"]).exists()
    assert any(e["id"]==vm["id"] and e["action"]=="delete" for e in api("/events")["events"])
    print("PASS cleanup and event readback")
if __name__=="__main__":test()
