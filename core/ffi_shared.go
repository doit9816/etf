//go:build windows || (darwin && cgo)

// ffi_shared.go - DLL/DYLIB 模式共用的解析与发现逻辑（Windows 与 macOS(cgo) 两端）
package core

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strings"
)

var selfPeerRe = regexp.MustCompile(`"my_node_info":[\s\S]*?"peer_id":(\d+)`)
var devNameRe = regexp.MustCompile(`"dev_name":"([^"]+)"`)
var vipIntRe = regexp.MustCompile(`"virtual_ipv4":\{(?:"address":\{)?"addr":(\d+)\}?,"network_length":(\d+)`)
var routeRe = regexp.MustCompile(`"routes":\[([^]]*)\]`)

func u32ToIP(n uint64) string {
	return fmt.Sprintf("%d.%d.%d.%d", (n>>24)&0xff, (n>>16)&0xff, (n>>8)&0xff, n&0xff)
}

// vipFromInterface: 从系统网卡读取虚拟 IP（EasyTier 创建的虚拟网卡 IP 为 10.x/24）。
// dev 非空时优先匹配以 dev 开头的网卡名；找不到时退回任意 10.x/24 的非物理常用网卡。
func vipFromInterface(dev string) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	fallback := ""
	for _, ifc := range ifaces {
		if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagPointToPoint) == 0 {
			continue // 只要虚拟隧道类网卡（PointToPoint），跳过以太网/Wi-Fi
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipn.IP.To4()
			if v4 == nil || !strings.HasPrefix(v4.String(), "10.") {
				continue
			}
			if dev != "" && strings.HasPrefix(ifc.Name, dev) {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	return fallback
}

func extractVIP(jsonStr string) string {
	// 0) 优先: {"virtual_ipv4":{"address":{"addr":<u32>},"network_length":24}}（addr 为大端整数）
	if m := vipIntRe.FindStringSubmatch(jsonStr); len(m) > 1 {
		var n uint64
		fmt.Sscanf(m[1], "%d", &n)
		return u32ToIP(n)
	}
	// 1) 用自身 peer_id 在路由表里精确匹配本机虚拟 IP
	selfID := ""
	if m := selfPeerRe.FindStringSubmatch(jsonStr); len(m) > 1 {
		selfID = m[1]
	}
	if m := routeRe.FindStringSubmatch(jsonStr); m != nil {
		var arr []map[string]any
		if json.Unmarshal([]byte("["+m[1]+"]"), &arr) == nil {
			for _, r := range arr {
				if selfID != "" {
					if pid, ok := r["peer_id"].(float64); !ok || fmt.Sprintf("%.0f", pid) != selfID {
						continue
					}
				}
				ipv4, _ := r["ipv4_addr"].(map[string]any)
				if ipv4 == nil {
					continue
				}
				if a, ok := ipv4["addr"].(float64); ok {
					return u32ToIP(uint64(a))
				}
				if sub, ok := ipv4["address"].(map[string]any); ok {
					if a, ok := sub["addr"].(float64); ok {
						return u32ToIP(uint64(a))
					}
				}
			}
		}
	}
	// 2) 兜底：按实例创建的虚拟网卡名查系统接口
	if m := devNameRe.FindStringSubmatch(jsonStr); len(m) > 1 {
		if ip := vipFromInterface(m[1]); ip != "" {
			return ip
		}
	}
	return vipFromInterface("")
}

// InstanceInfos: 导出当前所有实例信息（调试与节点发现用）
func InstanceInfos() map[string]string {
	return collectFfiInfos()
}

// ExtractDevName / ExtractVIPPublic: 供上层诊断用（提取实例网卡名与虚拟 IP）
func ExtractDevName(jsonStr string) string {
	if m := devNameRe.FindStringSubmatch(jsonStr); len(m) > 1 {
		return m[1]
	}
	return ""
}

func ExtractVIPPublic(jsonStr string) string { return extractVIP(jsonStr) }

// peersFromRoutes: 从实例路由表读取同网络内的节点（含虚拟 IP 与主机名），
// 排除自身与无虚拟 IP 的中继节点。仅 DLL/DYLIB 模式可用。
func peersFromRoutes(selfIP string) []PeerInfo {
	parseAddrObj := func(m map[string]any) string {
		addr, ok := m["addr"].(float64)
		if !ok {
			return ""
		}
		return u32ToIP(uint64(addr))
	}

	var out []PeerInfo
	seen := map[string]bool{}
	for _, v := range collectFfiInfos() {
		m := routeRe.FindStringSubmatch(v)
		if m == nil {
			continue
		}
		var arr []map[string]any
		if json.Unmarshal([]byte("["+m[1]+"]"), &arr) != nil {
			continue
		}
		for _, r := range arr {
			ipv4, _ := r["ipv4_addr"].(map[string]any)
			if ipv4 == nil {
				continue // 中继/公共服务器节点，无虚拟 IP
			}
			ip := parseAddrObj(ipv4)
			if sub, ok := ipv4["address"].(map[string]any); ok {
				ip = parseAddrObj(sub)
			}
			if ip == "" || ip == selfIP || seen[ip] {
				continue
			}
			host, _ := r["hostname"].(string)
			seen[ip] = true
			out = append(out, PeerInfo{IP: ip, Host: host})
		}
	}
	return out
}
