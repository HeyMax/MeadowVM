#!/usr/bin/env python3
"""Produce a tiny offline interactive ZIP for a MeadowVM guest smoke test.

Run with a new output path. Only a standalone HTML file is included.
It needs no downloads, installer, game engine, account or graphics drivers.
"""
from pathlib import Path
import argparse
from zipfile import ZipFile, ZipInfo, ZIP_STORED

HTML = r"""<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'">
<title>Firefly Meadow | MeadowVM offline test</title>
<style>
*{box-sizing:border-box}
body{margin:0;min-height:100vh;background:#091b28;color:#fff9df;display:grid;place-items:center;font:14px system-ui,sans-serif;overflow:hidden}
main{width:min(96vw,149vh,900px);display:grid;gap:10px}
header,footer{display:flex;align-items:center;justify-content:space-between}
h1{font-size:clamp(16px,3vw,26px);font-weight:680;letter-spacing:-.03em;margin:0}
#score{color:#dfffb1;letter-spacing:1.2px;font:600 16px monospace}
section{position:relative;aspect-ratio:2;isolation:isolate;overflow:hidden;border-radius:16px}
canvas{width:100%;height:100%;display:block;image-rendering:pixelated}
button{position:absolute;transform:translate(-50%,-50%);width:54px;height:54px;border:2px solid #e4ffbd80;background:#c6fd850d;border-radius:100%;cursor:pointer;box-shadow:inset 0 0 15px #d4ff8525;display:grid;place-items:center}
button:focus-visible{outline:2px solid #fff}
button:after{content:"";background:#fffec3;border-radius:50%;box-shadow:0 0 0 5px #fcff7a35,0 0 15px 8px #d0ff62ce;width:12px;height:12px}
button:hover{background:#edff9b30}
footer{font-size:clamp(11px,1.7vw,14px);color:#bdd7df}
small{color:#7bc8ba;font:11px monospace;letter-spacing:1.3px}
</style>
<main>
<header><h1>Firefly Meadow</h1><span id="score" aria-live="polite">0 / 5</span></header>
<section>
<canvas id="field" width="360" height="180"></canvas>
<button id="spark" aria-label="Catch firefly"></button>
</section>
<footer><span id="hint">Catch the light with a click or press Space.</span><small>OFFLINE / MEADOWVM</small></footer>
</main>
<script>
const canvas=document.getElementById("field"), c=canvas.getContext("2d");
const spark=document.getElementById("spark"),score=document.getElementById("score"),hint=document.getElementById("hint");
const rect=(x,y,w,h,color)=>{c.fillStyle=color;c.fillRect(Math.round(x),Math.round(y),w,h)};
let seed=23;const random=()=>((seed=seed*16807%2147483647)/2147483647);
const sky=c.createLinearGradient(0,0,0,144);
sky.addColorStop(0,"#213760");sky.addColorStop(.65,"#517c98");sky.addColorStop(1,"#edc09d");
rect(0,0,360,180,sky);
for(let i=0;i<86;i++)rect(random()*360,random()*80,1,1,"#efe9ce");
for(let y=-16;y<=16;y++){let w=Math.round(Math.sqrt(256-y*y));rect(281-w,37+y,2*w+1,1,"#ffecbd")}
for(let i=0;i<3;i++){
 for(let x=0;x<360;x++){
  const y=92+17*i+Math.sin(x/40+3*i)*12+Math.cos(x/21+4*i)*9;
  rect(x,y,1,180,["#506d8c","#34586a","#1b4850"][i]);
 }
}
function pine(x,y,h,color){
 rect(x-1,y-h,2,h,color);
 for(let j=0;j<4;j++){
  for(let k=0;k<h*.27;k++){
   const w=Math.round((k/h*.45+.024*j)*h);
   rect(x-w,y-h+j*h*.17+k,2*w+1,1,color);
  }
 }
}
for(let i=0;i<24;i++)pine(random()*360,133,10+random()*29,"#183e47");
for(let x=0;x<360;x++){
 const y=149+Math.cos(x/45)*10+Math.sin(x/10)*2;
 rect(x,y,1,55,"#0b3039");rect(x,y,1,1,"#558975");
}
for(let i=0;i<30;i++)pine(random()*360,160,20+random()*54,"#102e3b");
[0,16,35,327,345,359].forEach(x=>pine(x,168,49+random()*65,"#0b2631"));
for(let x=0;x<360;x++){
 const y=163+Math.sin(x/29)*5-random()*5;
 rect(x,y,1,40,"#0a222c");if(random()<.15)rect(x,y-2,2,2,"#f6db90");
}
const bg=c.getImageData(0,0,360,180);
const stars=Array.from({length:42},()=>[random()*340+10,random()*59+93,random()*7]);
let count=0,last=0;
const places=[[50,50],[23,66],[71,39],[34,24],[78,69],[50,50]];
function place(){spark.style.left=places[count][0]+"%";spark.style.top=places[count][1]+"%"}
function hit(){
 count=count===5?0:count+1;
 score.textContent=count+" / 5";place();
 hint.textContent=count===5?"All five caught. Click again to replay.":"Catch the light with a click or press Space.";
}
spark.addEventListener("click",hit);
window.addEventListener("keydown",e=>{if(e.code==="Space"){e.preventDefault();if(!e.repeat)hit()}});
function draw(t){
 if(t-last>65){
  c.putImageData(bg,0,0);
  stars.forEach(([x,y,p])=>{let v=Math.sin(t/650+p);rect(x+Math.cos(t/1500+p)*4,y+v*4,2,1,v>.2?"#f4fc92":"#649e79")});
  last=t;
 }
 requestAnimationFrame(draw)
}
place();draw(100);
</script>
</html>"""

def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('output', type=Path)
    args = cli.parse_args()
    if args.output.suffix.lower() != ".zip":
        cli.error("choose a new .zip file")
    entry = ZipInfo("index.html", date_time=(2026, 1, 1, 0, 0, 0))
    entry.external_attr = 0o100644 << 16
    with ZipFile(args.output, "x", ZIP_STORED) as bundle:
        bundle.writestr(entry, HTML.encode("utf-8"))


if __name__ == "__main__":
    main()
