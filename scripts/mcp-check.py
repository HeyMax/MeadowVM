"""Opt-in integration check against our own running disposable ISO test fixture."""
import base64,json,os,pathlib,subprocess,time
home=pathlib.Path(__file__).resolve().parents[1]
os.environ['MEADOWVM_HOME']=str(home/'.local')
exe=str(home/'.build/meadowvm')
guest=next(v for v in json.loads(subprocess.check_output([exe,'status']))['instances'] if v['name']=='meadow-screen')
assert guest['iso'] and guest['imageId']=='iso-81f50cab6bf7737a' and guest['network']=='isolated'
def invoke(proc,method,args=None):
    proc.stdin.write(json.dumps({"jsonrpc":"2.0","id":1,"method":method,"params":args or {}})+"\n")
    proc.stdin.flush()
    return json.loads(proc.stdout.readline())['result']
def call(proc,tool,args=None):
    return invoke(proc,"tools/call",{"name":tool,"arguments":args or {}})
def server(*args):
    proc=subprocess.Popen([exe,"mcp",*args],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
    assert invoke(proc,"initialize")["serverInfo"]["name"]=="meadowvm"
    return proc
with server() as p:
    assert len(invoke(p,"tools/list")["tools"])==1
    listing=call(p,"environment_list")["content"][0]["text"]
    assert "csrf" not in listing and "sshCommand" not in listing and "/Users/" not in listing
    assert call(p,"desktop_frame")["isError"]
    assert call(p,"environment_create")["isError"]
    p.stdin.close()
with server("--desktop","v-000000000000") as p:
    assert call(p,"desktop_key",{"key":"x"})["isError"]
    p.stdin.close()
with server("--desktop",guest["id"]) as p:
    def frame():
        r=call(p,"desktop_frame")["content"][0]
        assert r["mimeType"]=="image/png"
        return base64.b64decode(r["data"])
    before=frame()
    assert not call(p,"desktop_click",{"x":.25,"y":.75})["isError"]
    for k in ["ctrl+l","e","c","h","o","space","m","c","p","ret"]:
        assert not call(p,"desktop_key",{"key":k})["isError"]
        time.sleep(.15)
    time.sleep(.5)
    after=frame()
    assert after!=before
    (home/".local/mcp-frame.png").write_bytes(after)
    p.stdin.close()
print("PASS read-only default, scope checks, guest keyboard, click, PNG capture")
