package connection

import (
	"encoding/json"
	"strings"
)

// GuardScript is run in the active server's page, on every page load and then
// every few seconds (see the desktop shell's re-inject loop), so it is written to
// be run any number of times: the first run installs, later runs only refresh.
//
// The webview cannot be told to open links that leave the server elsewhere, and
// the page has no bridge to the app, so it keeps same-origin links in the window
// and hands any other http(s) link or window.open to the default browser through
// the shell's "open" endpoint (appBase is the app's own origin as the webview
// sees it). It also adds a small floating switcher, top right: a "This computer"
// button (one click back) and a pill that lists this computer and every saved
// server. Ctrl+Shift+L in the page does the same as the button. Choosing
// navigates the window to the shell's "switch" endpoint, which changes the scope
// and sends the window to the app's start page. A navigation is used rather than
// a request because the server's page may forbid requests to other origins (the
// web server's own Content-Security-Policy does).
//
// This is the second way back; the first is native (the menu bar, Ctrl+Shift+L
// handled by the window itself, the window title) and does not depend on this
// script running at all. So this script only has to be tolerant: it survives the
// page replacing <body> or removing the switcher (a MutationObserver, history
// changes of a single-page app and a slow timer all re-check it), works before
// <body> exists, and keeps no state in the page between loads. The script does
// nothing on a page that is not the active server's.
func GuardScript(info Info, appBase string) string {
	active, _ := info.Active()
	data, _ := json.Marshal(scopeList(info))
	const tpl = `(function(){
var remote={{ORIGIN}};
if(location.origin!==remote)return;
var scopes={{SCOPES}};
var current={{CURRENT}};
if(window.__gsdGuard){window.__gsdGuard.update(scopes,current);return}
var base={{BASE}};
var api=base+"/__holocron/";
var beacon=api+"open?u=";
var host=null,sig="",min=false,timer=0,obs=null;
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
function go(id,manage){location.assign(api+"switch?s="+encodeURIComponent(id)+(manage?"&manage=1":""))}
function closePanel(){if(host&&host.__gsdClose)host.__gsdClose()}
document.addEventListener("keydown",function(e){
  if(e.ctrlKey&&e.shiftKey&&!e.altKey&&!e.metaKey&&(e.key==="L"||e.key==="l")){e.preventDefault();go("local");return}
  if(e.key==="Escape")closePanel();
},true);
document.addEventListener("click",function(e){if(host&&e.composedPath().indexOf(host)<0)closePanel()},true);
function build(){
  var parent=document.body||document.documentElement;
  if(!parent)return;
  var h=document.createElement("div");
  h.setAttribute("data-gsd-switch","");
  h.style.cssText="all:initial;position:fixed;top:0;right:12px;z-index:2147483647";
  var root=h.attachShadow({mode:"closed"});
  var css=document.createElement("style");
  css.textContent=":host{all:initial}*{box-sizing:border-box;font:12px/1.3 system-ui,-apple-system,'Segoe UI',sans-serif}"+
    ".bar{display:flex;gap:4px;justify-content:flex-end}"+
    ".pill{display:block;max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:3px 10px;border:1px solid #6b7488;border-top:0;border-radius:0 0 8px 8px;background:#1d2027;color:#e8eaf0;cursor:pointer;opacity:.85}"+
    ".pill[hidden]{display:none}"+
    ".home{background:#3b6fd4;border-color:#3b6fd4;color:#fff;font-weight:600;opacity:1}"+
    ".pill:hover,.pill:focus-visible{opacity:1;outline:1px solid #fff}"+
    ".tab{padding:1px 8px;max-width:none}"+
    ".panel{margin-top:2px;min-width:190px;padding:4px;border:1px solid #6b7488;border-radius:8px;background:#1d2027;color:#e8eaf0;box-shadow:0 6px 18px rgba(0,0,0,.4)}"+
    ".panel[hidden]{display:none}"+
    ".item{display:block;width:100%;text-align:left;padding:6px 10px;border:0;border-radius:5px;background:transparent;color:inherit;cursor:pointer;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}"+
    ".item:hover,.item:focus-visible{background:#2c3140}"+
    ".item[aria-current=true]{background:#3b6fd4;color:#fff;font-weight:600;cursor:default}"+
    ".sep{height:1px;margin:4px 2px;background:#3a4050}"+
    ".dim{opacity:.8}";
  root.appendChild(css);
  var bar=document.createElement("div");bar.className="bar";
  var home=document.createElement("button");home.type="button";home.className="pill home";
  home.textContent=String.fromCharCode(8592)+" This computer";home.title="Go back to running on this computer (Ctrl+Shift+L)";
  home.onclick=function(){go("local")};
  var pill=document.createElement("button");pill.type="button";pill.className="pill";
  pill.setAttribute("aria-haspopup","menu");
  var panel=document.createElement("div");panel.className="panel";panel.hidden=true;panel.setAttribute("role","menu");
  function item(label,onclick,cur){
    var b=document.createElement("button");b.type="button";b.className="item";b.textContent=label;
    b.setAttribute("role","menuitem");if(cur)b.setAttribute("aria-current","true");
    b.onclick=onclick;panel.appendChild(b);return b;
  }
  function sep(){var d=document.createElement("div");d.className="sep";panel.appendChild(d)}
  scopes.forEach(function(s){item((s.active?String.fromCharCode(10003)+" ":"")+s.name,function(){if(!s.active)go(s.id)},s.active)});
  sep();
  item("Manage deploy servers"+String.fromCharCode(8230),function(){go("local",true)});
  item("Minimize",function(){set(true)}).classList.add("dim");
  function set(m){
    min=m;panel.hidden=true;
    home.hidden=m;
    pill.className=m?"pill tab":"pill";
    pill.textContent=m?String.fromCharCode(8645):String.fromCharCode(8645)+" "+current;
    pill.title=m?"Scope switcher: "+current:"Switch between this computer and your deploy servers";
  }
  pill.onclick=function(){if(min){set(false)}else{panel.hidden=!panel.hidden}};
  bar.appendChild(home);bar.appendChild(pill);
  root.appendChild(bar);root.appendChild(panel);
  set(min);
  h.__gsdClose=function(){panel.hidden=true};
  parent.appendChild(h);
  host=h;sig=JSON.stringify(scopes)+current;
}
function ensure(){
  if(host&&host.isConnected&&sig===JSON.stringify(scopes)+current)return;
  if(host&&host.isConnected)host.remove();
  host=null;
  build();
  watch();
}
function watch(){
  try{
    if(!obs)obs=new MutationObserver(later);
    obs.disconnect();
    obs.observe(document.documentElement,{childList:true});
    if(document.body)obs.observe(document.body,{childList:true});
  }catch(e){}
}
function later(){if(!timer)timer=setTimeout(function(){timer=0;try{ensure()}catch(e){}},50)}
["pushState","replaceState"].forEach(function(k){
  var orig=history[k];
  if(typeof orig==="function")history[k]=function(){var r=orig.apply(this,arguments);later();return r};
});
["popstate","hashchange","pageshow","DOMContentLoaded","load","visibilitychange"].forEach(function(n){
  window.addEventListener(n,later,true);document.addEventListener(n,later,true);
});
setInterval(function(){try{ensure()}catch(e){}},3000);
window.__gsdGuard={update:function(s,c){scopes=s;current=c;later()}};
ensure();
})();`
	r := strings.NewReplacer(
		"{{ORIGIN}}", jsString(Origin(active.URL)),
		"{{BASE}}", jsString(appBase),
		"{{SCOPES}}", string(data),
		"{{CURRENT}}", jsString(active.Name),
	)
	return r.Replace(tpl)
}
