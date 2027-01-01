package main

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"candle/lang"
	"candle/trading"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) workspaceHome(t *ui.Theme, k palette) {
	editor := ui.NewSignal("")
	action := ui.NewSignal([2]string{})
	wsActions(func() {
		wsAccentButton(k, lang.T("新建模拟账户"), "workspace-create", func() { editor.Set("new") })
		ui.Button(lang.T("打开图表")).OnClick(func() { a.openPage("") })
		ui.Button(lang.T("新建图表")).OnClick(a.tabAddBlank)
		ui.Button(lang.T("管理交易连接")).OnClick(a.openTrading)
	})
	direct := ui.NewSignal(a.set.LaunchCharts)
	ui.Checkbox(direct, lang.T("启动时打开上次的图表")).OnChange(func() {
		a.set.LaunchCharts = direct.Peek()
		a.save()
	})
	a.workspaceHomeSummary(k)
	ui.DynamicOn(editor.Get, func(id string) {
		if id == "" {
			return
		}
		cfg := demoConfig{Currency: "USD", StartingBalance: 5000, Leverage: 1, OrderSize: 0.1, FeeMode: "percent", FeeRate: paperFeeRate, Timezone: "Asia/Kolkata"}
		if acct, ok := a.accountByID(id); ok {
			cfg = acct.Config
		}
		wsPanel(k, func() {
			a.workspaceAccountForm(t, k, id, cfg, func() { editor.Set("") })
		})
	})
	ui.DynamicOn(action.Get, func(pending [2]string) {
		if pending[0] == "" {
			return
		}
		wsPanel(k, func() {
			var warning string
			switch pending[0] {
			case "reset":
				warning = lang.T("重置会归档当前账本并恢复初始资金；日志和截图将保留。")
			case "archive":
				warning = lang.T("归档后不能继续交易；交易记录将保留。")
			case "delete":
				warning = lang.T("永久删除已归档的账户；交易日志将保留。")
			}
			wsText(t, warning)
			wsActions(func() {
				ui.Button(lang.T("取消")).OnClick(func() { action.Set([2]string{}) })
				ui.PrimaryButton(lang.T("确认")).Key("workspace-confirm-account").OnClick(func() {
					var err error
					switch pending[0] {
					case "reset":
						err = a.resetDemoAccount(pending[1], false)
					case "archive":
						err = a.archiveDemoAccount(pending[1])
					case "delete":
						err = a.deleteDemoAccount(pending[1])
					}
					action.Set([2]string{})
					a.workspaceChanged(err)
				})
			})
		})
	})
	wsHeading(t, lang.T("本地模拟账户"))
	accounts := modelValue(a, func() string {
		var signature strings.Builder
		for _, acct := range a.accountList() {
			fmt.Fprintf(&signature, "%q/%q/%d/%t;", acct.ID, acct.Config.Name, acct.UpdatedAt, acct.Archived)
		}
		return signature.String()
	})
	ui.DynamicOn(accounts.Get, func(string) {
		for _, acct := range a.accountList() {
			wsPanel(k, func() {
				a.workspaceAccountCard(t, k, acct, editor.Set, action.Set)
			})
		}
	})
	wsHeading(t, lang.T("交易连接"))
	a.realAccountProfiles() // Load once; later edits publish the in-memory profiles.
	profiles := modelValue(a, func() string {
		var ids strings.Builder
		for _, cfg := range a.trading.Profiles {
			ids.WriteString(trading.ProfileID(cfg) + "\x00" + cfg.Name + "\x00")
		}
		return ids.String()
	})
	ui.DynamicOn(profiles.Get, func(string) {
		configs := a.trading.Profiles
		if len(configs) == 0 {
			wsText(t, lang.T("没有已配置的交易连接"))
		}
		for _, cfg := range configs {
			a.workspaceConnection(t, k, cfg)
		}
	})
	wsHeading(t, lang.T("最近图表与自选列表"))
	wsActions(func() {
		for i, tab := range a.tabs {
			if tab.Kind == "" {
				ui.Button(a.tabLabel(i)).OnClick(func() { a.showTab(i) })
			}
		}
		for _, name := range a.deckNames() {
			ui.Button(name).OnClick(func() {
				a.set.ActiveDeck = name
				a.save()
				a.watchQuotes()
				a.openPage("watch")
			})
		}
	})
	wsHeading(t, lang.T("最近交易"))
	rev := modelValue(a, func() [2]int64 { return [2]int64{a.journal.NextTrade, a.journal.NextEvent} })
	ui.DynamicOn(rev.Get, func([2]int64) {
		trades := a.journalTrades()
		if len(trades) == 0 {
			wsText(t, lang.T("没有交易记录"))
		}
		for _, tr := range trades[:min(5, len(trades))] {
			ui.Button(wsTradeLabel(tr, time.UTC)).OnClick(func() {
				a.ws.filter = journalFilter{AccountID: tr.AccountID}
				a.ws.trade, a.ws.offset = tr.ID, 0
				a.openPage("journal")
			})
		}
	})
}

func (a *application) workspaceHomeSummary(k palette) {
	type totals struct {
		account, currency string
		balance, equity   float64
		unrealized        float64
		positions, orders int
	}
	summary := modelValue(a, func() totals {
		account := a.activeConfig()
		ledger := a.set.Paper.Acct
		equity, unrealized := a.ledgerEquity(ledger)
		return totals{account.Name, account.Currency, ledger.Cash, equity, unrealized, len(ledger.Positions), len(ledger.Orders)}
	})
	ui.DynamicOn(summary.Get, func(m totals) {
		wsMetrics(k,
			wsMetric{lang.T("余额"), commaFloat(m.balance, 2), m.account + " · " + m.currency, k.text},
			wsMetric{lang.T("权益"), commaFloat(m.equity, 2), m.currency, k.text},
			wsMetric{lang.T("浮动盈亏"), wsMoney(m.unrealized, m.currency), lang.T("本地模拟"), k.move(m.unrealized)},
			wsMetric{lang.T("持仓"), strconv.Itoa(m.positions), lang.F("%d 笔挂单", m.orders), k.text},
		)
	})
}

func (a *application) workspaceConnection(t *ui.Theme, k palette, cfg trading.Config) {
	mode := lang.T("LIVE")
	if cfg.Demo {
		mode = lang.T("SANDBOX")
	}
	wsPanel(k, func() {
		ui.Text(lang.F("%s · %s · %s", cfg.Name, cfg.Exchange, mode))
		type readState struct {
			updated time.Time
			version int
			history time.Time
		}
		state := modelValue(a, func() readState {
			r := &a.realTrade
			if r.Config.Exchange == "" || trading.ProfileID(cfg) != trading.ProfileID(r.Config) {
				return readState{}
			}
			return readState{r.Updated, r.Revision, r.HistoryAt}
		})
		ui.DynamicOn(state.Get, func(now readState) {
			if now.updated.IsZero() {
				wsText(t, lang.T("余额与历史覆盖范围不可用；请打开交易连接查看。"))
				return
			}
			wsText(t, lang.F("交易所最后更新：%s", wsDate(now.updated.UnixMilli(), time.Local)))
			r := &a.realTrade
			for _, balance := range r.Balances {
				wsText(t, lang.F("%s · 总额 %s · 可用 %s", balance.Asset,
					cmp.Or(balance.Total, lang.T("不可用")), cmp.Or(balance.Free, lang.T("不可用"))))
			}
			if r.PositionErr == "" && r.OrderErr == "" {
				wsText(t, lang.F("持仓 %d · 挂单 %d", len(r.Positions), len(r.Orders)))
			}
			wsText(t, lang.T("交易所历史可能不完整。"))
			ui.Button(lang.T("交易所报告")).OnClick(func() {
				r.ReportOpen = true
				a.refreshRealTrading(true)
				a.publishUI()
			})
		})
		ui.Button(lang.T("管理交易连接")).OnClick(func() {
			a.openTrading()
			if a.trading.Open {
				a.selectTradingProfile(cfg)
				a.publishUI()
			}
		})
	})
}

func (a *application) workspaceAccountCard(t *ui.Theme, k palette, initial demoAccount, edit func(string), confirm func([2]string)) {
	id := initial.ID
	ui.Text(lang.F("%s · %s", initial.Config.Name, initial.Config.Currency)).Style(s.FontWeight(650))
	wsText(t, lang.F("本地模拟 · %s", id))
	type balances struct {
		active                   bool
		cash, equity, openProfit float64
		free                     float64
		positions, orders        int
	}
	figures := modelValue(a, func() balances {
		acct, ok := a.accountByID(id)
		if !ok {
			return balances{}
		}
		ledger := acct.Ledger
		eq, p := a.ledgerEquity(ledger)
		return balances{id == a.activeAccountID(), ledger.Cash, eq, p,
			ledger.buyingPower("", 0) / max(1, ledger.Leverage), len(ledger.Positions), len(ledger.Orders)}
	})
	ui.DynamicOn(figures.Get, func(b balances) {
		if b.active {
			wsText(t, lang.T("当前模拟账户"))
		}
		if initial.Archived {
			wsText(t, lang.T("已归档"))
		}
		wsText(t, lang.F("余额 %s · 权益 %s · 可用保证金 %s", num(b.cash), num(b.equity), num(b.free)))
		wsText(t, lang.F("浮动盈亏 %s · 持仓 %d · 挂单 %d", moneyText(b.openProfit), b.positions, b.orders))
	})
	events := modelValue(a, func() int64 { return a.journal.NextEvent })
	ui.DynamicOn(events.Get, func(int64) {
		stats := a.demoStats(initial, &a.journal)
		acct, _ := a.accountByID(id)
		wsText(t, lang.F("本期已实现 %s · 今日已实现 %s", moneyText(acct.Ledger.Cash-acct.Ledger.Initial), moneyText(stats.TodayNet)))
	})
	for _, pos := range initial.Ledger.Positions {
		ui.Button(lang.F("%s · %s · %s", pos.Symbol, sideName(pos.Side), wsDecimal(pos.Qty))).OnClick(func() {
			a.openPage("")
			a.openSynced(pos.Symbol, a.interval)
		})
	}
	wsActions(func() {
		if initial.Archived {
			ui.Button(lang.T("恢复")).OnClick(func() { a.workspaceChanged(a.restoreDemoAccount(id)) })
			ui.Button(lang.T("删除")).OnClick(func() { confirm([2]string{"delete", id}) })
		} else {
			ui.Button(lang.T("选用")).Key("workspace-use-" + id).OnClick(func() { a.workspaceChanged(a.selectDemoAccount(id)) })
			ui.Button(lang.T("编辑")).OnClick(func() { edit(id) })
			ui.Button(lang.T("复制设置")).OnClick(func() { _, err := a.duplicateDemoAccount(id); a.workspaceChanged(err) })
			ui.Button(lang.T("重置")).OnClick(func() { confirm([2]string{"reset", id}) })
			ui.Button(lang.T("归档")).OnClick(func() { confirm([2]string{"archive", id}) })
		}
		ui.Button(pageName("analytics")).OnClick(func() {
			a.ws.filter = journalFilter{AccountID: id}
			a.openPage("analytics")
		})
	})
}

func wsDecimal(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

func wsWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' || r == ';' })
}

func (a *application) workspaceAccountForm(t *ui.Theme, k palette, id string, cfg demoConfig, close func()) {
	wsHeading(t, lang.T("模拟账户设置"))
	name := wsInput(k, "workspace-account-name", lang.T("账户名称"), cfg.Name)
	currency := wsInput(k, "workspace-currency", lang.T("账户币种"), cfg.Currency)
	zone := wsInput(k, "workspace-zone", lang.T("报告时区（IANA）"), cfg.Timezone)
	type number struct {
		key, label string
		value      *float64
	}
	fields := []number{
		{"balance", lang.T("初始资金"), &cfg.StartingBalance},
		{"leverage", lang.T("杠杆"), &cfg.Leverage},
		{"order", lang.T("下单比例（0–1）"), &cfg.OrderSize},
		{"fee-rate", lang.T("单边手续费率（小数）"), &cfg.FeeRate},
		{"fee-lot", lang.T("每手手续费"), &cfg.FeePerLot},
		{"lot", lang.T("每手数量"), &cfg.LotSize},
		{"spread", lang.T("点差（基点）"), &cfg.SpreadBps},
		{"slippage", lang.T("滑点（基点）"), &cfg.SlippageBps},
	}
	signals := make([]*ui.Signal[string], len(fields))
	for i, field := range fields {
		signals[i] = wsInput(k, "workspace-"+field.key, field.label, wsDecimal(*field.value))
	}
	feeMode := wsInput(k, "workspace-fee-mode", lang.T("手续费模式：percent、perlot 或 zero"), cmp.Or(cfg.FeeMode, "percent"))
	symbols := wsInput(k, "workspace-symbols", lang.T("允许的品种（逗号分隔，留空不限）"), strings.Join(cfg.AllowedSymbols, ", "))
	ui.Text(func() string {
		return lang.F("预览：%s %s · %s 倍杠杆", signals[0].Get(), currency.Get(), signals[1].Get())
	}).
		Style(s.FontSize(13), s.TextColor(t.TextMuted))
	wsText(t, lang.T("模拟以品种报价单位计价；不提供货币换算或合约乘数推断。"))
	feedback := ui.NewSignal("")
	ui.Text(feedback.Get).Style(s.TextColor(k.down))
	wsActions(func() {
		ui.Button(lang.T("取消")).OnClick(close)
		ui.PrimaryButton(lang.T("保存")).Key("workspace-save-account").OnClick(func() {
			for i, field := range fields {
				n, err := wsNumber(signals[i])
				if err != nil {
					feedback.Set(field.label + ": " + err.Error())
					return
				}
				*field.value = n
			}
			cfg.Name, cfg.Currency, cfg.Timezone = name.Peek(), strings.ToUpper(strings.TrimSpace(currency.Peek())), strings.TrimSpace(zone.Peek())
			cfg.FeeMode, cfg.AllowedSymbols = strings.TrimSpace(feeMode.Peek()), wsWords(symbols.Peek())
			if len(cfg.Currency) != 3 && cfg.Currency != "USDT" && cfg.Currency != "USDC" {
				feedback.Set(lang.T("账户币种无效"))
				return
			}
			if _, err := time.LoadLocation(cfg.Timezone); err != nil || cfg.Timezone == "" {
				feedback.Set(lang.T("时区无效"))
				return
			}
			var err error
			if id == "new" {
				_, err = a.createDemoAccount(cfg)
			} else {
				err = a.editDemoAccount(id, cfg)
			}
			if err != nil {
				feedback.Set(err.Error())
				return
			}
			close()
			a.workspaceChanged(nil)
		})
	})
}
