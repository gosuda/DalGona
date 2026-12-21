//go:build gui

package shell

import (
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type dockRequest struct {
	key     state.RequestKey
	link    client.Link
	arrival uint64
}

func (s *Shell) currentRequest() dockRequest {
	if s.parts.Request == nil || s.open.Thread == "" || s.view.KnownRequests() == 0 {
		return dockRequest{}
	}
	for _, d := range s.view.PendingDecisions() {
		if s.view.InBranch(s.open, d.Key.Thread) && state.RequestWait(d.Method) != state.NoWait {
			return dockRequest{key: d.Key, link: d.Link, arrival: d.Arrival}
		}
	}
	return dockRequest{}
}

type workspaceSlots struct {
	header int
	reader int
}

func minimumDockHeight(gtx layout.Context) int {
	if gtx.Metric.PxPerSp > gtx.Metric.PxPerDp {
		return chrome.Dp(gtx, theme.SmallZoomDockHeight)
	}
	return chrome.Dp(gtx, theme.SmallDockHeight)
}

func requestSpace(gtx layout.Context, budget, above, composer int) (height, padding int, first bool) {
	minimum := chrome.Dp(gtx, theme.RequestViewportHeight+theme.RequestFooterHeight)
	if budget < minimum {
		minimum = chrome.Dp(gtx, theme.RequestViewportHeight)
	}
	available := budget - above - composer
	padding = min(available-minimum, chrome.Dp(gtx, theme.Space3)+chrome.Dp(gtx, theme.Space4))
	if padding < 0 {
		return max(min(budget, minimum), budget-composer), 0, true
	}
	return available - padding, padding, false
}

func (f frame) slots(gtx layout.Context) workspaceSlots {
	size := gtx.Constraints.Max
	reader := min(size.Y, chrome.Dp(gtx, theme.IdleDockClearance))
	header := theme.SmallHeaderHeight
	dock := minimumDockHeight(gtx)
	if gtx.Metric.PxPerSp > gtx.Metric.PxPerDp {
		header = theme.SmallZoomHeaderHeight
	}
	if f.env.Deciding {
		room := size.Y - dock - chrome.Dp(gtx, theme.RequestViewportHeight+2*theme.Space3+theme.Space4)
		toolbar := chrome.Dp(gtx, theme.RequestToolbarHeight)
		return workspaceSlots{header: min(size.Y, max(toolbar, min(room, chrome.Dp(gtx, header))))}
	}
	room := max(0, size.Y-reader-dock)
	if size.X <= chrome.Dp(gtx, theme.StatusCompactWidth) {
		room = min(room, chrome.Dp(gtx, header))
	}
	return workspaceSlots{header: room, reader: reader}
}
