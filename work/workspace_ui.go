package main

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"candle/lang"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type wsState struct {
	filter   journalFilter
	trade    string
	offset   int
	month    time.Time
	day      string
	notice   string
	revision uint64
	drafts   map[string]journalTrade
}

func defaultWSState() wsState { return wsState{} }

type workspacePage struct{ id, label string }

var workspacePages = []workspacePage{
	{"home", "工作台"}, {"", "图表"}, {"watch", "自选列表"},
	{"journal", "交易日志"}, {"analytics", "交易分析"}, {"calendar", "盈亏日历"}, {"tools", "练习工具"},
}

func validPage(kind string) bool {
	return slices.ContainsFunc(workspacePages, func(p workspacePage) bool { return p.id == kind })
}

func pageName(kind string) string {
	for _, p := range workspacePages {
		if p.id == kind {
			return lang.T(p.label)
		}
	}
	return ""
}

func (a *application) visibleTab() int {
	if a.wsPage != "" {
		if i := slices.IndexFunc(a.tabs, func(t *tab) bool { return t.Kind == a.wsPage }); i >= 0 {
			return i
		}
	}
	return a.set.Tab
}

func (a *application) canCloseTab(i int) bool {
	if i < 0 || i >= len(a.tabs) || a.tabs[i].Kind == "home" {
		return false
	}
	if a.tabs[i].Kind != "" {
		return true
	}
	return slices.ContainsFunc(a.tabs, func(t *tab) bool { return t != a.tabs[i] && t.Kind == "" })
}

func (a *application) ensurePage(kind string) (int, bool) {
	if i := slices.IndexFunc(a.tabs, func(t *tab) bool { return t.Kind == kind }); i >= 0 {
		return i, false
	}
	page := tabSettings{Kind: kind, ID: nextID(0)}
	a.tabs = append(a.tabs, &tab{tabSettings: page})
	a.set.Tabs = append(slices.Clone(a.set.Tabs), page)
	return len(a.tabs) - 1, true
}

func (a *application) openPage(kind string) {
	if a.chartWindow != a.mainWindow() || !validPage(kind) {
		return
	}
	if kind == "" {
		a.showTab(a.set.Tab)
		return
	}
	i, added := a.ensurePage(kind)
	a.showTab(i)
	if added {
		a.save()
	}
}

func (a *application) workspaceChanged(err error) {
	a.ws.notice = ""
	if err != nil {
		a.ws.notice = err.Error()
	}
	a.ws.revision++
	a.publishUI()
}

func (a *application) workspaceNav(sk skin, phone bool) {
	if a.chartWindow != a.mainWindow() {
		return
	}
	enabled := modelValue(a, func() bool {
		return slices.ContainsFunc(a.tabs, func(t *tab) bool { return t.Kind != "" })
	})
	ui.Show(enabled.Get, func() {
		sk.region(func(t *ui.Theme, k palette) {
			c := ui.Current()
			narrow := ui.NewMemo(func() bool { return phone || c.Size().Get().Width < 820 })
			page := modelValue(a, func() string { return a.wsPage })
			ui.DynamicOn(narrow.Get, func(narrow bool) {
				nav := func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(3), s.Align(s.Center), s.Wrap(narrow)).Children(func() {
						for _, p := range workspacePages {
							label := pageName(p.id)
							b := ui.Button(label).Key("workspace-nav-" + p.id).OnClick(func() { a.openPage(p.id) })
							b.Style(s.FontSize(12), s.MinWidth(0), s.Height(27), s.Padding(0, 6), s.Background(func() s.Color {
								if page.Get() == p.id {
									return k.chosen
								}
								return k.bg
							}), s.Hover(s.Background(k.hover)))
						}
					})
				}
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 8), s.Gap(4), s.Background(k.bg)).Children(func() {
					if narrow {
						nav()
						a.workspaceContext(t, k, false)
						return
					}
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(nav)
						a.workspaceContext(t, k, false)
					})
				})
			})
		})
	})
}

func (a *application) workspaceContext(t *ui.Theme, k palette, sidebar bool) {
	type context struct{ mode, name, id string }
	state := modelValue(a, func() context {
		if a.wsPage == "" && (a.replay.active || a.replay.picking) {
			return context{lang.T("REPLAY"), a.activeConfig().Name, a.activeAccountID()}
		}
		if a.wsPage == "" && a.realTrade.On && a.trades() {
			if id, err := a.realIdentity(); err == nil {
				mode := lang.T("LIVE")
				if id.Config.Demo {
					mode = lang.T("SANDBOX")
				}
				return context{mode, id.Config.Name, id.Config.ID}
			}
		}
		return context{lang.T("DEMO"), a.activeConfig().Name, a.activeAccountID()}
	})
	ui.DynamicOn(state.Get, func(info context) {
		label := lang.F("%s · %s", info.mode, info.name)
		b := ui.ButtonBase().Key("workspace-account-context").Label(label).
			Style(s.Padding(6), s.MinWidth(0), s.MaxWidth(260), s.Radius(4), s.Background(k.field), s.BorderWidth(1),
				s.BorderColor(k.line), s.Hover(s.Background(k.hover))).Tooltip(lang.F("%s · %s", label, lang.F("账户 ID：%s", info.id)))
		if sidebar {
			b.Style(s.Width(s.Fill), s.Overflow(s.Clip))
		}
		b.Children(func() {
			if sidebar {
				ui.Column().PassThrough(true).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(info.mode).PassThrough(true).Style(s.FontSize(9), s.FontWeight(700), s.TextColor(k.accent))
					ui.Text(info.name).PassThrough(true).Style(s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true), s.FontSize(11), s.TextColor(k.text))
				})
			} else {
				ui.Text(label).PassThrough(true).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(k.text))
			}
		})
		open := a.popup(&a.acctMenu)
		b.OnClick(func() { a.setPopup(&a.acctMenu, !a.acctMenu) })
		a.popover(b, open, func(panel ui.Element, _ *menuKeys) {
			panel.Style(s.Width(280), s.MaxHeight(380))
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(350)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(6), s.Gap(4)).Children(func() {
					wsText(t, lang.T("本地模拟账户"))
					for _, account := range a.accountList() {
						if account.Archived {
							continue
						}
						ui.Button(account.Config.Name).Key("workspace-select-"+account.ID).Style(s.Width(s.Fill), s.SingleLine(true)).
							OnClick(func() {
								a.setPopup(&a.acctMenu, false)
								err := a.selectDemoAccount(account.ID)
								if err != nil && a.wsPage == "" {
									a.notify(err.Error(), "")
								}
								a.workspaceChanged(err)
							})
					}
				})
			})
		})
	})
}

func workspacePalette(dark bool, k palette) palette {
	if dark {
		k.strip = s.RGBA(11, 11, 16, 1)
		k.bg = s.RGBA(16, 16, 24, 1)
		k.field = s.RGBA(21, 21, 32, 1)
		k.line = s.RGBA(37, 37, 54, 1)
		k.grid = s.RGBA(31, 31, 45, 1)
		k.hover = s.RGBA(34, 31, 51, 1)
		k.chosen = s.RGBA(42, 32, 63, 1)
		k.text = s.RGBA(236, 234, 245, 1)
		k.muted = s.RGBA(159, 157, 179, 1)
		k.accent = s.RGBA(183, 137, 255, 1)
		k.up = s.RGBA(68, 218, 165, 1)
		k.down = s.RGBA(249, 111, 133, 1)
	} else {
		k.strip = s.RGBA(238, 237, 245, 1)
		k.bg = s.RGBA(250, 249, 253, 1)
		k.field = s.RGBA(255, 255, 255, 1)
		k.line = s.RGBA(224, 220, 235, 1)
		k.grid = s.RGBA(232, 228, 240, 1)
		k.hover = s.RGBA(242, 236, 252, 1)
		k.chosen = s.RGBA(234, 222, 252, 1)
		k.text = s.RGBA(36, 31, 52, 1)
		k.muted = s.RGBA(102, 95, 121, 1)
		k.accent = s.RGBA(109, 55, 187, 1)
		k.up = s.RGBA(0, 115, 79, 1)
		k.down = s.RGBA(183, 41, 71, 1)
	}
	return k
}

func (a *application) workspaceShell(sk skin, kind string, phone bool) {
	size := ui.Current().Size()
	sk.region(func(t *ui.Theme, chart palette) {
		k := workspacePalette(t.Dark, chart)
		ui.DynamicOn(func() bool { return phone || size.Get().Width < 850 }, func(compact bool) {
			if compact {
				a.workspaceNav(sk, true)
				a.workspaceBody(t, k, kind)
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(k.bg)).Children(func() {
				a.workspaceSidebar(t, k, kind)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					a.workspaceBody(t, k, kind)
				})
			})
		})
	})
}

func (a *application) workspaceSidebar(t *ui.Theme, k palette, selected string) {
	ui.Column().Key("workspace-sidebar").Style(s.Width(166), s.NoShrink(true), s.Height(s.Fill),
		s.Background(k.strip), s.BorderColor(k.line), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical()),
		s.Padding(10), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Height(35), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(23), s.Height(23), s.Radius(4), s.Background(k.accent), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("O").Style(s.FontSize(13), s.FontWeight(800), s.TextColor(k.strip))
			})
			ui.Text("OpenBar").Style(s.FontSize(14), s.FontWeight(750), s.TextColor(k.text))
		})
		ui.Text(lang.T("工作区导航")).Style(s.FontSize(10), s.FontWeight(700), s.TextColor(k.muted), s.Padding(8, 2, 3, 2))
		glyphs := []string{"◈", "╱", "≡", "▤", "∿", "▦", "⊞"}
		for i, page := range workspacePages {
			label := pageName(page.id)
			active := selected == page.id
			bg, ink := k.strip, k.muted
			if active {
				bg, ink = k.chosen, k.accent
			}
			row := ui.ButtonBase().Key("workspace-nav-"+page.id).Label(label).
				Style(s.Width(s.Fill), s.Height(34), s.Background(bg), s.Radius(4), s.Hover(s.Background(k.hover))).
				OnClick(func() { a.openPage(page.id) })
			row.Children(func() {
				ui.Row().PassThrough(true).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 7), s.Gap(9), s.Align(s.Center)).Children(func() {
					ui.Text(glyphs[i]).PassThrough(true).Style(s.Width(13), s.FontSize(14), s.TextColor(ink))
					ui.Text(label).PassThrough(true).Style(s.SingleLine(true), s.MinWidth(0), s.FontSize(12), s.FontWeight(600), s.TextColor(ink))
				})
			})
		}
		ui.Box().Style(s.Grow(1))
		a.workspaceContext(t, k, true)
	})
}

func (a *application) workspaceBody(t *ui.Theme, k palette, kind string) {
	if kind == "watch" {
		a.watchBarWith(t, k, func() {})
		size := ui.Current().Size()
		a.watchTable(t, k, func() float32 { return size.Get().Width }, false)
		return
	}
	ui.ScrollView().Key("workspace-"+kind).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(k.bg)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Gap(3)).Children(func() {
				wsEyebrow(k, lang.T("交易工作区"))
				ui.Text(pageName(kind)).Style(s.FontSize(26), s.FontWeight(750), s.TextColor(k.text))
			})
			notice := modelValue(a, func() string { return cmp.Or(a.ws.notice, a.journalErr) })
			ui.Show(func() bool { return notice.Get() != "" }, func() {
				ui.Text(notice.Get).Style(s.TextColor(k.down), s.FontSize(13))
			})
			switch kind {
			case "home":
				a.workspaceHome(t, k)
			case "journal":
				a.workspaceJournal(t, k)
			case "analytics":
				a.workspaceAnalytics(t, k)
			case "calendar":
				a.workspaceCalendar(t, k)
			case "tools":
				a.workspaceTools(t, k)
			}
		})
	})
}

func wsHeading(t *ui.Theme, text string) {
	ui.Text(text).Style(s.FontSize(17), s.FontWeight(650), s.TextColor(t.Text))
}

func wsText(t *ui.Theme, text string) {
	ui.Text(text).Style(s.FontSize(13), s.FontFeatures("tnum"), s.TextColor(t.TextMuted))
}

func wsPanel(k palette, build func()) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(10), s.Gap(7),
		s.Background(k.field), s.BorderWidth(1), s.BorderColor(k.line), s.Radius(5)).Children(build)
}

func wsEyebrow(k palette, label string) {
	ui.Text(strings.ToUpper(label)).Style(s.FontSize(10), s.FontWeight(700), s.TextColor(k.muted), s.MaxLines(1))
}

type wsMetric struct {
	label, value, detail string
	ink                  s.Color
}

func wsMetrics(k palette, metrics ...wsMetric) {
	size := ui.Current().Size()
	columns := func() int {
		switch w := size.Get().Width; {
		case w < 570:
			return min(2, len(metrics))
		case w < 990:
			return min(3, len(metrics))
		}
		return len(metrics)
	}
	ui.Box().Style(s.Width(s.Fill), s.Columns(func() s.TrackList { return s.Repeat(columns(), s.Fr(1)) }), s.Gap(6)).Children(func() {
		for _, card := range metrics {
			wsPanel(k, func() {
				wsEyebrow(k, card.label)
				ui.Text(card.value).Style(s.FontSize(22), s.FontWeight(750), s.FontFeatures("tnum"), s.TextColor(card.ink), s.SingleLine(true))
				ui.Text(card.detail).Style(s.FontSize(11), s.TextColor(k.muted), s.SingleLine(true))
			})
		}
	})
}

func wsActions(build func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(build)
}

func wsAccentButton(k palette, label, key string, click func()) {
	b := ui.ButtonBase().Key(key).Label(label).OnClick(click).
		Style(s.Height(33), s.Padding(0, 11), s.Gap(5), s.Align(s.Center), s.Justify(s.Center),
			s.Radius(4), s.Background(k.chosen), s.BorderWidth(1), s.BorderColor(k.accent.Alpha(.55)),
			s.Hover(s.Background(k.hover)))
	b.Children(func() {
		ui.Text(label).PassThrough(true).Style(s.FontSize(12), s.FontWeight(700), s.TextColor(k.accent))
	})
}

func wsInput(k palette, key, name, value string) *ui.Signal[string] {
	signal := ui.NewSignal(value)
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		ui.Text(name).Style(s.FontSize(12), s.TextColor(k.muted))
		ui.TextInput(signal).Key(key).Label(name).Style(s.Width(s.Fill), s.Height(30), s.Background(k.field), s.FontFeatures("tnum"))
	})
	return signal
}

func wsNumber(value *ui.Signal[string]) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(value.Peek()), 64)
	if err != nil || !finite(n) {
		return 0, errors.New(lang.T("请输入有效数字"))
	}
	return n, nil
}

func wsDate(at int64, loc *time.Location) string {
	if at == 0 {
		return lang.T("不可用")
	}
	return time.UnixMilli(at).In(loc).Format("2006-01-02 15:04 MST")
}
