package main

import (
	"bytes"
	"cmp"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"candle/lang"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func wsTradeLabel(tr journalTrade, loc *time.Location) string {
	pnl := lang.T("未平仓")
	if tr.Status == "closed" {
		pnl = moneyText(tr.NetPnL)
	}
	return lang.F("%s · %s · %s · %s · %s", wsDate(cmp.Or(tr.ExitTime, tr.EntryTime), loc), tr.Symbol, sideName(tr.Side), wsMode(tr.Mode), pnl)
}

func wsMode(mode string) string {
	switch mode {
	case "paper":
		return lang.T("DEMO")
	case "replay":
		return lang.T("REPLAY")
	default:
		return mode
	}
}

func (a *application) wsFilter() journalFilter {
	f := a.ws.filter
	f.AccountID = cmp.Or(f.AccountID, a.activeAccountID())
	if f.Location == nil {
		if account, ok := a.accountByID(f.AccountID); ok {
			f.Location = account.Config.loc()
		}
	}
	return f
}

func (a *application) wsRefreshSignal() *ui.Signal[[3]uint64] {
	return modelValue(a, func() [3]uint64 {
		return [3]uint64{a.ws.revision, uint64(a.journal.NextEvent), uint64(a.journal.NextTrade)}
	})
}

func wsDateField(at int64, loc *time.Location) string {
	if at == 0 {
		return ""
	}
	return time.UnixMilli(at).In(loc).Format(time.DateOnly)
}

func wsDateRange(from, to string, loc *time.Location) (start, end int64, err error) {
	if from != "" {
		day, err := time.ParseInLocation(time.DateOnly, from, loc)
		if err != nil {
			return 0, 0, errors.New(lang.T("请输入有效日期（YYYY-MM-DD）"))
		}
		start = day.UnixMilli()
	}
	if to != "" {
		day, err := time.ParseInLocation(time.DateOnly, to, loc)
		if err != nil {
			return 0, 0, errors.New(lang.T("请输入有效日期（YYYY-MM-DD）"))
		}
		end = day.AddDate(0, 0, 1).UnixMilli() - 1
	}
	if start != 0 && end != 0 && end < start {
		return 0, 0, errors.New(lang.T("结束日期不能早于开始日期"))
	}
	return start, end, nil
}

func (a *application) workspaceFilters(t *ui.Theme, k palette, actions ...func()) {
	f := a.wsFilter()
	open := ui.NewSignal(false)
	wsActions(func() {
		ui.Button(lang.T("筛选条件")).Key("workspace-filters").OnClick(func() { open.Set(!open.Peek()) })
		for _, action := range actions {
			action()
		}
	})
	ui.Show(open.Get, func() {
		wsPanel(k, func() {
			accountID := ui.NewSignal(f.AccountID)
			wsActions(func() {
				for _, acct := range a.accountList() {
					ui.Button(acct.Config.Name).OnClick(func() { accountID.Set(acct.ID) })
				}
			})
			ui.Text(func() string {
				acct, _ := a.accountByID(accountID.Get())
				return lang.F("报告账户：%s", acct.Config.Name)
			}).Style(s.FontSize(13))
			mode := ui.NewSignal(f.Mode)
			wsActions(func() {
				for _, key := range []string{"paper", "replay", ""} {
					label := cmp.Or(wsMode(key), lang.T("全部模式"))
					ui.Button(label).OnClick(func() { mode.Set(key) })
				}
			})
			ui.Text(func() string { return lang.F("模式：%s", cmp.Or(wsMode(mode.Get()), lang.T("全部模式"))) })
			sym := wsInput(k, "workspace-filter-symbol", lang.T("品种"), f.Symbol)
			search := wsInput(k, "workspace-filter-search", lang.T("搜索交易或笔记"), f.Search)
			tag := wsInput(k, "workspace-filter-tag", lang.T("标签"), f.Tag)
			setup := wsInput(k, "workspace-filter-setup", lang.T("策略形态"), f.Setup)
			replay := wsInput(k, "workspace-filter-replay", lang.T("回放会话 ID"), f.ReplayID)
			session := wsInput(k, "workspace-filter-session", lang.T("入场时段：asia、london、newyork"), f.Session)
			status := wsInput(k, "workspace-filter-status", lang.T("状态：open 或 closed"), f.Status)
			side := wsInput(k, "workspace-filter-side", lang.T("方向：long 或 short"), map[int]string{1: "long", -1: "short"}[f.Side])
			zone := wsInput(k, "workspace-filter-zone", lang.T("报告时区（IANA）"), f.loc().String())
			from := wsInput(k, "workspace-filter-from", lang.T("开始日期"), wsDateField(f.From, f.loc()))
			to := wsInput(k, "workspace-filter-to", lang.T("结束日期"), wsDateField(f.To, f.loc()))
			ui.PrimaryButton(lang.T("应用筛选")).Key("workspace-apply-filters").OnClick(func() {
				location := strings.TrimSpace(zone.Peek())
				loc, err := time.LoadLocation(location)
				if location == "IST" {
					loc, err = ist, nil
				}
				if err != nil {
					a.workspaceChanged(errors.New(lang.T("时区无效")))
					return
				}
				start, end, err := wsDateRange(from.Peek(), to.Peek(), loc)
				if err != nil {
					a.workspaceChanged(err)
					return
				}
				window, state, direction := session.Peek(), status.Peek(), side.Peek()
				if !slices.Contains([]string{"", sessionAsia, sessionLondon, sessionNewYork}, window) ||
					!slices.Contains([]string{"", "open", "closed"}, state) ||
					!slices.Contains([]string{"", "long", "short"}, direction) {
					a.workspaceChanged(errors.New(lang.T("无效的时段、状态或方向筛选")))
					return
				}
				f = journalFilter{AccountID: accountID.Peek(), Mode: mode.Peek(), Symbol: strings.TrimSpace(sym.Peek()), Search: strings.TrimSpace(search.Peek()),
					Tag: tag.Peek(), Setup: setup.Peek(), ReplayID: replay.Peek(), Session: window, Status: state, Side: map[string]int{"long": 1, "short": -1}[direction],
					From: start, To: end, Location: loc}
				a.ws.filter, a.ws.offset, a.ws.day = f, 0, ""
				open.Set(false)
				a.workspaceChanged(nil)
			})
		})
	})
}

func (a *application) workspaceJournal(t *ui.Theme, k palette) {
	selected := ui.NewSignal(a.ws.trade)
	ui.DynamicOn(selected.Get, func(id string) {
		if trade := a.journal.trade(id); trade != nil {
			a.workspaceTradeDetail(t, k, *trade, func() { a.ws.trade = ""; selected.Set("") })
			return
		}
		oldest := ui.NewSignal(false)
		a.workspaceFilters(t, k, func() {
			ui.Button(lang.T("反转排序")).OnClick(func() { oldest.Set(!oldest.Peek()) })
		})
		refresh := a.wsRefreshSignal()
		ui.Dynamic(func() {
			refresh.Get()
			f := a.wsFilter()
			trades := a.journalFiltered(f)
			if oldest.Get() {
				slices.Reverse(trades)
			}
			a.workspaceTradeList(t, k, trades, f.loc(), func(tr journalTrade) {
				a.ws.trade = tr.ID
				selected.Set(tr.ID)
			})
		})
	})
}

func (a *application) workspaceTradeList(t *ui.Theme, k palette, trades []journalTrade, loc *time.Location, pick func(journalTrade)) {
	if len(trades) == 0 {
		wsText(t, lang.T("没有交易记录"))
		return
	}
	const pageSize = 25
	offset := min(a.ws.offset, (len(trades)-1)/pageSize*pageSize)
	end := min(offset+pageSize, len(trades))
	wsEyebrow(k, lang.F("交易记录 %d–%d / %d", offset+1, end, len(trades)))
	size := ui.Current().Size()
	ui.DynamicOn(func() bool { return size.Get().Width < 960 }, func(compact bool) {
		if !compact {
			wsJournalColumns(k, []string{lang.T("日期"), lang.T("品种"), lang.T("方向"), lang.T("模式"), lang.T("数量"),
				lang.T("手续费"), lang.T("净盈亏"), lang.T("标签|交易日志")}, k.muted, true)
		}
		for i, tr := range trades[offset:end] {
			label := wsTradeLabel(tr, loc)
			bg := k.field
			if i%2 == 1 {
				bg = k.bg
			}
			row := ui.ButtonBase().Key("workspace-trade-"+tr.ID).Label(label).OnClick(func() { pick(tr) }).
				Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(33), s.Background(bg), s.Hover(s.Background(k.hover)),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(k.line))
			row.Children(func() {
				if compact {
					wsJournalCompactRow(k, tr, loc)
					return
				}
				stamp := time.UnixMilli(cmp.Or(tr.ExitTime, tr.EntryTime)).In(loc).Format("2006-01-02 15:04")
				net := lang.T("未平仓")
				if tr.Status == "closed" {
					net = moneyText(tr.NetPnL)
				}
				columns := []string{stamp, tr.Symbol, wsSide(tr.Side), wsMode(tr.Mode), wsDecimal(tr.Qty),
					num(tr.Fee), net, cmp.Or(strings.Join(tr.Tags, " · "), "—")}
				wsJournalColumns(k, columns, k.move(tr.NetPnL), false)
			})
		}
	})
	wsActions(func() {
		ui.Button(lang.T("上一页")).Disabled(offset == 0).OnClick(func() {
			a.ws.offset = max(0, offset-pageSize)
			a.workspaceChanged(nil)
		})
		ui.Button(lang.T("下一页")).Disabled(end == len(trades)).OnClick(func() {
			a.ws.offset = end
			a.workspaceChanged(nil)
		})
	})
}

func wsSide(side int) string {
	if side > 0 {
		return lang.T("多")
	}
	return lang.T("空")
}

func wsJournalColumns(k palette, values []string, profit s.Color, header bool) {
	fractions := [...]float32{1.65, 1.15, .7, .85, .8, .8, 1.05, 1.5}
	ui.Row().PassThrough(true).Style(s.Width(s.Fill), s.MinHeight(31), s.Align(s.Center),
		s.Padding(0, 8), s.Gap(7)).Children(func() {
		for i, value := range values {
			align, ink, weight, font := s.Start, k.text, 500, 12
			if i >= 4 && i <= 6 {
				align = s.End
			}
			if i == 6 {
				ink, weight = profit, 700
			}
			if header {
				value, ink, weight, font = strings.ToUpper(value), k.muted, 650, 10
			}
			ui.Text(value).PassThrough(true).Style(s.Grow(fractions[i]), s.Width(0), s.MinWidth(0), s.SingleLine(true),
				s.FontFeatures("tnum"), s.FontSize(font), s.FontWeight(weight), s.TextAlign(align), s.TextColor(ink))
		}
	})
}

func wsJournalCompactRow(k palette, tr journalTrade, loc *time.Location) {
	ui.Row().PassThrough(true).Style(s.Width(s.Fill), s.Padding(7, 8), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Column().PassThrough(true).Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(lang.F("%s · %s", tr.Symbol, wsSide(tr.Side))).PassThrough(true).
				Style(s.FontSize(13), s.FontWeight(700), s.TextColor(k.text), s.SingleLine(true))
			ui.Text(lang.F("%s · %s", wsDate(cmp.Or(tr.ExitTime, tr.EntryTime), loc), wsMode(tr.Mode))).PassThrough(true).
				Style(s.FontSize(10), s.TextColor(k.muted), s.SingleLine(true))
		})
		value := lang.T("未平仓")
		if tr.Status == "closed" {
			value = moneyText(tr.NetPnL)
		}
		ui.Text(value).PassThrough(true).Style(s.FontSize(12), s.FontWeight(700), s.TextColor(k.move(tr.NetPnL)), s.FontFeatures("tnum"))
	})
}

func (a *application) workspaceTradeDetail(t *ui.Theme, k palette, trade journalTrade, close func()) {
	loc := a.wsFilter().loc()
	if acct, ok := a.accountByID(trade.AccountID); ok {
		loc = acct.Config.loc()
	}
	wsActions(func() {
		ui.Button(lang.T("返回交易列表")).OnClick(close)
		ui.Button(lang.T("复制交易信息")).OnClick(func() { a.copyText(trade.ID + " · " + wsTradeLabel(trade, loc)) })
		if trade.Mode == "replay" {
			ui.Button(lang.T("恢复回放")).OnClick(func() { a.workspaceResume(trade.SessionID) })
		} else {
			ui.Button(lang.T("查看入场图表")).OnClick(func() { a.workspaceTradeChart(trade, trade.EntryTime) })
			if trade.ExitTime != 0 {
				ui.Button(lang.T("查看出场图表")).OnClick(func() { a.workspaceTradeChart(trade, trade.ExitTime) })
			}
		}
	})
	wsHeading(t, wsTradeLabel(trade, loc))
	wsText(t, lang.F("交易 %s · 账户 %s · 账本 %s · 会话 %s", trade.ID, trade.AccountID, trade.LedgerID, cmp.Or(trade.SessionID, "—")))
	wsText(t, lang.F("入场 %s · 出场 %s · 数量 %s", wsDecimal(trade.Entry), wsDecimal(trade.Exit), wsDecimal(trade.Qty)))
	wsText(t, lang.F("入场时间 %s · 出场时间 %s", wsDate(trade.EntryTime, loc), wsDate(trade.ExitTime, loc)))
	wsText(t, lang.F("手续费 %s · 退出原因 %s", num(trade.Fee), cmp.Or(trade.ExitReason, "—")))
	wsText(t, lang.F("持仓 ID %d · 订单 ID %d · 杠杆 %s", trade.PositionID, trade.OrderID, wsOptionalNumber(trade.Leverage)))
	wsText(t, lang.F("初始止损 %s · 初始止盈 %s · 最终止损 %s · 最终止盈 %s",
		wsOptionalNumber(trade.InitialSL), wsOptionalNumber(trade.InitialTP), wsOptionalNumber(trade.FinalSL), wsOptionalNumber(trade.FinalTP)))
	if trade.Status == "closed" {
		hold := (time.Duration(trade.ExitTime-trade.EntryTime) * time.Millisecond).Round(time.Second)
		wsText(t, lang.F("毛盈亏 %s · 净盈亏 %s · 持有时间 %s", moneyText(trade.NetPnL+trade.Fee), moneyText(trade.NetPnL), hold))
	}
	na := lang.T("不可用")
	actual, planned := na, na
	risk := math.Abs(trade.Entry-trade.InitialSL) * trade.Qty
	if trade.InitialSL > 0 && risk > 0 {
		if trade.InitialTP > 0 {
			planned = num(math.Abs(trade.InitialTP-trade.Entry) * trade.Qty / risk)
		}
		if trade.Status == "closed" {
			actual = num(trade.NetPnL / risk)
		}
	}
	wsText(t, lang.F("计划盈亏比 %s · 实际 R 倍数 %s", planned, actual))
	if trade.Excursion {
		wsText(t, lang.F("价格区间估算：最大有利变动 %s · 最大不利变动 %s", moneyText(trade.MFE), moneyText(trade.MAE)))
	}
	wsHeading(t, lang.T("成交流水"))
	for _, ev := range a.journal.Events {
		if ev.TradeID == trade.ID {
			wsText(t, lang.F("%s · %s · %s · 订单 %d", wsDate(ev.Time, loc), wsEvent(ev.Type), wsDecimal(ev.Price), ev.OrderID))
		}
	}
	a.workspaceTradeFiles(t, k, trade.ID)
	wsPanel(k, func() { a.workspaceAnnotations(t, k, trade, close) })
}

func wsOptionalNumber(value float64) string {
	if value == 0 {
		return lang.T("不可用")
	}
	return wsDecimal(value)
}

func wsEvent(kind string) string {
	switch kind {
	case "entry":
		return lang.T("入场")
	case "exit":
		return lang.T("出场")
	case "stop":
		return lang.T("止损")
	case "target":
		return lang.T("止盈")
	default:
		return kind
	}
}

func (a *application) workspaceTradeChart(tr journalTrade, at int64) {
	a.openPage("")
	a.openSynced(tr.Symbol, cmp.Or(tr.Interval, a.interval))
	a.gotoAt = at
	a.seekPending()
	a.publishUI()
}

func (a *application) workspaceAnnotations(t *ui.Theme, k palette, trade journalTrade, close func()) {
	wsHeading(t, lang.T("交易复盘笔记"))
	if draft, ok := a.ws.drafts[trade.ID]; ok {
		trade = draft
		wsText(t, lang.T("正在编辑未保存的草稿"))
	}
	fields := []struct {
		label string
		text  *string
	}{
		{lang.T("交易计划"), &trade.Plan}, {lang.T("入场原因"), &trade.EntryReason},
		{lang.T("市场偏向"), &trade.Bias}, {lang.T("策略形态"), &trade.Setup},
		{lang.T("确认信号"), &trade.Confirmation}, {lang.T("情绪"), &trade.Emotion},
		{lang.T("错误"), &trade.Mistakes}, {lang.T("经验教训"), &trade.Lessons}, {lang.T("笔记"), &trade.Note},
	}
	inputs := make([]*ui.Signal[string], len(fields))
	for i, f := range fields {
		inputs[i] = wsInput(k, "workspace-note-"+wsDecimal(float64(i)), f.label, *f.text)
	}
	tags := wsInput(k, "workspace-trade-tags", lang.T("标签（逗号分隔）"), strings.Join(trade.Tags, ", "))
	wsActions(func() {
		for _, tag := range []string{"FVG", "Order Block", "BOS", "CHoCH", "Liquidity Sweep", "HTF Trend", "Asia Range Fill", "London", "New York", "FOMO", "Rule Violation"} {
			ui.Button(tag).OnClick(func() {
				list := cleanTags(wsWords(tags.Peek()))
				if i := slices.Index(list, tag); i >= 0 {
					list = slices.Delete(list, i, i+1)
				} else {
					list = append(list, tag)
				}
				tags.Set(strings.Join(list, ", "))
			})
		}
	})
	followed := ui.NewSignal(trade.FollowedPlan)
	ui.Checkbox(followed, lang.T("遵守计划"))
	playbook := ui.NewSignal(trade.PlaybookID)
	wsActions(func() {
		ui.Button(lang.T("无交易手册")).OnClick(func() { playbook.Set("") })
		for _, p := range a.journal.Playbooks {
			ui.Button(p.Name).OnClick(func() { playbook.Set(p.ID) })
		}
	})
	checked := make(map[string]bool)
	for _, task := range trade.ChecklistDone {
		checked[task] = true
	}
	ui.DynamicOn(playbook.Get, func(id string) {
		if p := a.journal.playbook(id); p != nil {
			wsText(t, p.Name)
			for _, task := range p.Checklist {
				done := ui.NewSignal(checked[task])
				ui.Checkbox(done, task).OnChange(func() { checked[task] = done.Peek() })
			}
		}
	})
	saved := ui.NewSignal("")
	ui.Text(saved.Get).Style(s.FontSize(13))
	readDraft := func() journalTrade {
		for i, field := range fields {
			*field.text = inputs[i].Peek()
		}
		trade.Tags = wsWords(tags.Peek())
		trade.FollowedPlan, trade.PlaybookID = followed.Peek(), playbook.Peek()
		trade.ChecklistDone = nil
		if p := a.journal.playbook(trade.PlaybookID); p != nil {
			for _, task := range p.Checklist {
				if checked[task] {
					trade.ChecklistDone = append(trade.ChecklistDone, task)
				}
			}
		}
		return trade
	}
	lastSaved := readDraft()
	dirty := func() bool {
		original := []string{lastSaved.Plan, lastSaved.EntryReason, lastSaved.Bias, lastSaved.Setup, lastSaved.Confirmation, lastSaved.Emotion, lastSaved.Mistakes, lastSaved.Lessons, lastSaved.Note}
		for i, f := range fields {
			if inputs[i].Peek() != original[i] || *f.text != original[i] {
				return true
			}
		}
		return tags.Peek() != strings.Join(lastSaved.Tags, ", ") || followed.Peek() != lastSaved.FollowedPlan ||
			playbook.Peek() != lastSaved.PlaybookID || !slices.Equal(readDraft().ChecklistDone, lastSaved.ChecklistDone)
	}
	discard := false
	ui.OnCleanup(func() {
		if !discard && dirty() {
			if a.ws.drafts == nil {
				a.ws.drafts = make(map[string]journalTrade)
			}
			a.ws.drafts[trade.ID] = readDraft()
		}
	})
	wsActions(func() {
		ui.Button(lang.T("取消")).OnClick(func() { discard = true; delete(a.ws.drafts, trade.ID); close() })
		ui.PrimaryButton(lang.T("保存笔记")).Key("workspace-save-note").OnClick(func() {
			draft := readDraft()
			err := a.annotateTrade(trade.ID, func(record *journalTrade) {
				record.Plan, record.EntryReason, record.Bias, record.Setup = draft.Plan, draft.EntryReason, draft.Bias, draft.Setup
				record.Confirmation, record.Emotion, record.Mistakes, record.Lessons = draft.Confirmation, draft.Emotion, draft.Mistakes, draft.Lessons
				record.Note, record.Tags = draft.Note, draft.Tags
				record.FollowedPlan, record.PlaybookID, record.ChecklistDone = draft.FollowedPlan, draft.PlaybookID, draft.ChecklistDone
			})
			if err != nil {
				saved.Set(err.Error())
			} else if a.journalErr != "" {
				saved.Set(a.journalErr)
			} else {
				lastSaved = draft
				delete(a.ws.drafts, trade.ID)
				saved.Set(lang.T("笔记已保存"))
			}
		})
	})
}

func (a *application) workspaceTradeFiles(t *ui.Theme, k palette, tradeID string) {
	wsHeading(t, lang.T("截图与附件"))
	type preview struct{ name, file string }
	selected := ui.NewSignal(preview{})
	rev := a.wsRefreshSignal()
	ui.DynamicOn(rev.Get, func([3]uint64) {
		tr := a.journal.trade(tradeID)
		if tr == nil {
			return
		}
		wsActions(func() {
			for _, x := range []struct{ name, file, kind string }{
				{lang.T("入场截图"), tr.EntrySnapshot, tr.EntrySnapKind},
				{lang.T("出场截图"), tr.ExitSnapshot, tr.ExitSnapKind},
			} {
				if x.file == "" {
					wsText(t, lang.F("%s：不可用", x.name))
					continue
				}
				kind := lang.T("重建图像")
				if x.kind == "representative" {
					kind = lang.T("成交时图表")
				}
				ui.Button(lang.F("%s（%s）", x.name, kind)).OnClick(func() {
					selected.Set(preview{filepath.Base(x.file), x.file})
				})
			}
			ui.Button(lang.T("添加附件")).OnClick(func() {
				_, err := a.addAttachmentFromPicker(tradeID)
				a.workspaceChanged(err)
			})
		})
		if tr.SnapError != "" {
			wsText(t, tr.SnapError)
		}
		for _, att := range a.journal.Attachments {
			if att.TradeID != tradeID {
				continue
			}
			wsActions(func() {
				ui.Button(att.Name).OnClick(func() { selected.Set(preview{att.Name, att.File}) })
				ui.Button(lang.F("移除附件 %s", att.Name)).OnClick(func() {
					selected.Set(preview{})
					a.removeAttachment(att.ID)
					a.workspaceChanged(nil)
				})
			})
		}
	})
	ui.DynamicOn(selected.Get, func(p preview) {
		if p.file == "" || a.dataDir() == "" || safeBackupName(p.file) != nil || !strings.HasPrefix(p.file, "snapshots/") {
			return
		}
		data, err := os.ReadFile(filepath.Join(a.dataDir(), filepath.FromSlash(p.file)))
		if err != nil || len(data) > maxAttachmentBytes {
			wsText(t, lang.T("无法打开附件"))
			return
		}
		cfg, _, imageErr := image.DecodeConfig(bytes.NewReader(data))
		if imageErr == nil && cfg.Width <= 4096 && cfg.Height <= 4096 {
			if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
				width := min(float32(cfg.Width), 720, max(140, a.winW-75))
				ui.Image(ui.NewBitmap(img)).Style(s.Width(width), s.Height(width*float32(cfg.Height)/float32(cfg.Width)))
				ui.Button(lang.T("导出图像")).OnClick(func() {
					_, err := a.saveImage(p.name, data)
					a.workspaceChanged(err)
				})
			}
		} else if ext := strings.ToLower(filepath.Ext(p.name)); ext == ".txt" || ext == ".log" || ext == ".csv" {
			ui.Text(string(data[:min(len(data), 16384)])).Style(s.FontSize(12))
		} else {
			wsText(t, lang.T("此附件没有内置预览"))
		}
		ui.Button(lang.T("关闭预览")).Style(s.Background(k.field)).OnClick(func() { selected.Set(preview{}) })
	})
}
