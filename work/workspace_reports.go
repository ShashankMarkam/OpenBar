package main

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"candle/lang"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) workspaceAnalytics(t *ui.Theme, k palette) {
	refresh := a.wsRefreshSignal()
	report := ui.NewMemo(func() *analyticsReport {
		refresh.Get()
		r := a.analytics(a.wsFilter())
		return &r
	})
	a.workspaceFilters(t, k, func() {
		for _, format := range []string{"csv", "xlsx", "pdf"} {
			ui.Button(lang.F("导出 %s", map[string]string{"csv": "CSV", "xlsx": "Excel", "pdf": "PDF"}[format])).
				Disabled(func() bool { return len(report.Get().Trades) == 0 }).Key("workspace-export-" + format).OnClick(func() {
				path, err := a.exportAnalytics(*report.Peek(), format)
				if err != nil {
					a.workspaceChanged(err)
				} else if path != "" {
					a.notify(lang.F("已保存：%s", path), "")
				}
			})
		}
	})
	ui.DynamicOn(report.Get, func(data *analyticsReport) {
		r, f := *data, data.Filter
		acct, _ := a.accountByID(f.AccountID)
		wsEyebrow(k, lang.F("%s · %s · %s", acct.Config.Name, acct.Config.Currency, f.loc().String()))
		a.workspaceReportSummary(k, r)
		a.workspacePerformance(t, k, r)
		if len(r.Trades) == 0 {
			wsText(t, lang.T("没有符合条件的已平仓交易"))
			return
		}
		wsPanel(k, func() {
			wsText(t, lang.T("按平仓时间统计净盈亏；混合模式为练习结果汇总。"))
			wsText(t, lang.F("未平仓 %d · 已平仓序列最大回撤 %s", r.Metrics.OpenTrades, num(r.Metrics.MaxDrawdown)))
			wsText(t, lang.F("平仓数据：%s 至 %s", wsDate(r.Trades[0].ExitTime, f.loc()), wsDate(r.Trades[len(r.Trades)-1].ExitTime, f.loc())))
			wsText(t, lang.F("最佳交易 %s · 最差交易 %s · 最长连胜 %d · 最长连亏 %d", moneyText(r.Metrics.LargestWin),
				moneyText(r.Metrics.LargestLoss), r.Metrics.LongestWinStreak, r.Metrics.LongestLossStreak))
		})
		sections := []struct {
			label string
			rows  []breakdownRow
		}{
			{lang.T("品种"), r.BySymbol}, {lang.T("时段"), r.BySession},
			{lang.T("方向"), r.BySide}, {lang.T("策略形态"), r.BySetup}, {lang.T("标签"), r.ByTag},
		}
		group := ui.NewSignal(0)
		wsActions(func() {
			for i, section := range sections {
				ui.Button(section.label).OnClick(func() { group.Set(i) })
			}
		})
		sortCount := ui.NewSignal(false)
		ui.Button(lang.T("切换按笔数排序")).OnClick(func() { sortCount.Set(!sortCount.Peek()) })
		ui.Dynamic(func() {
			i := group.Get()
			section := sections[i]
			rows := section.rows
			if sortCount.Get() {
				rows = slices.Clone(rows)
				slices.SortStableFunc(rows, func(a, b breakdownRow) int { return cmp.Compare(b.Trades, a.Trades) })
			}
			wsHeading(t, section.label)
			for _, row := range rows {
				name := row.Key
				if i == 1 {
					name = sessionLabel(row.Key)
				}
				label := lang.F("%s · %d 笔 · %s · 胜率 %s", name, row.Trades, moneyText(row.NetPnL), formatPct(row.WinRate))
				if i != 0 {
					wsText(t, label)
					continue
				}
				ui.Button(label).OnClick(func() {
					a.ws.filter = f
					a.ws.filter.Symbol = row.Key
					a.ws.trade, a.ws.offset = "", 0
					a.openPage("journal")
				})
			}
		})
	})
}

func (a *application) workspaceReportSummary(k palette, r analyticsReport) {
	m := r.Metrics
	na := lang.T("不可用")
	winRate, factor, hold, expectancy := na, na, na, na
	if m.Trades > 0 {
		winRate = formatPct(m.WinRate)
		hold = (time.Duration(m.AvgHoldMs) * time.Millisecond).Round(time.Second).String()
		expectancy = moneyText(m.Expectancy)
		if m.ProfitFactorValid {
			factor = num(m.ProfitFactor)
		} else if m.GrossProfit > 0 {
			factor = "∞"
		}
	}
	payoff := na
	if m.Wins > 0 && m.Losses > 0 {
		payoff = num(m.PayoffRatio) + "×"
	}
	wsMetrics(k,
		wsMetric{lang.T("净盈亏"), wsMoney(m.NetPnL, r.Currency), lang.F("手续费 %s", num(m.Fees)), k.move(m.NetPnL)},
		wsMetric{lang.T("胜率"), winRate, lang.F("%d 盈利 · %d 亏损 · %d 持平", m.Wins, m.Losses, m.Breakeven), k.text},
		wsMetric{lang.T("盈利因子"), factor, lang.F("%d 笔已平仓", m.Trades), k.text},
		wsMetric{lang.T("平均盈亏比"), payoff, lang.F("%s / %s", num(m.AvgWin), num(m.AvgLoss)), k.text},
		wsMetric{lang.T("每笔期望"), expectancy, lang.F("平均持有 %s", hold), k.move(m.Expectancy)},
	)
}

func wsMoney(value float64, currency string) string {
	mark := map[string]string{"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CNY": "¥"}[currency]
	if mark == "" {
		return moneyText(value)
	}
	sign := ""
	if value > 0 {
		sign = "+"
	} else if value < 0 {
		sign = "-"
	}
	return lang.Signed(sign + mark + commaFloat(math.Abs(value), 2))
}

func (a *application) workspacePerformance(t *ui.Theme, k palette, report analyticsReport) {
	now := time.Now().In(report.Filter.loc())
	month := now
	if len(report.Trades) > 0 {
		month = time.UnixMilli(report.Trades[len(report.Trades)-1].ExitTime).In(report.Filter.loc())
	}
	calendar := pnlCalendar(report.Trades, report.Filter, month.Year(), month.Month(), report.Filter.loc())
	size := ui.Current().Size()
	ui.Box().Style(s.Width(s.Fill), s.Gap(8), s.Columns(func() s.TrackList {
		if size.Get().Width < 1100 {
			return s.Repeat(1, s.Fr(1))
		}
		return s.Repeat(2, s.Fr(1))
	})).Children(func() {
		wsPanel(k, func() {
			wsEyebrow(k, lang.T("累计已实现盈亏"))
			if len(report.Trades) == 0 {
				wsText(t, lang.T("没有符合条件的已平仓交易"))
				return
			}
			wsEquity(t, k, report)
			wsEyebrow(k, lang.T("每日净盈亏"))
			wsDailyBars(k, report.Trades, report.Filter.loc())
		})
		wsPanel(k, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				wsEyebrow(k, pageName("calendar")+" · "+month.Format("2006-01"))
				ui.Box().Style(s.Grow(1))
				ui.Button(pageName("calendar")).OnClick(func() {
					a.ws.filter, a.ws.month, a.ws.day = report.Filter, time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, month.Location()), ""
					a.openPage("calendar")
				})
			})
			wsCalendarGrid(k, calendar, 1, now.Format(time.DateOnly), "", true, func(day calendarDay) {
				a.ws.filter = report.Filter
				a.ws.month = time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, month.Location())
				a.ws.day, a.ws.offset = day.Date, 0
				a.openPage("calendar")
			})
		})
	})
}

func wsEquity(t *ui.Theme, k palette, r analyticsReport) {
	lo, hi := 0., 0.
	base := r.Equity[0].Equity
	for _, point := range r.Equity {
		v := point.Equity - base
		lo, hi = min(lo, v), max(hi, v)
	}
	wsText(t, lang.F("范围：%s 至 %s", moneyText(lo), moneyText(hi)))
	ui.Box().Key("workspace-equity-curve").Style(s.Width(s.Fill), s.Height(170), s.Background(k.bg)).
		Draw(func(p *ui.Painter, rect ui.Rect) {
			wsChartGrid(p, rect, k)
			delta := hi - lo
			if delta == 0 {
				delta = 1
			}
			x := func(i int) float32 { return rect.X + 8 + (rect.W-16)*float32(i)/float32(len(r.Equity)-1) }
			y := func(v float64) float32 { return rect.Y + rect.H - 8 - (rect.H-16)*float32((v-lo)/delta) }
			p.Line(x(0), y(0), x(len(r.Equity)-1), y(0), 1, k.line)
			var curve ui.Path
			curve.MoveTo(x(0), y(0))
			for i := 1; i < len(r.Equity); i++ {
				curve.LineTo(x(i), y(r.Equity[i].Equity-base))
			}
			p.StrokePath(&curve, 1.5, k.accent)
		})
}

func (a *application) workspaceCalendar(t *ui.Theme, k palette) {
	a.workspaceFilters(t, k)
	monthPicker := ui.NewSignal(false)
	monday := ui.NewSignal(true)
	reviewDay := ui.NewSignal("")
	rerender := a.wsRefreshSignal()
	ui.Dynamic(func() {
		rerender.Get()
		f := a.wsFilter()
		loc := f.loc()
		now := time.Now().In(loc)
		month := a.ws.month
		if month.IsZero() {
			month = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		}
		trades := a.journalFiltered(f)
		cd := pnlCalendar(trades, f, month.Year(), month.Month(), loc)
		acct, _ := a.accountByID(f.AccountID)
		wsPanel(k, func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(12), s.Align(s.End)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(3)).Children(func() {
					wsEyebrow(k, lang.F("%s · %s", acct.Config.Name, wsMode(cmp.Or(f.Mode, lang.T("全部模式")))))
					ui.Text(wsMonthTitle(month)).Style(s.FontSize(39), s.FontWeight(800), s.TextColor(k.text))
				})
				ui.Column().Style(s.Gap(3), s.Align(s.End)).Children(func() {
					wsEyebrow(k, lang.T("月度净盈亏"))
					ui.Text(wsMoney(cd.Total, acct.Config.Currency)).Style(s.FontSize(33), s.FontWeight(800),
						s.FontFeatures("tnum"), s.TextColor(k.move(cd.Total)), s.SingleLine(true))
				})
			})
		})
		a.workspaceMonthMetrics(k, f, month, cd)
		wsActions(func() {
			for _, step := range []struct {
				by    int
				label string
			}{{-1, lang.T("上个月")}, {1, lang.T("下个月")}} {
				ui.Button(step.label).OnClick(func() {
					a.ws.month = month.AddDate(0, step.by, 0)
					a.ws.day, a.ws.offset = "", 0
					a.workspaceChanged(nil)
				})
			}
			ui.Button(month.Format("2006-01")).Key("workspace-month").OnClick(func() { monthPicker.Set(!monthPicker.Peek()) })
			ui.Button(lang.T("本月")).OnClick(func() {
				a.ws.month = time.Time{}
				a.ws.day, a.ws.offset = "", 0
				a.workspaceChanged(nil)
			})
			ui.Checkbox(monday, lang.T("周一开始"))
		})
		ui.Show(monthPicker.Get, func() {
			value := wsInput(k, "workspace-month-input", lang.T("月份（YYYY-MM）"), month.Format("2006-01"))
			ui.Button(lang.T("转到")).OnClick(func() {
				next, err := time.ParseInLocation("2006-01", value.Peek(), loc)
				if err == nil {
					a.ws.month, a.ws.day, a.ws.offset = next, "", 0
					monthPicker.Set(false)
				}
				a.workspaceChanged(err)
			})
		})
		wsEyebrow(k, lang.F("%d 笔已平仓 · %s", cd.Trades, loc.String()))
		start := 0
		if monday.Get() {
			start = 1
		}
		wsPanel(k, func() {
			wsCalendarGrid(k, cd, start, now.Format(time.DateOnly), a.ws.day, false, func(day calendarDay) {
				a.ws.day, a.ws.offset = day.Date, 0
				reviewDay.Set("")
				a.workspaceChanged(nil)
			})
		})
		if a.ws.day == "" {
			return
		}
		day := cd.Days[a.ws.day]
		wsHeading(t, a.ws.day)
		wsText(t, lang.F("已实现 %s · 盈利 %d · 亏损 %d · 手续费 %s", moneyText(day.NetPnL), day.Wins, day.Losses, num(day.Fees)))
		wsActions(func() {
			ui.Button(lang.T("清除日期选择")).OnClick(func() { a.ws.day = ""; a.workspaceChanged(nil) })
			ui.Button(lang.T("当日复盘")).OnClick(func() { reviewDay.Set(a.ws.day) })
		})
		ui.Show(func() bool { return reviewDay.Get() == a.ws.day }, func() {
			a.workspaceReviewForm(t, k, f, day.Date, day.Date)
		})
		daily := slices.DeleteFunc(slices.Clone(trades), func(tr journalTrade) bool {
			return tr.Status != "closed" || wsDateField(tr.ExitTime, loc) != a.ws.day
		})
		a.workspaceTradeList(t, k, daily, loc, func(tr journalTrade) {
			a.ws.trade, a.ws.offset = tr.ID, 0
			a.openPage("journal")
		})
	})
}

func wsChartGrid(p *ui.Painter, rect ui.Rect, k palette) {
	for i := 1; i < 5; i++ {
		y := rect.Y + rect.H*float32(i)/5
		p.Line(rect.X, y, rect.X+rect.W, y, 1, k.grid)
	}
	for i := 1; i < 10; i++ {
		x := rect.X + rect.W*float32(i)/10
		p.Line(x, rect.Y, x, rect.Y+rect.H, 1, k.grid)
	}
}

func wsDailyBars(k palette, trades []journalTrade, loc *time.Location) {
	var start = time.UnixMilli(trades[len(trades)-1].ExitTime).In(loc)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -29)
	var values [30]float64
	buckets := make(map[string]int, len(values))
	for i := range values {
		buckets[start.AddDate(0, 0, i).Format(time.DateOnly)] = i
	}
	for _, trade := range trades {
		if i, ok := buckets[wsDateField(trade.ExitTime, loc)]; ok {
			values[i] += trade.NetPnL
		}
	}
	peak := 0.
	for _, net := range values {
		peak = max(peak, math.Abs(net))
	}
	ui.Box().Key("workspace-daily-bars").Style(s.Width(s.Fill), s.Height(72), s.Background(k.bg)).
		Label(lang.T("最近 30 天每日净盈亏")).Draw(func(p *ui.Painter, r ui.Rect) {
		wsChartGrid(p, r, k)
		y := r.Y + r.H/2
		p.Line(r.X, y, r.X+r.W, y, 1, k.line)
		if peak == 0 {
			return
		}
		step := r.W / float32(len(values))
		for i, value := range values {
			h := float32(value/peak) * (r.H/2 - 5)
			x := r.X + float32(i)*step + 1
			p.Fill(ui.Rect{X: x, Y: min(y, y-h), W: max(0, step-2), H: float32(math.Abs(float64(h)))}, k.move(value), 1)
		}
	})
}

func wsMonthTitle(month time.Time) string {
	names := []string{lang.T("一月"), lang.T("二月"), lang.T("三月"), lang.T("四月"), lang.T("五月"), lang.T("六月"),
		lang.T("七月"), lang.T("八月"), lang.T("九月"), lang.T("十月"), lang.T("十一月"), lang.T("十二月")}
	return lang.F("%s %d", names[month.Month()-1], month.Year())
}

func (a *application) workspaceMonthMetrics(k palette, filter journalFilter, month time.Time, cd calendarData) {
	first := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, filter.loc())
	from, to := first.UnixMilli(), first.AddDate(0, 1, 0).UnixMilli()-1
	filter.From = max(from, filter.From)
	filter.To = min(to, cmp.Or(filter.To, to))
	report := a.analytics(filter)
	na := lang.T("不可用")
	hold, best, bestDate := na, na, "—"
	bestDay := calendarDay{}
	for _, day := range cd.Days {
		if day.InMonth && day.Trades > 0 && (bestDay.Date == "" || day.NetPnL > bestDay.NetPnL || day.NetPnL == bestDay.NetPnL && day.Date < bestDay.Date) {
			bestDay = day
		}
	}
	if bestDay.Date != "" {
		best, bestDate = wsMoney(bestDay.NetPnL, report.Currency), bestDay.Date
	}
	if report.Metrics.Trades > 0 {
		hold = (time.Duration(report.Metrics.AvgHoldMs) * time.Millisecond).Round(time.Minute).String()
	}
	wsMetrics(k,
		wsMetric{lang.T("交易数"), strconv.Itoa(cd.Trades), report.Currency, k.text},
		wsMetric{lang.T("平均持有时间"), hold, filter.loc().String(), k.text},
		wsMetric{lang.T("盈利因子"), profitFactorText(report.Metrics), lang.T("月度"), k.text},
		wsMetric{lang.T("最佳交易日"), best, bestDate, k.move(bestDay.NetPnL)},
	)
}

func wsCalendarGrid(k palette, cd calendarData, start int, today, selected string, mini bool, pick func(calendarDay)) {
	days := []string{lang.T("日|日历"), lang.T("一|日历"), lang.T("二|日历"), lang.T("三|日历"), lang.T("四|日历"), lang.T("五|日历"), lang.T("六|日历")}
	size := ui.Current().Size()
	ui.DynamicOn(func() bool { return size.Get().Width < 620 }, func(narrow bool) {
		weekly := !narrow
		row := func(build func()) { ui.Row().Style(s.Width(s.Fill), s.Gap(3)).Children(build) }
		row(func() {
			for i := range 7 {
				wsCalendarHeader(k, days[(i+start)%7], 1)
			}
			if weekly {
				wsCalendarHeader(k, lang.T("周盈亏"), 1.3)
			}
		})
		first := time.Date(cd.Year, cd.Month, 1, 0, 0, 0, 0, cd.Loc)
		first = first.AddDate(0, 0, -((int(first.Weekday()) - start + 7) % 7))
		height := float32(57)
		if mini {
			height = 45
		}
		for week := range 6 {
			begin := first.AddDate(0, 0, 7*week)
			if begin.Month() != cd.Month && begin.After(time.Date(cd.Year, cd.Month, 1, 0, 0, 0, 0, cd.Loc)) {
				break
			}
			var net float64
			n := 0
			row(func() {
				for i := range 7 {
					date := begin.AddDate(0, 0, i)
					key := date.Format(time.DateOnly)
					day := cd.Days[key]
					day.Date, day.Day, day.InMonth = key, date.Day(), date.Month() == cd.Month
					net, n = net+day.NetPnL, n+day.Trades
					wsCalendarCell(k, day, height, mini || narrow, key == today, key == selected, pick)
				}
				if weekly {
					ui.Column().Style(s.Width(0), s.MinWidth(0), s.Grow(1.3), s.Height(height), s.Padding(5), s.Gap(3),
						s.Background(k.bg), s.BorderWidth(1), s.BorderColor(k.line), s.Radius(3)).Children(func() {
						wsEyebrow(k, lang.F("第 %d 周", week+1))
						value := moneyText(net)
						if mini {
							value = wsCompactPnL(net)
						}
						ui.Text(value).Style(s.FontSize(12), s.FontWeight(750), s.TextColor(k.move(net)), s.SingleLine(true))
						if !mini {
							ui.Text(lang.F("%d 笔|交易日志", n)).Style(s.FontSize(10), s.TextColor(k.muted), s.SingleLine(true))
						}
					})
				}
			})
			if !weekly {
				ui.Text(lang.F("周合计 %s · %d 笔", moneyText(net), n)).Style(s.FontSize(10), s.TextColor(k.muted))
			}
		}
	})
}

func wsCalendarHeader(k palette, label string, grow float32) {
	ui.Text(strings.ToUpper(label)).Style(s.Grow(grow), s.Width(0), s.MinWidth(0), s.Padding(3, 4), s.TextColor(k.muted), s.SingleLine(true), s.FontWeight(700), s.FontSize(9))
}

func wsCalendarCell(k palette, day calendarDay, height float32, compact, today, selected bool, pick func(calendarDay)) {
	bg, border, ink := k.bg, k.line, k.muted
	if day.InMonth {
		ink = k.text
	}
	if day.Trades > 0 {
		col := k.move(day.NetPnL)
		bg, border = col.Alpha(0.12), col.Alpha(0.32)
	}
	if today || selected {
		border = k.accent
	}
	if selected {
		bg = k.chosen
	}
	button := ui.ButtonBase().Key("workspace-day-"+day.Date).
		Label(lang.F("%s · %d 笔 · %s", day.Date, day.Trades, moneyText(day.NetPnL))).
		Style(s.Width(0), s.MinWidth(0), s.Grow(1), s.Height(height), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border), s.Radius(3), s.Hover(s.Background(k.hover))).
		OnClick(func() { pick(day) })
	button.Children(func() {
		ui.Column().PassThrough(true).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
			ui.Text(strconv.Itoa(day.Day)).PassThrough(true).Style(s.FontSize(10), s.FontWeight(700), s.TextColor(ink))
			if day.Trades == 0 {
				return
			}
			ui.Box().PassThrough(true).Style(s.Grow(1))
			value, count := moneyText(day.NetPnL), lang.F("%d 笔|交易日志", day.Trades)
			if day.Trades == 1 {
				count = lang.T("1 笔|交易日志")
			}
			if compact {
				value, count = wsCompactPnL(day.NetPnL), strconv.Itoa(day.Trades)
			}
			ui.Text(value).PassThrough(true).Style(s.FontSize(11), s.FontWeight(750), s.FontFeatures("tnum"), s.SingleLine(true), s.TextColor(k.move(day.NetPnL)))
			if height >= 52 {
				ui.Text(count).PassThrough(true).Style(s.FontSize(9), s.FontFeatures("tnum"), s.SingleLine(true), s.TextColor(k.muted))
			}
		})
	})
}

func wsCompactPnL(v float64) string {
	m := math.Abs(v)
	switch {
	case m >= 1e6:
		return lang.Signed(fmt.Sprintf("%+.1fM", v/1e6))
	case m >= 1000:
		return lang.Signed(fmt.Sprintf("%+.1fK", v/1000))
	case m >= 10:
		return lang.Signed(fmt.Sprintf("%+.0f", v))
	default:
		return moneyText(v)
	}
}

func (a *application) workspaceReviewForm(t *ui.Theme, k palette, f journalFilter, first, last string) {
	from := wsInput(k, "workspace-review-from", lang.T("开始日期"), first)
	to := wsInput(k, "workspace-review-to", lang.T("结束日期"), last)
	comment := wsInput(k, "workspace-review-text", lang.T("复盘笔记"), "")
	result := ui.NewSignal("")
	ui.Text(result.Get).Style(s.FontSize(13))
	ui.PrimaryButton(lang.T("保存复盘")).OnClick(func() {
		start, end, err := wsDateRange(from.Peek(), to.Peek(), f.loc())
		if err != nil {
			result.Set(err.Error())
			return
		}
		filter := f
		filter.From, filter.To = start, end
		report := a.analytics(filter)
		_, err = a.addReview(journalReview{
			AccountID: f.AccountID, Period: fmt.Sprintf("%s – %s", from.Peek(), to.Peek()),
			From: start, To: end, Text: comment.Peek(), NetPnL: report.Metrics.NetPnL, Trades: report.Metrics.Trades,
		})
		if err != nil {
			result.Set(err.Error())
		} else {
			result.Set(lang.T("复盘已保存"))
			a.publishUI()
		}
	})
}
