package connection

import (
	"encoding/json"
	"html"
	"strings"
)

// RetrySeconds is how often the connecting page asks again while the Holocron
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

// ConnectingPage is what the window shows in Holocron mode before (and instead
// of) the Holocron's own page. It checks the Holocron through the shell's probe
// endpoint, goes there as soon as it answers, and otherwise says so and tries
// again every RetrySeconds. It offers a way back to this computer and a way to
// correct the address. It never falls back to a copy of the Holocron's screens.
func ConnectingPage(holocronURL, defaultURL string) string {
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
h1{font-size:20px;margin:0 0 12px}
p{margin:0 0 14px;line-height:1.45}
.addr{font-family:ui-monospace,Consolas,monospace;opacity:.85;word-break:break-all}
.dim{opacity:.7}
button{font:inherit;padding:8px 18px;border-radius:6px;border:1px solid #6b7488;background:transparent;color:inherit;cursor:pointer;margin-right:8px}
button.primary{background:#3b6fd4;border-color:#3b6fd4;color:#fff}
details{margin-top:18px}
input{font:inherit;padding:7px 9px;border-radius:6px;border:1px solid #6b7488;background:transparent;color:inherit;width:100%;box-sizing:border-box;margin:8px 0}
#err{color:#e5736b}
.spin{display:inline-block;width:14px;height:14px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:s .8s linear infinite;vertical-align:-2px;margin-right:8px}
@keyframes s{to{transform:rotate(360deg)}}
</style></head>
<body><main>
<h1 id="title"><span class="spin"></span>Connecting to the server&hellip;</h1>
<p class="addr">{{URL}}</p>
<p id="reason" class="dim"></p>
<p id="hint" class="dim" hidden>Check that the server is on and that this computer can reach it (for example, that Tailscale or your VPN is connected). This page tries again by itself every {{SECS}} seconds.</p>
<p><button id="retry" class="primary" hidden>Try again now</button><button id="local">Use this computer instead</button></p>
<p id="count" class="dim"></p>
<details><summary>Change the server address</summary>
<input id="addr" type="text" spellcheck="false" value="{{URLATTR}}" aria-label="Server address">
<button id="save">Save and connect</button><button id="reset">Use the default</button>
<p id="err"></p></details>
</main>
<script>
var DEFAULT_URL={{DEFAULT}};
var SECS={{SECS}};
var timer=null,left=0,busy=false;
function $(id){return document.getElementById(id)}
function post(path,body){return fetch("__holocron/"+path,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(body||{}),cache:"no-store"}).then(function(r){return r.json()})}
function failed(why){
  $("title").textContent="Can't reach the server";
  $("reason").textContent=why||"It did not answer.";
  $("hint").hidden=false;$("retry").hidden=false;
  left=SECS;tick();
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
  $("title").innerHTML='<span class="spin"></span>Connecting to the server&hellip;';
  post("probe").then(function(r){
    busy=false;
    if(r&&r.ok){location.replace(r.url);return}
    failed(r&&r.error);
  }).catch(function(e){busy=false;failed(String(e))});
}
$("retry").onclick=check;
$("local").onclick=function(){post("local").then(function(){location.replace("/")})};
function saveAddr(v){
  $("err").textContent="";
  post("url",{url:v}).then(function(r){
    if(r&&r.ok){location.replace("/");return}
    $("err").textContent=(r&&r.error)||"That address did not work.";
  }).catch(function(e){$("err").textContent=String(e)});
}
$("save").onclick=function(){saveAddr($("addr").value)};
$("reset").onclick=function(){saveAddr(DEFAULT_URL)};
check();
</script></body></html>`
	r := strings.NewReplacer(
		"{{URLATTR}}", html.EscapeString(holocronURL),
		"{{URL}}", html.EscapeString(holocronURL),
		"{{DEFAULT}}", jsString(defaultURL),
		"{{SECS}}", itoa(RetrySeconds),
	)
	return r.Replace(tpl)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// GuardScript is run in the Holocron's page once it has loaded. The webview
// cannot be told to open links that leave the Holocron elsewhere, and the page
// has no bridge to the app, so this keeps same-origin links in the window and
// hands any other http(s) link or window.open to the default browser through the
// shell's "open" endpoint (appBase is the app's own origin as the webview sees
// it). It does nothing on a page that is not the Holocron's.
func GuardScript(holocronURL, appBase string) string {
	const tpl = `(function(){
var remote={{ORIGIN}};
if(location.origin!==remote||window.__gsdGuard)return;
window.__gsdGuard=true;
var beacon={{BASE}}+"/__holocron/open?u=";
function web(href){try{var u=new URL(href,location.href);return(u.protocol==="http:"||u.protocol==="https:")?u:null}catch(e){return null}}
function out(u){new Image().src=beacon+encodeURIComponent(u.href)}
function handle(e){
  if(e.defaultPrevented)return;
  var a=e.target&&e.target.closest?e.target.closest("a[href]"):null;
  if(!a)return;
  var u=web(a.href);
  if(!u)return;
  if(u.origin!==remote){e.preventDefault();out(u);return}
  if(e.type==="click"&&a.target==="_blank"){e.preventDefault();location.assign(u.href)}
}
document.addEventListener("click",handle,true);
document.addEventListener("auxclick",function(e){if(e.button===1)handle(e)},true);
window.open=function(url){
  var u=url?web(url):null;
  if(u){if(u.origin!==remote)out(u);else location.assign(u.href)}
  return null;
};
})();`
	r := strings.NewReplacer(
		"{{ORIGIN}}", jsString(Origin(holocronURL)),
		"{{BASE}}", jsString(appBase),
	)
	return r.Replace(tpl)
}
