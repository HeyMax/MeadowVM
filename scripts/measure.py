"""Local, repeatable footprint check. Run against the isolated preview environment."""
from pathlib import Path
import json,os,sys,subprocess,time,urllib.request,statistics
home=Path(__file__).resolve().parents[1]/'.local/preview3'
assert home.resolve()==home
os.environ['MEADOWVM_HOME']=str(home)
exe=home.parents[1]/'.build/meadowvm'
def cli(*a):return subprocess.check_output([str(exe),*a],text=True,timeout=15).strip()
info=json.loads(cli('status'))
assert not info["instances"]
url,ticket=cli("url").split("/#token=")
def call(path,data=None):
 req=urllib.request.Request(url+"/api/"+path,None if data is None else json.dumps(data).encode(),headers=hdr)
 with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req,timeout=70) as r:return json.load(r)
hdr={"Content-Type":"application/json"}
hdr["Authorization"]="Bearer "+call("session",{"token":ticket})["accessToken"]
hdr["X-MeadowVM-CSRF"]=call("state")["csrf"]
def procs():
 rows=subprocess.check_output(['ps','-Ao','pid=,ppid=,rss=,comm='],text=True).splitlines()
 return [l.split(None,3) for l in rows if l.strip()]
servers=[r for r in procs() if len(r)==4 and r[3]==str(exe)]
if len(servers)!=1:raise RuntimeError("use a unique test binary and no concurrent CLI sessions")
pid=servers[0][0]
def memory():
 rows=procs()
 rss=[int(r[2]) for r in rows if r[0]==pid]
 return round(rss[0]/1024,1),len([r for r in rows if r[1]==pid and "llama-completion" in r[3]])
print("version",info['host']['version'],"binary",exe.stat().st_size,"bytes")
print("idle before MiB, inference children",memory())
for provider in ("local","tiny"):
 if provider=="tiny" and not any(p["id"]=="tiny" and p["available"] for p in call("meadow")["providers"]):continue
 times=[]
 for msg in ("列出我的环境","给我一台 Linux 桌面","帮我搭一台两核 4G 的 Ubuntu 服务器","测试 Windows 游戏需要什么","给我一台 Debian 服务器"):
  start=time.monotonic()
  r=call('meadow/chat',dict(text=msg,provider=provider))
  times.append(round(time.monotonic()-start,3))
  if r.get('plan'):call('meadow/cancel',{"conversation":r['conversation'],"planId":r['plan']['id']})
 print(provider,times,"median",statistics.median(times))
time.sleep(1)
print("idle after MiB, inference children",memory())
assert memory()[1]==0 and not json.loads(cli('status'))['instances']
