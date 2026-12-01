package connection

import (
	"encoding/json"
	"strings"
)

// RetrySeconds is how often the connecting page asks again while the server
// does not answer (the same rhythm as File Shuttle's window).
const RetrySeconds = 15

// jsString renders s as a JavaScript string literal that is safe inside <script>.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	out := string(b)
	out = strings.ReplaceAll(out, "<", `<`)
	out = strings.ReplaceAll(out, " ", ` `)
	out = strings.ReplaceAll(out, " ", ` `)
	return out
}

// scopeEntry is one choice in the scope lists the injected pages show.
type scopeEntry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// scopeList is "This computer" followed by every saved server, the active one
// marked. The names are the user's own text: pages show them with textContent.
func scopeList(info Info) []scopeEntry {
	list := []scopeEntry{{ID: ScopeLocal, Name: LocalName, Active: info.Local()}}
	for _, sv := range info.Servers {
		list = append(list, scopeEntry{ID: sv.ID, Name: sv.Name, Active: sv.ID == info.Scope})
	}
	return list
}

// ConnectingPage is what the window shows while a server is the active scope,
// before (and instead of) the server's own page. It checks the server through
// the shell's probe endpoint, goes there as soon as it answers, and otherwise
// names the server that failed and tries again every RetrySeconds. It offers to
// try again now, to switch to another scope (this computer or another saved
// server) and to correct the address. It never falls back to a copy of the
// server's screens.
func ConnectingPage(info Info) string {
	active, _ := info.Active()
	data, _ := json.Marshal(struct {
		Name   string       `json:"name"`
		URL    string       `json:"url"`
		Secs   int          `json:"secs"`
		Scopes []scopeEntry `json:"scopes"`
	}{active.Name, active.URL, RetrySeconds, scopeList(info)})
	const tpl = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'">
<title>gameshell-deploy</title>
<style>
:root{color-scheme:light dark}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:system-ui,-apple-system,"Segoe UI",sans-serif;background:#16181d;color:#e8eaf0}
@media (prefers-color-scheme:light){body{background:#f4f5f8;color:#1b1d24}}
main{max-width:560px;padding:24px}
h1{font-size:20px;margin:0 0 12px;overflow-wrap:anywhere}
p{margin:0 0 14px;line-height:1.45}
.addr{font-family:ui-monospace,Consolas,monospace;opacity:.85;word-break:break-all}
.dim{opacity:.7}
button{font:inherit;padding:8px 18px;border-radius:6px;border:1px solid #6b7488;background:transparent;color:inherit;cursor:pointer;margin:0 8px 8px 0}
button.primary{background:#3b6fd4;border-color:#3b6fd4;color:#fff}
details{margin-top:18px}
input{font:inherit;padding:7px 9px;border-radius:6px;border:1px solid #6b7488;background:transparent;color:inherit;width:100%;box-sizing:border-box;margin:8px 0}
#err{color:#e5736b}
.spin{display:inline-block;width:14px;height:14px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:s .8s linear infinite;vertical-align:-2px;margin-right:8px}
@keyframes s{to{transform:rotate(360deg)}}
</style></head>
<body><main>
<h1 id="title"></h1>
<p class="addr" id="url"></p>
<p id="reason" class="dim"></p>
<p id="hint" class="dim" hidden></p>
<p><button id="retry" class="primary" hidden>Try again now</button></p>
<p id="count" class="dim"></p>
<p class="dim" id="switchlabel">Show instead:</p>
<p id="scopes"></p>
<details><summary>Change this deploy server's address</summary>
<input id="addr" type="text" spellcheck="false" aria-label="Deploy server address">
<button id="save">Save and connect</button>
<p id="err"></p></details>
</main>
<script>
var D={{DATA}};
var timer=null,left=0,busy=false;
function $(id){return document.getElementById(id)}
function post(path,body){return fetch("__holocron/"+path,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(body||{}),cache:"no-store"}).then(function(r){return r.json()})}
function connecting(){
  var t=$("title");t.textContent="";
  var s=document.createElement("span");s.className="spin";t.appendChild(s);
  t.appendChild(document.createTextNode("Connecting to the deploy server "+D.name+"…"));
}
function failed(why){
  $("title").textContent="Can't reach the deploy server "+D.name;
  $("reason").textContent=why||"It did not answer.";
  $("hint").textContent="Check that the deploy server is on and that this computer can reach it (for example, that Tailscale or your VPN is connected). This page tries again by itself every "+D.secs+" seconds.";
  $("hint").hidden=false;$("retry").hidden=false;
  left=D.secs;tick();
}
function tick(){
  clearTimeout(timer);
  if(busy)return;
  $("count").textContent="Trying again in "+left+" s";
  if(left<=0){check();return}
  left--;timer=setTimeout(tick,1000);
}
function check(){
  if(busy)return;busy=true;clearTimeout(timer);
  $("count").textContent="";
  connecting();
  post("probe").then(function(r){
    busy=false;
    if(r&&r.ok){location.replace(r.url);return}
    failed(r&&r.error);
  }).catch(function(e){busy=false;failed(String(e))});
}
function switchTo(id){
  clearTimeout(timer);
  post("scope",{scope:id}).then(function(r){
    if(r&&r.ok){location.replace("/");return}
    $("reason").textContent=(r&&r.error)||"Could not switch.";
  }).catch(function(e){$("reason").textContent=String(e)});
}
$("url").textContent=D.url;
$("addr").value=D.url;
D.scopes.forEach(function(s){
  if(s.active)return;
  var b=document.createElement("button");b.type="button";b.textContent=s.name;
  b.onclick=function(){switchTo(s.id)};
  $("scopes").appendChild(b);
});
if(!$("scopes").firstChild)$("switchlabel").hidden=true;
$("retry").onclick=check;
$("save").onclick=function(){
  $("err").textContent="";
  post("url",{url:$("addr").value}).then(function(r){
    if(r&&r.ok){location.replace("/");return}
    $("err").textContent=(r&&r.error)||"That address did not work.";
  }).catch(function(e){$("err").textContent=String(e)});
};
check();
</script></body></html>`
	return strings.NewReplacer("{{DATA}}", string(data)).Replace(tpl)
}

