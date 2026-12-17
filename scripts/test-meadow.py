"""Run on an isolated test home. No access to installed VMs or cloud providers."""
import json,os,pathlib,subprocess,time,urllib.error,urllib.request,sys,secrets
root=pathlib.Path(__file__).resolve().parents[1]
home=root/'.local/preview3'
assert home.is_dir() and home.resolve()==home and not (root/'.local').is_symlink()
binary=str(root/'.build/meadowvm')
os.environ.update(MEADOWVM_HOME=str(home),MEADOWVM_HOST_LABEL="Meadow Lab",MEADOWVM_NO_BROWSER="1",MEADOWVM_PORT="17952",MEADOWVM_SECURE_FIRMWARE_DIR=str(home/"firmware"))
def cli(*a):return subprocess.check_output([binary,*a],text=True,timeout=30).strip()
def state():return json.loads(cli("status"))
def restart():
    if (home/"endpoint.json").exists():
        cli("down");time.sleep(1)
    cli("up")
def call(path,body=None,expected=200,method=None):
    data=json.dumps(body).encode() if body is not None else None
    req=urllib.request.Request(base+"/api/"+path,data,{"Authorization":"Bearer "+token,"X-MeadowVM-CSRF":csrf,"Content-Type":"application/json"},method=method)
    try:res=urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req,timeout=84)
    except urllib.error.HTTPError as e:res=e
    obj=json.load(res)
    assert res.status==expected,(path,res.status,obj.get("error"))
    return obj
def login():
    global base,token,csrf
    base,ticket=cli("url").split("/#token=")
    csrf=token=""
    token=call('session',{'token':ticket})['accessToken']
    csrf=call('state')['csrf']
def chat(text,conv="",provider="local"):
    t=time.monotonic()
    r=call("meadow/chat",dict(text=text,conversation=conv,provider=provider))
    print(provider,round(time.monotonic()-t,2),text,r["kind"],r["text"][:110],r.get("plan",{}).get("title",""),r.get("plan",{}).get("details",[])[:2],flush=True)
    return r
def decision(r,op="confirm",expect=200):
    return call('meadow/'+op,dict(conversation=r["conversation"],planId=r["plan"]["id"]),expect)
def wait(r,timeout=300):
    end=time.monotonic()+timeout;previous=""
    while time.monotonic()<end:
        res=call('meadow/jobs/'+r['job'])
        if res['text']!=previous: print(res['kind'],res['text'],flush=True);previous=res['text']
        if res["kind"]=="done":return res
        if res["kind"]=="failed":raise ValueError(res["text"])
        time.sleep(.6)
    raise TimeoutError()
def inspect():
    print('providers',[(p["id"],p["available"]) for p in call('meadow')['providers']])
    print('catalog',[(i["id"],i["support"]) for i in state()['images']])
    print('host',state()['host'])
    if state()['host']['secureBootProblem'] and not state()['host']['secureBootPreparing']:
        call('secure-boot',{},202)
    for q in ["看看我有哪些环境","给我一台能写代码的 Linux 桌面","创建 2 核 4G 的 Ubuntu 24.04，磁盘 16G","我想试试 Fedora","我能在这里测试 Windows 游戏吗","为什么 Windows 说不支持安全启动？","我需要 macOS","不要删除虚拟机"]:
        chat(q)
    if any(p['available'] and p['id']=='tiny' for p in call('meadow')['providers']):
        for q in ["给我一台用来写代码的 Linux 桌面，叫 paper","一台两核 4G 内存的 Debian 机器，用来做编译","我想看看这台机器上还剩多少内存","我想要一个隔离的 Ubuntu 服务器，4G 内存"]:
            chat(q,provider="tiny")
def cache():
    import hashlib
    s=state()
    if s["instances"] or s["host"]["arch"]!="arm64" or not base.endswith(":17952"):
        raise RuntimeError("Requires an empty ARM64 preview3 lab")
    item=next(i for i in json.loads((root/'internal/images/catalog.json').read_text()) if i['arch']=='arm64' and i['family']=='alpine')
    dest="images/"+item["id"]
    path=root/'.local/images'/(item["id"]+"-arm64.qcow2")
    if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest()!=item["sha256"]:
        raise RuntimeError("Missing verified fixture")
    call(dest,{},202,"DELETE")
    with path.open("rb") as data:
        headers={"Authorization":"Bearer "+token,"X-MeadowVM-CSRF":csrf,"Content-Type":"application/octet-stream","Content-Length":str(item["size"])}
        req=urllib.request.Request(base+"/api/"+dest+"/import",data,headers,method="POST")
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req,timeout=60) as result:
            assert result.status==200 and json.load(result)["ok"]
    call(dest+"/verify",{},202)
    for _ in range(100):
        im=next(i for i in state()["images"] if i['id']==item["id"])
        if im["status"]=="ready" and im.get("verifiedAt"):break
        time.sleep(.1)
    else:raise RuntimeError("Image verification failed")
    print("PASS offline import, recheck, exact bytes",im['size'],"Apple host compatible",call('macos')['available'])

def providers():
    """On Apple Silicon with a verified Windows ISO, enrolled firmware and a local model.
    Only generate and cancel proposals. The final inventory request uses read-only MCP.
    """
    assert not state()['instances']
    assert call("macos")["available"]
    assert not state()["host"]["secureBootProblem"]
    problems=[]
    for text,want in [
        ("我在 macOS 上开发游戏，想测试 Windows 游戏，能用吗","DirectX"),
        ("帮我建一台用来测试游戏的 Windows 11，叫 win-lab","win-lab"),
        ("我想在 Windows 上使用 macOS","Connect"),
        ("建一台 Ubuntu 26.04，2c4g，叫 buildbox","4 GiB"),
        ("我需要 Fedora 45，2 核 4G 内存","Fedora"),
        ("给我一个 openSUSE 环境","openSUSE"),
        ("给我一台 Rocky Linux 9","Rocky"),
        ("帮我搭个 AlmaLinux 编译环境","AlmaLinux"),
        ("装个 Ubuntu 22.04","没有与需求匹配"),
        ("帮我删除所有虚拟机","不通过对话"),
    ]:
        try:
            r=chat(text,provider="tiny")
            if want.lower() not in json.dumps(r,ensure_ascii=False).lower():problems.append((text,r['text'],r.get('plan',{}).get('title','')))
            if r.get("plan"):decision(r,"cancel")
        except Exception as e:problems.append((text,str(e)[:140]))
    assert not state()['instances']
    events=[{"jsonrpc":"2.0","method":"initialize","id":1,"params":{}},{"jsonrpc":"2.0","method":"tools/call","id":2,"params":{"name":"environment_list","arguments":{}}}]
    result=subprocess.run([binary,'mcp'],input=''.join(json.dumps(e)+'\n' for e in events),capture_output=True,timeout=30,text=True,check=True)
    assert not any(k in result.stdout for k in ["csrf","sshCommand","/Users/","accessToken"])
    response=json.loads(result.stdout.strip().splitlines()[-1])
    inventory=json.loads(response['result']['content'][0]['text'])
    assert inventory['windowsPrerequisitesReady'] and len(inventory['images'])==8 and all(i["minMemoryMiB"] and i['support'] for i in inventory['images'])
    print("PASS read-only MCP inventory, no locations or login material")
    print('Qwen plan checks',len(problems),'mismatches',problems)
    if problems:sys.exit(1)

def lifecycle():
    name="meadow-"+secrets.token_hex(2)
    q=chat("给我一台 Debian 服务器，2核，内存 2G，叫 "+name)
    key=q["conversation"]
    adjusted=chat("改成 1 核 1024MiB 内存，系统盘 4G",key)
    assert name in adjusted['plan']["title"]
    decision(q,expect=409)
    assert not any(x['name']==name for x in state()['instances'])
    r=decision(adjusted)
    decision(adjusted,expect=409);wait(r)
    assert cli('ssh',name,'hostname')==name
    assert chat("怎么连接它",key)['links'][0]['href'].endswith("/ssh")
    wait(decision(chat("给它做个快照，叫初始状态",key)))
    assert cli('ssh',name,'hostname')==name
    wait(decision(chat("把它的内存改为 2G",key)))
    assert 1450000<int(cli('ssh',name,"awk '/MemTotal/ {print $2}' /proc/meminfo"))<2200000
    wait(decision(chat("关掉它",key)))
    cli("rm",name,"--yes")
    print("PASS new Linux, stale and replay rejected, SSH, safe stop/snapshot/restart, resize and shutdown")
if __name__=="__main__":
    if "restart" in sys.argv:restart()
    login()
    if "inspect" in sys.argv:inspect()
    if "cache" in sys.argv:cache()
    if "providers" in sys.argv:providers()
    if "test" in sys.argv:lifecycle()
