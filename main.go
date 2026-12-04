// etf - 加密虚拟网文件传输
// 基于加密虚拟网络的跨网文件传输命令行工具。
//
// 用法:
//
//	etf receive [-p 9321] [-o 保存目录]        # 接收端：监听等待文件
//	etf send -to <虚拟IP:端口> <文件...>       # 发送端：命令行发送
//	etf web   -to <虚拟IP:端口> [-p 9322]      # 浏览器拖拽发送（同样走虚拟网）
//	etf share --name 网络名 --secret 密码      # 把本地目录发布为网络磁盘（WebDAV，远端可直接挂载）
//	etf up    --name 网络名 --secret 密码      # 一键组网
//	etf peers                                  # 列出虚拟网内的在线节点 IP
//	etf probe                                  # 共享节点测速
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"etf/core"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		return
	}
	switch os.Args[1] {
	case "send":
		cmdSend(os.Args[2:])
	case "receive":
		cmdReceive(os.Args[2:])
	case "web":
		cmdWeb(os.Args[2:])
	case "share":
		cmdShare(os.Args[2:])
	case "up":
		cmdUp(os.Args[2:])
	case "peers":
		cmdPeers()
	case "probe":
		cmdProbe(os.Args[2:])
	case "mount":
		cmdMount(os.Args[2:])
	case "umount":
		cmdUnmount(os.Args[2:])
	case "__scanpeers":
		core.RunScanPeersSub(os.Args[2:])
		return
	default:
		usage()
	}
}

func usage() {
	fmt.Print(`etf - 基于加密虚拟网络的文件传输工具（内置自动组网与节点筛选）

  一条命令即可（自动测速筛选共享节点、组网）：

  etf receive --name 网络名 --secret 密码 [-p 9321] [-o 目录]   接收端
  etf send  --name 网络名 --secret 密码 -to <虚拟IP> a.zip     发送端
  etf web   --name 网络名 --secret 密码 -to <虚拟IP>           浏览器拖拽发送
  etf share --name 网络名 --secret 密码 [-d 目录] [-ro]         共享本地目录为网络磁盘（WebDAV）
                                                               远端挂载: Finder ⌘K / net use，用户 etf，密码=网络秘钥
  etf up    --name 网络名 --secret 密码                        仅组网，不传文件
  etf peers                                                    查看虚拟网在线节点
  etf probe                                                    共享节点测速
  etf mount  -to <虚拟IP:端口> [-pass 密码]                     挂载远端共享为本地磁盘
  etf umount [-drive Z]                                        卸载挂载的共享磁盘

  可选参数：
    --nodes host:port,host:port   追加自定义节点（自建共享节点），与内置免费节点一起参与筛选
    --top 3                       选用延迟最低的前 N 个节点（默认 3）
    --vip 10.126.126.9            静态虚拟 IP（不填由 DHCP 分配；同机多实例时用它可以避开 IP 冲突）
  前提：etfnet.dll 与 etf.exe 放在同一目录（进程内组网）；Windows 下需管理员权限运行。
  图形界面版本：etf-gui.exe（拖拽上传，无需命令行）
`)
}

// addNetworkFlags: 为命令注册 --name/--secret/--nodes/--top/--vip 组网参数
func addNetworkFlags(fs *flag.FlagSet) (name, secret, nodes, vip *string, top *int) {
	name = fs.String("name", "", "虚拟网络名（双方一致）")
	secret = fs.String("secret", "", "网络密码（双方一致）")
	nodes = fs.String("nodes", "", "自定义节点，逗号分隔，如 1.2.3.4:11010,vpn.example.com:11010")
	vip = fs.String("vip", "", "静态虚拟 IP（可选，如 10.126.126.9）；不填由 DHCP 自动分配")
	top = fs.Int("top", 3, "自动筛选时选用延迟最低的前 N 个节点")
	return
}

// doEnsure: 有 name+secret 时自动组网，返回本机虚拟 IP
func doEnsure(name, secret, nodes string, top int, vip string) string {
	if name == "" || secret == "" {
		return ""
	}
	v, err := core.EnsureNetwork(name, secret, core.SplitNodeList(nodes), top, vip, nil)
	if err != nil {
		fmt.Println("[network] 自动组网失败:", err)
		os.Exit(1)
	}
	return v
}

/* ---------------- receive ---------------- */

func cmdReceive(args []string) {
	fs := flag.NewFlagSet("receive", flag.ExitOnError)
	port := fs.String("p", "9321", "监听端口")
	outDir := fs.String("o", "./etf-downloads", "保存目录")
	name, secret, nodes, vip, top := addNetworkFlags(fs)
	fs.Parse(args)

	localVIP := doEnsure(*name, *secret, *nodes, *top, *vip)

	abs, _ := filepath.Abs(*outDir)
	os.MkdirAll(abs, 0o755)

	rl, err := core.StartReceiver(*port, abs, func(msg string) { fmt.Println(msg) })
	if err != nil {
		fmt.Println("监听失败:", err)
		os.Exit(1)
	}
	defer rl.Stop()
	fmt.Printf("[receive] 监听 :%s，文件将保存到 %s\n", *port, abs)
	fmt.Printf("[receive] 把本机虚拟 IP 告诉对方（含端口）: %s:%s\n", orDash(localVIP), *port)

	select {} // 常驻
}

/* ---------------- send ---------------- */

func cmdSend(args []string) {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	to := fs.String("to", "", "目标地址，如 10.126.126.1（端口缺省 9321）")
	name, secret, nodes, vip, top := addNetworkFlags(fs)
	fs.Parse(args)
	if *to == "" || fs.NArg() == 0 {
		usage()
		os.Exit(1)
	}
	doEnsure(*name, *secret, *nodes, *top, *vip)
	sendFiles(core.NormalizeTo(*to), fs.Args())
}

func sendFiles(addr string, paths []string) {
	last := SendState{}
	if err := core.SendFiles(addr, paths, func(p core.SendProgress) {
		switch {
		case p.FileSize == -1:
			fmt.Println("跳过(不存在):", p.File)
		case p.FileSize == -2:
			fmt.Println("跳过(暂不支持目录):", p.File)
		case p.DoneFile:
			fmt.Printf("\r  %-40s 100%%  %s ✔\n", p.File, core.Human(p.FileSize))
		default:
			pct := 0
			if p.FileSize > 0 {
				pct = int(p.Done * 100 / p.FileSize)
			}
			if pct != last.pct || p.File != last.name {
				fmt.Printf("\r  %-40s %3d%%  %s/%s", p.File, pct, core.Human(p.Done), core.Human(p.FileSize))
				last.pct, last.name = pct, p.File
			}
		}
	}); err != nil {
		fmt.Println("\n[send] 失败:", err)
		os.Exit(1)
	}
	fmt.Println("[send] 完成 ✔")
}

type SendState struct {
	pct  int
	name string
}

/* ---------------- web（拖拽发送） ---------------- */

func cmdWeb(args []string) {
	fs := flag.NewFlagSet("web", flag.ExitOnError)
	to := fs.String("to", "", "目标地址，如 10.126.126.1（端口缺省 9321）")
	port := fs.String("p", "9322", "本机 Web 端口")
	name, secret, nodes, vip, top := addNetworkFlags(fs)
	fs.Parse(args)
	if *to == "" {
		usage()
		os.Exit(1)
	}
	doEnsure(*name, *secret, *nodes, *top, *vip)
	target := core.NormalizeTo(*to)

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, webPage)
	})
	http.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", 405)
			return
		}
		r.ParseMultipartForm(32 << 20)
		form := r.MultipartForm
		if form == nil || len(form.File["file"]) == 0 {
			http.Error(w, "no file", 400)
			return
		}
		// 落到临时目录（保留原始文件名）再转发给对端
		tmpDir, err := os.MkdirTemp("", "etf-web-*")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer os.RemoveAll(tmpDir)
		var paths []string
		for _, fh := range form.File["file"] {
			tmpPath := filepath.Join(tmpDir, filepath.Base(fh.Filename))
			tmp, err := os.Create(tmpPath)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			src, _ := fh.Open()
			io.Copy(tmp, src)
			src.Close()
			tmp.Close()
			paths = append(paths, tmpPath)
		}
		sendFiles(target, paths)
		fmt.Fprint(w, "OK")
	})

	url := "http://127.0.0.1:" + *port
	fmt.Printf("[web] 拖拽上传页: %s  （文件将转发到 %s）\n", url, target)
	go openBrowser(url)
	if err := http.ListenAndServe(":"+*port, nil); err != nil {
		fmt.Println("Web 启动失败:", err)
	}
}

const webPage = `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"><title>etf 拖拽传输</title>
<style>
body{font-family:system-ui,"Segoe UI",sans-serif;background:#f5f7fa;display:flex;
  align-items:center;justify-content:center;height:100vh;margin:0}
#drop{width:70%;max-width:640px;padding:70px 30px;border:3px dashed #94a3b8;border-radius:16px;
  text-align:center;color:#475569;background:#fff;transition:.2s}
#drop.over{border-color:#2563eb;background:#eff6ff}
#log{width:70%;max-width:640px;margin:16px auto 0;font:13px/1.7 monospace;color:#334155;white-space:pre-wrap}
h1{font-size:20px;margin:0 0 8px}
</style></head><body>
<div><div id="drop"><h1>把文件拖到这里</h1>松手即通过加密通道发送给对端</div>
<div id="log"></div></div>
<script>
const drop=document.getElementById('drop'),log=document.getElementById('log');
function say(t){log.textContent+=t+"\n";log.scrollTop=log.scrollHeight}
['dragenter','dragover'].forEach(e=>drop.addEventListener(e,ev=>{ev.preventDefault();drop.classList.add('over')}));
['dragleave','drop'].forEach(e=>drop.addEventListener(e,ev=>{ev.preventDefault();drop.classList.remove('over')}));
drop.addEventListener('drop',async ev=>{
  ev.preventDefault();
  for(const f of ev.dataTransfer.files){
    say('↑ 发送中: '+f.name+' ('+(f.size/1048576).toFixed(1)+' MB)');
    const fd=new FormData();fd.append('file',f);
    try{const r=await fetch('/upload',{method:'POST',body:fd});
      say(r.ok?'  ✔ 完成: '+f.name:'  ✘ 失败: '+f.name);}
    catch(e){say('  ✘ 出错: '+e)}
  }
});
</script></body></html>`

/* ---------------- up（一键组网） ---------------- */

func cmdUp(args []string) {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	name, secret, nodes, vip, top := addNetworkFlags(fs)
	fs.Parse(args)
	if *name == "" || *secret == "" {
		fmt.Println("需要 --name 和 --secret，例如:")
		fmt.Println("  etf up --name 我的专网 --secret abc123")
		os.Exit(1)
	}
	if _, err := core.EnsureNetwork(*name, *secret, core.SplitNodeList(*nodes), *top, *vip, nil); err != nil {
		fmt.Println("[up] 组网失败:", err)
		os.Exit(1)
	}
	fmt.Println("[up] 组网就绪。可用 etf peers 查看在线节点，之后运行 etf send / receive / web 传文件")
}

/* ---------------- peers ---------------- */

func cmdPeers() {
	out, err := exec.Command("easytier-cli", "peer").Output()
	if runtime.GOOS == "windows" {
		out, err = exec.Command("easytier-cli.exe", "peer").Output()
	}
	if err != nil {
		fmt.Println("查询在线节点失败（确认本端程序已启动组网）:", err)
		os.Exit(1)
	}
	fmt.Println(string(out))
}

/* ---------------- probe（节点测速） ---------------- */

func cmdProbe(args []string) {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	nodes := fs.String("nodes", "", "额外测速的自定义节点，逗号分隔")
	fs.Parse(args)
	candidates := append(core.SplitNodeList(*nodes), core.BuiltinNodes...)
	fmt.Printf("正在测速 %d 个共享节点...\n", len(candidates))
	ranked := core.ProbeNodes(candidates)
	for i, r := range ranked {
		status := "不通"
		if r.Ms >= 0 {
			status = fmt.Sprintf("%.0f ms", r.Ms)
		}
		fmt.Printf("  %2d. %-45s %s\n", i+1, r.Addr, status)
	}
}

/* ---------------- utils ---------------- */

func orDash(s string) string {
	if s == "" {
		return "（未知）"
	}
	return s
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
		cmd.SysProcAttr = core.HideWindowAttr()
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Start()
}
