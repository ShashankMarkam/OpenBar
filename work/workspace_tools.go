package main

import (
	"cmp"
	"errors"
	"strconv"
	"strings"
	"time"

	"candle/lang"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) workspaceTools(t *ui.Theme, k palette) {
	pane := ui.NewSignal(0)
	tools := []struct {
		title string
		build func(*ui.Theme, palette)
	}{
		{lang.T("仓位计算器"), a.workspaceSizing}, {lang.T("模拟挑战"), a.workspaceProp},
		{lang.T("交易手册"), a.workspacePlaybook}, {lang.T("复盘历史"), a.workspaceReviews},
		{lang.T("账户对比"), a.workspaceCompare}, {lang.T("回放历史"), a.workspaceReplayHistory},
		{lang.T("备份与恢复"), a.workspaceBackup},
	}
	wsActions(func() {
		for i, tool := range tools {
			ui.Button(tool.title).Key("workspace-tool-" + strconv.Itoa(i)).OnClick(func() { pane.Set(i) })
		}
	})
	ui.DynamicOn(pane.Get, func(i int) {
		wsHeading(t, tools[i].title)
		tools[i].build(t, k)
	})
}

func (a *application) workspaceSizing(t *ui.Theme, k palette) {
	ledger := a.set.Paper.Acct
	wsText(t, lang.T("价格与资金须使用相同币种；这里不做转换，也不会提交订单。"))
	balance := wsInput(k, "workspace-size-balance", lang.T("可用资金"), wsDecimal(ledger.Cash))
	risk := wsInput(k, "workspace-size-risk", lang.T("风险比例（%）"), "1")
	amount := wsInput(k, "workspace-size-risk-amount", lang.T("风险金额（0 表示使用比例）"), "0")
	entry := wsInput(k, "workspace-size-entry", lang.T("入场价"), wsDecimal(a.paperMark()))
	stop := wsInput(k, "workspace-size-stop", lang.T("止损价"), "0")
	target := wsInput(k, "workspace-size-target", lang.T("止盈价（可选）"), "0")
	qtyStep := wsInput(k, "workspace-size-step", lang.T("数量步长（0 表示不取整）"), "0")
	short := ui.NewSignal(false)
	ui.Checkbox(short, lang.T("做空"))
	result := ui.NewSignal(sizingResult{})
	ui.PrimaryButton(lang.T("计算")).Key("workspace-size-calculate").OnClick(func() {
		n := make([]float64, 7)
		for i, field := range []*ui.Signal[string]{balance, risk, amount, entry, stop, target, qtyStep} {
			val, err := wsNumber(field)
			if err != nil {
				result.Set(sizingResult{Err: err.Error()})
				return
			}
			n[i] = val
		}
		if n[2] < 0 || n[5] < 0 || n[6] < 0 {
			result.Set(sizingResult{Err: lang.T("可选金额与数量步长不能为负数")})
			return
		}
		if n[2] > 0 && n[0] > 0 {
			n[1] = n[2] / n[0] * 100
		}
		side := 1
		if short.Peek() {
			side = -1
		}
		perUnit := 0.
		if ledger.FeeMode == "perlot" && ledger.LotSize > 0 {
			perUnit = ledger.FeePerLot / ledger.LotSize
		}
		result.Set(calcPositionSize(sizingInput{Balance: n[0], RiskPct: n[1], Entry: n[3], Stop: n[4], Target: n[5], LotSize: n[6],
			Side: side, Leverage: ledger.Leverage, FeeRate: ledger.feeRate(), FeePerUnit: perUnit, SlippageBps: ledger.SlippageBps + ledger.SpreadBps/2}))
	})
	ui.DynamicOn(result.Get, func(r sizingResult) {
		if r.Err != "" {
			ui.Text(r.Err).Style(s.TextColor(k.down))
		} else if r.RiskAmount > 0 {
			wsPanel(k, func() {
				wsText(t, lang.F("数量 %s · 名义价值 %s · 保证金 %s", wsDecimal(r.QtyRounded), num(r.Notional), num(r.Margin)))
				wsText(t, lang.F("风险预算 %s · 实际风险 %s · 止损距离 %s", num(r.RiskAmount), num(r.RiskPerUnit*r.QtyRounded), wsDecimal(r.StopDistance)))
				wsText(t, lang.F("预计手续费 %s · 预计点差与滑点 %s · 目标盈亏比 %s", num(r.FeeEstimate), num(r.SlipEstimate), num(r.RewardRisk)))
			})
		}
	})
}

func (a *application) workspaceProp(t *ui.Theme, k palette) {
	id := a.activeAccountID()
	cfg := a.activeConfig()
	rules := cfg.Risk
	wsText(t, lang.F("报告账户：%s", cfg.Name))
	wsText(t, lang.T("本地规则仅用于练习，不代表任何外部机构。"))
	enabled := ui.NewSignal(rules.Enabled)
	warn := ui.NewSignal(!rules.Enabled || rules.WarningOnly)
	unrealized := ui.NewSignal(rules.IncludeUnrealized)
	ui.Checkbox(enabled, lang.T("启用模拟规则"))
	ui.Checkbox(warn, lang.T("仅警告，不拦截"))
	ui.Checkbox(unrealized, lang.T("计入浮动盈亏"))
	basis := wsInput(k, "workspace-prop-basis", lang.T("初始资金基准（0 使用账户设定）"), wsDecimal(rules.InitialBalance))
	daily := wsInput(k, "workspace-prop-daily", lang.T("每日最大亏损（%）"), wsDecimal(rules.MaxDailyLossPct))
	total := wsInput(k, "workspace-prop-total", lang.T("总最大亏损（%）"), wsDecimal(rules.MaxTotalLossPct))
	target := wsInput(k, "workspace-prop-target", lang.T("盈利目标（%）"), wsDecimal(rules.ProfitTargetPct))
	consistency := wsInput(k, "workspace-prop-consistency", lang.T("单日盈利占比上限（%）"), wsDecimal(rules.ConsistencyPct))
	days := wsInput(k, "workspace-prop-days", lang.T("最少交易日"), strconv.Itoa(rules.MinTradingDays))
	risk := wsInput(k, "workspace-prop-risk", lang.T("单笔风险上限（%）"), wsDecimal(rules.MaxRiskPct))
	mode := wsInput(k, "workspace-prop-mode", lang.T("回撤类型：static 或 trailing"), cmp.Or(rules.DrawdownType, "static"))
	zone := wsInput(k, "workspace-prop-zone", lang.T("每日重置时区（IANA）"), cmp.Or(rules.Timezone, cfg.Timezone))
	calculate := func() {
		n := make([]float64, 6)
		for i, field := range []*ui.Signal[string]{basis, daily, total, target, consistency, risk} {
			value, err := wsNumber(field)
			if err != nil {
				a.workspaceChanged(err)
				return
			}
			n[i] = value
		}
		minDays, err := strconv.Atoi(days.Peek())
		if err != nil {
			a.workspaceChanged(errors.New(lang.T("请输入有效数字")))
			return
		}
		cfg.Risk = propRules{Enabled: enabled.Peek(), WarningOnly: warn.Peek(), IncludeUnrealized: unrealized.Peek(),
			InitialBalance: n[0], MaxDailyLossPct: n[1], MaxTotalLossPct: n[2], ProfitTargetPct: n[3], ConsistencyPct: n[4], MaxRiskPct: n[5],
			MinTradingDays: minDays, DrawdownType: strings.TrimSpace(mode.Peek()), Timezone: strings.TrimSpace(zone.Peek())}
		if err := cfg.Risk.validate(); err != nil {
			a.workspaceChanged(err)
			return
		}
		a.workspaceChanged(a.editDemoAccount(id, cfg))
	}
	ui.PrimaryButton(lang.T("保存规则")).Key("workspace-prop-save").OnClick(calculate)
	events := a.wsRefreshSignal()
	ui.DynamicOn(events.Get, func([3]uint64) {
		account, _ := a.accountByID(id)
		if !account.Config.Risk.Enabled {
			wsText(t, lang.T("模拟规则未启用"))
			return
		}
		r := evaluateProp(account.Config.Risk, account, a.journal.Trades, time.Now())
		wsPanel(k, func() {
			wsText(t, lang.F("基准 %s · 权益 %s · 收益率 %s · 目标 %s", num(r.Initial), num(r.Equity), formatPct(r.ProfitPct), num(r.ProfitTarget)))
			wsText(t, lang.F("当日盈亏 %s · 日亏损上限 %s · 权益下限 %s", moneyText(r.DailyPnL), num(r.DailyLimit), num(r.Floor)))
			wsText(t, lang.F("交易日 %d / %d · 单日盈利占比 %s", r.TradingDays, r.MinTradingDays, formatPct(r.ConsistencyPct)))
			if r.Passed {
				wsText(t, lang.T("已达到练习目标"))
			}
			for _, violation := range r.Violations {
				ui.Text(lang.F("%s：实际 %s，限制 %s", violation.Message, num(violation.Actual), num(violation.Limit))).Style(s.TextColor(k.down))
			}
		})
	})
}

func (a *application) workspacePlaybook(t *ui.Theme, k palette) {
	name := wsInput(k, "workspace-playbook-name", lang.T("策略名称"), "")
	desc := wsInput(k, "workspace-playbook-desc", lang.T("策略说明"), "")
	rules := wsInput(k, "workspace-playbook-rules", lang.T("入场规则（分号分隔）"), "")
	checks := wsInput(k, "workspace-playbook-checks", lang.T("检查清单（分号分隔）"), "")
	ui.PrimaryButton(lang.T("添加策略")).OnClick(func() {
		_, err := a.addPlaybook(playbookEntry{Name: name.Peek(), Description: desc.Peek(), Rules: wsWords(rules.Peek()), Checklist: wsWords(checks.Peek())})
		if err == nil {
			name.Set("")
			desc.Set("")
			rules.Set("")
			checks.Set("")
		}
		a.workspaceChanged(err)
	})
	refresh := a.wsRefreshSignal()
	ui.DynamicOn(refresh.Get, func([3]uint64) {
		for _, p := range a.journal.Playbooks {
			wsPanel(k, func() {
				wsHeading(t, p.Name)
				wsText(t, p.Description)
				wsText(t, strings.Join(p.Rules, " · "))
				wsText(t, strings.Join(p.Checklist, " · "))
				f := a.wsFilter()
				f.PlaybookID = p.ID
				report := a.analytics(f)
				wsText(t, lang.F("%d 笔 · %s", report.Metrics.Trades, moneyText(report.Metrics.NetPnL)))
				ui.Button(lang.T("查看关联交易")).OnClick(func() { a.ws.filter, a.ws.trade, a.ws.offset = f, "", 0; a.openPage("journal") })
			})
		}
	})
}

func (a *application) workspaceReviews(t *ui.Theme, k palette) {
	f := a.wsFilter()
	now := time.Now().In(f.loc())
	preset := ui.NewSignal("week")
	wsActions(func() {
		ui.Button(lang.T("本周")).OnClick(func() { preset.Set("week") })
		ui.Button(lang.T("本月")).OnClick(func() { preset.Set("month") })
	})
	ui.DynamicOn(preset.Get, func(key string) {
		first := now.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
		if key == "month" {
			first = now.AddDate(0, 0, 1-now.Day())
		}
		a.workspaceReviewForm(t, k, f, first.Format(time.DateOnly), now.Format(time.DateOnly))
	})
	r := modelValue(a, func() int { return len(a.journal.Reviews) })
	ui.DynamicOn(r.Get, func(int) {
		for i := len(a.journal.Reviews) - 1; i >= 0; i-- {
			review := a.journal.Reviews[i]
			if review.AccountID != f.AccountID {
				continue
			}
			wsPanel(k, func() {
				wsHeading(t, review.Period)
				wsText(t, review.Text)
				wsText(t, lang.F("%d 笔 · %s", review.Trades, moneyText(review.NetPnL)))
			})
		}
	})
}

func (a *application) workspaceCompare(t *ui.Theme, k palette) {
	f := a.wsFilter()
	base, _ := a.accountByID(f.AccountID)
	wsText(t, lang.F("相同币种 %s · 当前模拟账本 · 按初始资金计算收益率", base.Config.Currency))
	refresh := a.wsRefreshSignal()
	ui.DynamicOn(refresh.Get, func([3]uint64) {
		for _, account := range a.accountList() {
			if account.Config.Currency != base.Config.Currency {
				continue
			}
			n, net := 0, 0.
			for _, trade := range a.journal.Trades {
				if trade.AccountID == account.ID && trade.Mode == "paper" && trade.LedgerID == account.Ledger.LedgerID &&
					trade.Status == "closed" && (f.From == 0 || trade.ExitTime >= f.From) && (f.To == 0 || trade.ExitTime <= f.To) {
					n++
					net += trade.NetPnL
				}
			}
			pct := lang.T("不可用")
			if n != 0 && account.Ledger.Initial > 0 {
				pct = formatPct(net / account.Ledger.Initial * 100)
			}
			wsText(t, lang.F("%s · %d 笔 · %s · 收益率 %s", account.Config.Name, n, moneyText(net), pct))
		}
	})
}

func (a *application) workspaceReplayHistory(t *ui.Theme, k palette) {
	for _, account := range a.accountList() {
		runs := a.replaySessions(account.ID)
		if len(runs) == 0 {
			continue
		}
		wsHeading(t, account.Config.Name)
		for _, r := range runs {
			wsPanel(k, func() {
				wsText(t, lang.F("%s · %s · %s", r.Symbol, r.Interval, r.ID))
				wsText(t, lang.F("游标 %s · 余额 %s · 持仓 %d · 挂单 %d", wsDate(r.Cursor, account.Config.loc()), num(r.Sim.Cash), len(r.Sim.Positions), len(r.Sim.Orders)))
				wsActions(func() {
					ui.Button(lang.T("恢复回放")).Key("workspace-resume-" + r.ID).OnClick(func() { a.workspaceResume(r.ID) })
					ui.Button(pageName("journal")).OnClick(func() {
						a.ws.filter = journalFilter{AccountID: account.ID, Mode: "replay", ReplayID: r.ID}
						a.ws.offset, a.ws.trade = 0, ""
						a.openPage("journal")
					})
				})
			})
		}
	}
}

func (a *application) workspaceResume(id string) {
	if saved, ok := a.replaySessionByID(id); ok && !a.realTrade.On && !a.replay.active &&
		(a.symbol != saved.Symbol || a.interval != saved.Interval) {
		a.openSynced(saved.Symbol, saved.Interval)
	}
	if err := a.resumeReplaySession(id); err != nil {
		a.workspaceChanged(err)
		return
	}
	a.openPage("")
}

func (a *application) workspaceBackup(t *ui.Theme, k palette) {
	images := ui.NewSignal(true)
	ui.Checkbox(images, lang.T("包含截图与附件"))
	var bundle backupBundle
	preview := ui.NewSignal("")
	pick := func(name string, data []byte, err error) {
		if err == nil && name == "" {
			return
		}
		if err == nil {
			bundle, err = parseBackup(data)
		}
		if err == nil {
			preview.Set("")
			preview.Set(name)
		} else {
			preview.Set("")
		}
		a.workspaceChanged(err)
	}
	wsActions(func() {
		ui.Button(lang.T("保存本地备份")).Key("workspace-local-backup").OnClick(func() {
			path, _, err := a.saveBackup(images.Peek())
			a.workspaceChanged(err)
			if err == nil {
				a.notify(lang.F("已保存：%s", path), "")
			}
		})
		ui.Button(lang.T("导出备份")).OnClick(func() {
			data, _, err := a.buildBackup(images.Peek())
			if err == nil {
				_, err = a.saveZip("openbar-backup-"+time.Now().Format("20060102-150405")+".zip", data)
			}
			a.workspaceChanged(err)
		})
		ui.Button(lang.T("选择备份文件")).OnClick(func() { pick(a.openZip()) })
		ui.Button(lang.T("撤销上次恢复")).OnClick(func() {
			if err := a.demoSwitchError(); err != nil {
				a.workspaceChanged(err)
				return
			}
			a.workspaceChanged(a.rollbackRestore())
		})
	})
	r := a.wsRefreshSignal()
	ui.DynamicOn(r.Get, func([3]uint64) {
		for _, name := range a.listBackups() {
			ui.Button(name).OnClick(func() {
				data, err := a.readBackupFile(name)
				pick(name, data, err)
			})
		}
	})
	ui.DynamicOn(preview.Get, func(name string) {
		if name == "" {
			return
		}
		p := a.previewBackup(bundle)
		wsPanel(k, func() {
			wsHeading(t, lang.T("恢复预览"))
			wsText(t, lang.F("%s · %d 个账户 · %d 笔交易 · %d 个图像或附件", name, p.Accounts, p.Trades, p.Snapshots))
			for _, conflict := range p.Conflicts {
				wsText(t, conflict)
			}
			wsActions(func() {
				for _, policy := range []struct{ id, label string }{
					{"merge", lang.T("合并")}, {"skip", lang.T("跳过冲突")}, {"replace", lang.T("替换本地数据")},
				} {
					ui.Button(policy.label).OnClick(func() {
						if err := a.demoSwitchError(); err != nil {
							a.workspaceChanged(err)
							return
						}
						err := a.applyBackup(bundle, policy.id)
						if err == nil {
							preview.Set("")
						}
						a.workspaceChanged(err)
					})
				}
				ui.Button(lang.T("取消")).OnClick(func() { preview.Set("") })
			})
		})
	})
}
