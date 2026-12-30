package main

import (
	"fmt"
	"net"

	"etf/core"
)

// Only query addresses from the mounted ETF shares list. Ignore late
// results when the selection changes or the user refreshes the list.
func (g *fyneGUI) updateCapacity() {
	g.capacityGeneration++
	gen := g.capacityGeneration
	addr := g.mountedList.Selected
	if addr == "" {
		g.mountCapacity.SetText("暂无挂载")
		return
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) == nil {
		g.mountCapacity.SetText("远端容量未知")
		return
	}
	g.mountCapacity.SetText("正在查询远端容量…")
	go func() {
		defer core.RecoverPanic("updateCapacity")
		space, err := core.RemoteShareCapacity(addr, core.DefaultSecret)
		text := "远端容量未知"
		if err == nil {
			text = fmt.Sprintf("可用 %s / 总计 %s", core.Human(int64(space.Available)), core.Human(int64(space.Total)))
		}
		g.ui(func() {
			if gen == g.capacityGeneration && g.mountedList.Selected == addr {
				g.mountCapacity.SetText(text)
			}
		})
	}()
}
