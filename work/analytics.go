package main

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"candle/lang"
)

// Analytics, the P&L calendar, prop-firm practice and position sizing.
// Everything is computed from the durable journal's closed trades (and the
// active ledgers for prop/unrealized checks), in the account's timezone.

// ist is India Standard Time (UTC+05:30, no DST), the default session clock.
var ist = time.FixedZone("IST", 5*3600+30*60)

// Session windows in IST: Asia 05:30-12:30, London 12:30-19:00, New York
// 19:00-05:30 (crossing midnight).
const (
	sessionAsia    = "asia"
	sessionLondon  = "london"
	sessionNewYork = "newyork"
)

func sessionOfIST(ms int64) string {
	if ms <= 0 {
		return ""
	}
	t := time.UnixMilli(ms).In(ist)
	mins := t.Hour()*60 + t.Minute()
	switch {
	case mins >= 5*60+30 && mins < 12*60+30:
		return sessionAsia
	case mins >= 12*60+30 && mins < 19*60:
		return sessionLondon
	}
	return sessionNewYork
}

func sessionLabel(s string) string {
	switch s {
	case sessionAsia:
		return lang.T("亚洲时段")
	case sessionLondon:
		return lang.T("伦敦时段")
	case sessionNewYork:
		return lang.T("纽约时段")
	}
	return lang.T("全部时段")
}

// journalFilter selects trades for the journal and reports.
type journalFilter struct {
	AccountID  string
	Mode       string // "", "paper", "replay"
	From, To   int64  // Unix ms, inclusive; 0 unbounded
	Symbol     string
	Tag        string
	Session    string
	ReplayID   string
	Side       int
	Search     string
	Setup      string
	PlaybookID string
	Status     string // "", "closed", "open"
	Location   *time.Location
}

func (f journalFilter) loc() *time.Location {
	if f.Location != nil {
		return f.Location
	}
	return ist
}

func (f journalFilter) matches(tr journalTrade, a *application) bool {
	if f.AccountID != "" && f.AccountID != "all" && tr.AccountID != f.AccountID {
		return false
	}
	if f.Mode != "" && f.Mode != "all" && tr.Mode != f.Mode {
		return false
	}
	if f.Status != "" && tr.Status != f.Status {
		return false
	}
	if f.Symbol != "" && !strings.EqualFold(tr.Symbol, f.Symbol) {
		return false
	}
	if f.Tag != "" && !slices.Contains(tr.Tags, f.Tag) {
		return false
	}
	if f.Setup != "" && !strings.EqualFold(tr.Setup, f.Setup) {
		return false
	}
	if (f.Side != 0 && tr.Side != f.Side) || (f.ReplayID != "" && tr.SessionID != f.ReplayID) {
		return false
	}
	if f.Search != "" && !strings.Contains(strings.ToLower(strings.Join([]string{
		tr.ID, tr.Symbol, tr.Note, tr.Setup, strings.Join(tr.Tags, " "),
	}, " ")), strings.ToLower(f.Search)) {
		return false
	}
	if f.PlaybookID != "" && tr.PlaybookID != f.PlaybookID {
		return false
	}
	if f.Session != "" {
		if sessionOfIST(tr.EntryTime) != f.Session {
			return false
		}
	}
	at := cmp.Or(tr.ExitTime, tr.EntryTime)
	if f.From > 0 && at < f.From {
		return false
	}
	if f.To > 0 && at > f.To {
		return false
	}
	return true
}

type analyticsMetrics struct {
	Trades            int
	Wins              int
	Losses            int
	Breakeven         int
	WinRate           float64
	GrossProfit       float64
	GrossLoss         float64
	NetPnL            float64
	Fees              float64
	ProfitFactor      float64
	ProfitFactorValid bool
	AvgWin            float64
	AvgLoss           float64
	Expectancy        float64
	PayoffRatio       float64
	LargestWin        float64
	LargestLoss       float64
	MaxDrawdown       float64
	MaxDrawdownPct    float64
	LongestWinStreak  int
	LongestLossStreak int
	AvgHoldMs         int64
	TotalVolume       float64
	InitialCapital    float64
	ReturnPct         float64
	OpenTrades        int
}

type breakdownRow struct {
	Key     string
	Trades  int
	NetPnL  float64
	WinRate float64
	Wins    int
	Losses  int
	Volume  float64
	Fees    float64
}

type equityPoint struct {
	Time   int64
	Equity float64
}

type analyticsReport struct {
	Filter    journalFilter
	Currency  string
	Trades    []journalTrade // closed trades in filter, oldest first
	Open      []journalTrade
	Metrics   analyticsMetrics
	BySymbol  []breakdownRow
	BySession []breakdownRow
	BySide    []breakdownRow
	BySetup   []breakdownRow
	ByTag     []breakdownRow
	Equity    []equityPoint
}

func (a *application) accountInitial(accountID string) float64 {
	total := 0.0
	for _, acct := range a.accountList() {
		if accountID != "" && accountID != "all" && acct.ID != accountID {
			continue
		}
		start := acct.Config.StartingBalance
		if start <= 0 {
			start = acct.Ledger.Initial
		}
		if start > 0 {
			total += start
		}
	}
	if total <= 0 {
		return paperDefaultCapital
	}
	return total
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// analytics computes the report for f.
func (a *application) analytics(f journalFilter) analyticsReport {
	r := analyticsReport{Filter: f}
	if acct, ok := a.accountByID(f.AccountID); ok {
		r.Currency = acct.Config.Currency
	}
	all := a.journalFiltered(f)
	// Closed trades, oldest first, for correct equity and streaks.
	var closed []journalTrade
	for _, tr := range all {
		switch tr.Status {
		case "closed":
			closed = append(closed, tr)
		case "open":
			r.Open = append(r.Open, tr)
		}
	}
	slices.SortStableFunc(closed, func(x, y journalTrade) int {
		if c := cmp.Compare(x.ExitTime, y.ExitTime); c != 0 {
			return c
		}
		return cmp.Compare(x.EntryTime, y.EntryTime)
	})
	r.Trades = closed
	m := &r.Metrics
	m.OpenTrades = len(r.Open)
	m.InitialCapital = a.accountInitial(f.AccountID)
	for _, tr := range closed {
		m.Trades++
		m.NetPnL += tr.NetPnL
		m.Fees += tr.Fee
		m.TotalVolume += tr.Qty * cmp.Or(tr.Exit, tr.Entry)
		m.AvgHoldMs += tr.ExitTime - tr.EntryTime
		switch {
		case tr.NetPnL > 0:
			m.Wins++
			m.GrossProfit += tr.NetPnL
			m.LargestWin = max(m.LargestWin, tr.NetPnL)
		case tr.NetPnL < 0:
			m.Losses++
			m.GrossLoss += -tr.NetPnL
			m.LargestLoss = min(m.LargestLoss, tr.NetPnL)
		default:
			m.Breakeven++
		}
	}
	if m.Trades > 0 {
		m.WinRate = float64(m.Wins) / float64(m.Trades) * 100
		m.AvgHoldMs /= int64(m.Trades)
	}
	if m.Wins > 0 {
		m.AvgWin = m.GrossProfit / float64(m.Wins)
	}
	if m.Losses > 0 {
		m.AvgLoss = m.GrossLoss / float64(m.Losses)
	}
	if m.Losses > 0 {
		m.ProfitFactor = m.GrossProfit / m.GrossLoss
		m.ProfitFactorValid = true
	}
	if m.AvgLoss > 0 {
		m.PayoffRatio = m.AvgWin / m.AvgLoss
	}
	m.Expectancy = m.NetPnL / float64(max(m.Trades, 1))
	if m.InitialCapital > 0 {
		m.ReturnPct = m.NetPnL / m.InitialCapital * 100
	}
	// Equity curve and drawdown from the initial capital.
	equity := m.InitialCapital
	peak := equity
	winStreak, lossStreak := 0, 0
	r.Equity = append(r.Equity, equityPoint{Equity: equity})
	for _, tr := range closed {
		equity += tr.NetPnL
		r.Equity = append(r.Equity, equityPoint{Time: tr.ExitTime, Equity: equity})
		if equity > peak {
			peak = equity
		}
		dd := peak - equity
		if dd > m.MaxDrawdown {
			m.MaxDrawdown = dd
		}
		if peak > 0 && dd/peak*100 > m.MaxDrawdownPct {
			m.MaxDrawdownPct = dd / peak * 100
		}
		switch {
		case tr.NetPnL > 0:
			winStreak++
			lossStreak = 0
			m.LongestWinStreak = max(m.LongestWinStreak, winStreak)
		case tr.NetPnL < 0:
			lossStreak++
			winStreak = 0
			m.LongestLossStreak = max(m.LongestLossStreak, lossStreak)
		default:
			winStreak, lossStreak = 0, 0
		}
	}
	// Breakdowns.
	group := func(key func(journalTrade) string) []breakdownRow {
		by := map[string]*breakdownRow{}
		for _, tr := range closed {
			k := key(tr)
			if k == "" {
				k = lang.T("未分类")
			}
			row := by[k]
			if row == nil {
				row = &breakdownRow{Key: k}
				by[k] = row
			}
			row.Trades++
			row.NetPnL += tr.NetPnL
			row.Volume += tr.Qty * cmp.Or(tr.Exit, tr.Entry)
			row.Fees += tr.Fee
			if tr.NetPnL > 0 {
				row.Wins++
			} else if tr.NetPnL < 0 {
				row.Losses++
			}
		}
		out := make([]breakdownRow, 0, len(by))
		for _, row := range by {
			if row.Trades > 0 {
				row.WinRate = float64(row.Wins) / float64(row.Trades) * 100
			}
			out = append(out, *row)
		}
		slices.SortFunc(out, func(x, y breakdownRow) int {
			if c := cmp.Compare(y.NetPnL, x.NetPnL); c != 0 {
				return c
			}
			return cmp.Compare(x.Key, y.Key)
		})
		return out
	}
	r.BySymbol = group(func(tr journalTrade) string { return tr.Symbol })
	r.BySession = group(func(tr journalTrade) string { return sessionOfIST(tr.EntryTime) })
	r.BySide = group(func(tr journalTrade) string { return sideName(tr.Side) })
	r.BySetup = group(func(tr journalTrade) string { return tr.Setup })
	r.ByTag = group(func(tr journalTrade) string {
		if len(tr.Tags) == 0 {
			return ""
		}
		return strings.Join(tr.Tags, ", ")
	})
	return r
}

func moneyText(v float64) string {
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	} else if v > 0 {
		sign = "+"
	}
	return lang.Signed(sign + commaFloat(v, 2))
}

func commaFloat(v float64, digits int) string {
	s := strconv.FormatFloat(v, 'f', digits, 64)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if digits > 0 {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func formatPct(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) + "%" }

// ---- P&L calendar ----

type calendarDay struct {
	Date    string
	Day     int
	InMonth bool
	NetPnL  float64
	Trades  int
	Wins    int
	Losses  int
	Fees    float64
}

type calendarWeek struct {
	Days    []calendarDay
	NetPnL  float64
	Trades  int
	WeekNum int
}

type calendarData struct {
	Year   int
	Month  time.Month
	Loc    *time.Location
	Weeks  []calendarWeek
	Days   map[string]calendarDay
	Total  float64
	Trades int
}

// pnlCalendar lays out a month of daily net P&L from journalTrades already
// filtered by closed status and filter. Dates use loc.
func pnlCalendar(trades []journalTrade, f journalFilter, year int, month time.Month, loc *time.Location) calendarData {
	if loc == nil {
		loc = f.loc()
	}
	cd := calendarData{Year: year, Month: month, Loc: loc, Days: map[string]calendarDay{}}
	first := time.Date(year, month, 1, 0, 0, 0, 0, loc)
	start := first
	for start.Weekday() != time.Sunday {
		start = start.AddDate(0, 0, -1)
	}
	next := first.AddDate(0, 1, 0)
	end := next
	for end.Weekday() != time.Sunday {
		end = end.AddDate(0, 0, 1)
	}
	// Aggregate trades by local exit date.
	byDay := map[string]*calendarDay{}
	for _, tr := range trades {
		if tr.Status != "closed" || tr.ExitTime <= 0 || !f.matches(tr, nil) {
			continue
		}
		t := time.UnixMilli(tr.ExitTime).In(loc)
		key := t.Format(time.DateOnly)
		d := byDay[key]
		if d == nil {
			d = &calendarDay{Date: key}
			byDay[key] = d
		}
		d.NetPnL += tr.NetPnL
		d.Trades++
		d.Fees += tr.Fee
		if tr.NetPnL > 0 {
			d.Wins++
		} else if tr.NetPnL < 0 {
			d.Losses++
		}
	}
	week := calendarWeek{}
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		key := d.Format(time.DateOnly)
		cell := calendarDay{Date: key, Day: d.Day(), InMonth: d.Year() == year && d.Month() == month}
		if src := byDay[key]; src != nil {
			cell.NetPnL, cell.Trades, cell.Wins, cell.Losses, cell.Fees = src.NetPnL, src.Trades, src.Wins, src.Losses, src.Fees
		}
		if cell.InMonth {
			cd.Total += cell.NetPnL
			cd.Trades += cell.Trades
		}
		cd.Days[key] = cell
		week.Days = append(week.Days, cell)
		week.NetPnL += cell.NetPnL
		week.Trades += cell.Trades
		if len(week.Days) == 7 {
			_, week.WeekNum = d.ISOWeek()
			cd.Weeks = append(cd.Weeks, week)
			week = calendarWeek{}
		}
	}
	for key, day := range byDay {
		if _, ok := cd.Days[key]; !ok {
			cd.Days[key] = *day
		}
	}
	return cd
}

// ---- Prop-firm practice simulator ----

type propViolation struct {
	Rule     string  `json:",omitempty"`
	Severity string  `json:",omitempty"` // "warning" or "breach"
	Message  string  `json:",omitempty"`
	Actual   float64 `json:",omitempty"`
	Limit    float64 `json:",omitempty"`
	Time     int64   `json:",omitempty"`
}

type propResult struct {
	Initial        float64
	Equity         float64
	Balance        float64
	Unrealized     float64
	PeakEquity     float64
	ProfitPct      float64
	ProfitTarget   float64
	TargetReached  bool
	DailyPnL       float64
	DailyLoss      float64
	DailyLimit     float64
	MaxLoss        float64
	Floor          float64
	DrawdownType   string
	TradingDays    int
	MinTradingDays int
	BestDayProfit  float64
	ConsistencyPct float64
	MaxRiskPct     float64
	Violations     []propViolation
	Breached       bool
	Passed         bool
	ComputedAt     int64
}

// evaluateProp checks an account's local ledger and journal trades against
// its practice rules at now. It never blocks live trading; the caller
// decides whether a "warning" or "breach" severity is shown or enforced.
func evaluateProp(rules propRules, acct demoAccount, trades []journalTrade, now time.Time) propResult {
	loc := time.UTC
	if rules.Timezone != "" {
		if l, err := time.LoadLocation(rules.Timezone); err == nil {
			loc = l
		}
	} else if rules.Timezone == "" {
		loc = acct.Config.loc()
	}
	ledger := acct.Ledger
	eq, unr := ledger.Cash, 0.0
	for _, p := range ledger.Positions {
		m, ok := ledger.Marks[p.Symbol]
		if !ok || !validPrice(m) {
			m = p.Entry
		}
		unr += p.gain(m)
	}
	eq += unr
	res := propResult{Equity: eq, Balance: ledger.Cash, Unrealized: unr, ComputedAt: now.UnixMilli(),
		PeakEquity: max(ledger.PeakEquity, eq), DrawdownType: cmp.Or(rules.DrawdownType, "static")}
	initial := rules.InitialBalance
	if initial <= 0 {
		initial = acct.Config.StartingBalance
	}
	if initial <= 0 {
		initial = cmp.Or(ledger.Initial, paperDefaultCapital)
	}
	res.Initial = initial
	if initial > 0 {
		res.ProfitPct = (eq - initial) / initial * 100
	}
	basisEquity := eq
	if !rules.IncludeUnrealized {
		basisEquity = ledger.Cash
	}
	// Trades of the current ledger/account for the rules window.
	var closed []journalTrade
	for _, tr := range trades {
		if tr.AccountID != acct.ID || tr.Status != "closed" || tr.ExitTime <= 0 || tr.ExitTime > now.UnixMilli() ||
			(ledger.LedgerID != "" && tr.LedgerID != ledger.LedgerID) {
			continue
		}
		closed = append(closed, tr)
	}
	orderDayKey := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format(time.DateOnly) }
	nowDay := now.In(loc).Format(time.DateOnly)
	// Trading days and daily buckets.
	dayPnL := map[string]float64{}
	for _, tr := range closed {
		d := orderDayKey(tr.ExitTime)
		dayPnL[d] += tr.NetPnL
	}
	res.TradingDays = len(dayPnL)
	res.MinTradingDays = rules.MinTradingDays
	// Today's PnL includes unrealized when requested.
	today := dayPnL[nowDay]
	if rules.IncludeUnrealized {
		today += unr
	}
	res.DailyPnL = today
	if today < 0 {
		res.DailyLoss = -today
	}
	if rules.MaxDailyLossPct > 0 {
		res.DailyLimit = initial * rules.MaxDailyLossPct / 100
		if res.DailyLoss >= res.DailyLimit && res.DailyLimit > 0 {
			addPropViolation(&res, rules.WarningOnly, "daily_loss", res.DailyLoss, res.DailyLimit, now.UnixMilli(),
				lang.F("单日亏损 %s 达到上限 %s", moneyText(res.DailyLoss), moneyText(res.DailyLimit)))
		}
	}
	// Max total loss: static floor from initial, trailing from peak equity.
	totalLimit := initial * rules.MaxTotalLossPct / 100
	if rules.MaxTotalLossPct > 0 {
		if res.DrawdownType == "trailing" {
			res.Floor = res.PeakEquity - totalLimit
		} else {
			res.Floor = initial - totalLimit
		}
		if basisEquity <= res.Floor {
			addPropViolation(&res, rules.WarningOnly, "max_loss", res.Floor-basisEquity, totalLimit, now.UnixMilli(),
				lang.F("账户权益 %s 触及最大亏损底线 %s", moneyText(basisEquity), moneyText(res.Floor)))
		}
		res.MaxLoss = max(res.MaxLoss, max(0, initial-res.PeakEquity))
	}
	// Profit target.
	if rules.ProfitTargetPct > 0 {
		res.ProfitTarget = initial * rules.ProfitTargetPct / 100
		if eq-initial >= res.ProfitTarget && res.ProfitTarget > 0 {
			res.TargetReached = true
		}
	}
	// Consistency: best winning day / total net profit.
	for _, v := range dayPnL {
		if v > res.BestDayProfit {
			res.BestDayProfit = v
		}
	}
	totalNet := 0.0
	for _, v := range dayPnL {
		totalNet += v
	}
	if totalNet > 0 && rules.ConsistencyPct > 0 {
		res.ConsistencyPct = res.BestDayProfit / totalNet * 100
		if res.ConsistencyPct > rules.ConsistencyPct {
			addPropViolation(&res, rules.WarningOnly, "consistency", res.ConsistencyPct, rules.ConsistencyPct, now.UnixMilli(),
				lang.F("最佳单日盈利占比 %s 超过一致性上限 %s", formatPct(res.ConsistencyPct), formatPct(rules.ConsistencyPct)))
		}
	}
	// Current open-position risk.
	if rules.MaxRiskPct > 0 {
		risk := 0.0
		for _, p := range ledger.Positions {
			m, ok := ledger.Marks[p.Symbol]
			if !ok || !validPrice(m) {
				m = p.Entry
			}
			stopRisk := p.Qty * math.Abs(m-p.Entry)
			if p.SL > 0 {
				stopRisk = p.Qty * math.Abs(p.Entry-p.SL)
			}
			risk += stopRisk
		}
		if eq > 0 {
			res.MaxRiskPct = risk / eq * 100
		}
		if res.MaxRiskPct > rules.MaxRiskPct {
			addPropViolation(&res, rules.WarningOnly, "max_risk", res.MaxRiskPct, rules.MaxRiskPct, now.UnixMilli(),
				lang.F("当前持仓风险 %s 超过单笔上限 %s", formatPct(res.MaxRiskPct), formatPct(rules.MaxRiskPct)))
		}
	}
	if rules.MinTradingDays > 0 && res.TradingDays < rules.MinTradingDays {
		res.Violations = append(res.Violations, propViolation{Rule: "min_days", Severity: "info",
			Message: lang.F("已交易 %d 天，目标至少 %d 天", res.TradingDays, rules.MinTradingDays),
			Actual:  float64(res.TradingDays), Limit: float64(rules.MinTradingDays)})
	}
	res.Passed = res.TargetReached && !res.Breached && (rules.MinTradingDays == 0 || res.TradingDays >= rules.MinTradingDays)
	return res
}

func addPropViolation(res *propResult, warningOnly bool, rule string, actual, limit float64, at int64, msg string) {
	sev := "breach"
	if warningOnly {
		sev = "warning"
	} else {
		res.Breached = true
	}
	res.Violations = append(res.Violations, propViolation{Rule: rule, Severity: sev, Message: msg, Actual: actual, Limit: limit, Time: at})
}

// ---- Position sizing calculator ----

type sizingInput struct {
	Balance     float64
	RiskPct     float64
	Entry       float64
	Stop        float64
	Target      float64
	Leverage    float64
	FeeRate     float64
	FeePerUnit  float64
	SlippageBps float64
	LotSize     float64
	Side        int
}

type sizingResult struct {
	Err          string
	RiskAmount   float64
	RiskPerUnit  float64
	Qty          float64
	QtyRounded   float64
	Notional     float64
	Margin       float64
	RewardAmount float64
	RewardRisk   float64
	FeeEstimate  float64
	SlipEstimate float64
	StopDistance float64
	TargetDist   float64
	UsedRiskPct  float64
}

func calcPositionSize(in sizingInput) sizingResult {
	var res sizingResult
	if !(in.Balance > 0) || math.IsNaN(in.Balance) || math.IsInf(in.Balance, 0) {
		res.Err = lang.T("资金必须是正数")
		return res
	}
	if !(in.RiskPct > 0) || in.RiskPct > 100 || math.IsNaN(in.RiskPct) {
		res.Err = lang.T("风险比例需在 0 到 100 之间")
		return res
	}
	if !validPrice(in.Entry) || !validPrice(in.Stop) {
		res.Err = lang.T("入场价和止损价必须大于 0")
		return res
	}
	side := in.Side
	if side == 0 {
		side = 1
	}
	if in.Entry == in.Stop {
		res.Err = lang.T("止损价不能等于入场价")
		return res
	}
	if side > 0 && in.Stop > in.Entry || side < 0 && in.Stop < in.Entry {
		res.Err = lang.T("止损方向与持仓方向不符")
		return res
	}
	if in.Leverage <= 0 || math.IsNaN(in.Leverage) {
		in.Leverage = 1
	}
	if in.Target > 0 {
		if side > 0 && in.Target <= in.Entry || side < 0 && in.Target >= in.Entry {
			res.Err = lang.T("止盈方向与持仓方向不符")
			return res
		}
	}
	res.RiskAmount = in.Balance * in.RiskPct / 100
	res.StopDistance = math.Abs(in.Entry - in.Stop)
	if !finite(in.Leverage) || !finite(in.FeeRate) || !finite(in.FeePerUnit) ||
		!finite(in.SlippageBps) || !finite(in.LotSize) || !finite(in.Target) ||
		min(in.FeeRate, in.FeePerUnit, in.SlippageBps, in.LotSize, in.Target) < 0 {
		res.Err = lang.T("请输入有效数字")
		return res
	}
	feePerUnit := (in.Entry+in.Stop)*in.FeeRate + 2*in.FeePerUnit
	slipPerUnit := (in.Entry + in.Stop) * in.SlippageBps / 10000
	res.RiskPerUnit = res.StopDistance + feePerUnit + slipPerUnit
	if res.RiskPerUnit <= 0 {
		res.Err = lang.T("止损距离太小")
		return res
	}
	res.Qty = res.RiskAmount / res.RiskPerUnit
	// Buying-power/margin cap.
	maxNotional := in.Balance * in.Leverage
	if res.Qty*in.Entry > maxNotional {
		res.Qty = maxNotional / in.Entry
	}
	if in.LotSize > 0 {
		res.QtyRounded = math.Floor(res.Qty/in.LotSize) * in.LotSize
	} else {
		res.QtyRounded = res.Qty
	}
	res.Notional = res.QtyRounded * in.Entry
	res.Margin = res.Notional / in.Leverage
	res.FeeEstimate = res.QtyRounded * feePerUnit
	res.SlipEstimate = res.QtyRounded * slipPerUnit
	if res.QtyRounded > 0 {
		res.UsedRiskPct = res.QtyRounded * res.RiskPerUnit / in.Balance * 100
	}
	if in.Target > 0 {
		res.TargetDist = math.Abs(in.Target - in.Entry)
		res.RewardAmount = res.QtyRounded * res.TargetDist
		if res.StopDistance > 0 {
			res.RewardRisk = res.TargetDist / res.StopDistance
		}
	}
	return res
}

// ---- Exports ----

// csvSafe guards spreadsheet formula injection: text cells that begin with
// a formula trigger are prefixed with an apostrophe.
func csvSafe(s string) string {
	s = strings.TrimPrefix(s, "\ufeff")
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func csvField(s string) string {
	s = csvSafe(s)
	if strings.ContainsAny(s, ",\"\r\n") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func csvLine(vals ...string) string {
	for i := range vals {
		vals[i] = csvField(vals[i])
	}
	return strings.Join(vals, ",") + "\n"
}

func num(v float64) string { return strconv.FormatFloat(round2(v), 'f', -1, 64) }

func analyticsCSV(r analyticsReport) []byte {
	var b bytes.Buffer
	for _, row := range reportMetadata(r) {
		b.WriteString(csvLine(row[0], row[1]))
	}
	b.WriteByte('\n')
	b.WriteString(csvLine(lang.T("指标"), lang.T("数值")))
	m := r.Metrics
	rows := [][2]string{
		{lang.T("交易数"), strconv.Itoa(m.Trades)},
		{lang.T("胜率"), metricText(m.Trades > 0, m.WinRate)},
		{lang.T("净利润"), num(m.NetPnL)},
		{lang.T("毛利"), num(m.GrossProfit)},
		{lang.T("毛损"), num(m.GrossLoss)},
		{lang.T("手续费"), num(m.Fees)},
		{lang.T("盈利因子"), profitFactorText(m)},
		{lang.T("最大回撤"), num(m.MaxDrawdown)},
		{lang.T("最大回撤比例"), num(m.MaxDrawdownPct)},
	}
	for _, row := range rows {
		b.WriteString(csvLine(row[0], row[1]))
	}
	b.WriteString("\n")
	b.WriteString(csvLine(lang.T("ID"), lang.T("账户"), lang.T("模式"), lang.T("品种"), lang.T("方向"), lang.T("数量"),
		lang.T("入场价"), lang.T("出场价"), lang.T("手续费"), lang.T("净盈亏"), lang.T("收益率"), lang.T("入场时间"), lang.T("出场时间"),
		lang.T("出场原因"), lang.T("标签"), lang.T("策略"), lang.T("备注")))
	loc := r.Filter.loc()
	for _, tr := range r.Trades {
		b.WriteString(csvLine(tr.ID, tr.AccountID, tr.Mode, tr.Symbol, sideName(tr.Side),
			wsDecimal(tr.Qty), wsDecimal(tr.Entry), wsDecimal(tr.Exit), num(tr.Fee), num(tr.NetPnL), num(tr.ReturnPct),
			time.UnixMilli(tr.EntryTime).In(loc).Format("2006-01-02 15:04"), time.UnixMilli(tr.ExitTime).In(loc).Format("2006-01-02 15:04"),
			tr.ExitReason, strings.Join(tr.Tags, "; "), tr.Setup, tr.Note))
	}
	return b.Bytes()
}

func metricText(ok bool, v float64) string {
	if !ok {
		return lang.T("不可用")
	}
	return num(v)
}

func profitFactorText(m analyticsMetrics) string {
	if !m.ProfitFactorValid && m.GrossProfit > 0 {
		return "∞"
	}
	return metricText(m.ProfitFactorValid, m.ProfitFactor)
}

func reportMetadata(r analyticsReport) [][2]string {
	return [][2]string{
		{lang.T("账户"), r.Filter.AccountID}, {lang.T("账户币种"), r.Currency},
		{lang.T("时区"), r.Filter.loc().String()}, {lang.T("模式"), cmp.Or(r.Filter.Mode, lang.T("全部模式"))},
		{lang.T("回放会话 ID"), r.Filter.ReplayID}, {lang.T("品种"), r.Filter.Symbol}, {lang.T("标签"), r.Filter.Tag},
		{lang.T("开始日期"), wsDateField(r.Filter.From, r.Filter.loc())}, {lang.T("结束日期"), wsDateField(r.Filter.To, r.Filter.loc())},
	}
}

func analyticsSheet(r analyticsReport) []xlsxSheet {
	m := r.Metrics
	var summary [][]any
	for _, row := range reportMetadata(r) {
		summary = append(summary, []any{row[0], row[1]})
	}
	summary = append(summary, []any{lang.T("指标"), lang.T("数值")})
	var rate, factor any = metricText(false, 0), profitFactorText(m)
	if m.Trades > 0 {
		rate = round2(m.WinRate)
	}
	if m.ProfitFactorValid {
		factor = round2(m.ProfitFactor)
	}
	summary = append(summary,
		[]any{lang.T("交易数"), float64(m.Trades)},
		[]any{lang.T("胜率"), rate},
		[]any{lang.T("净利润"), round2(m.NetPnL)},
		[]any{lang.T("毛利"), round2(m.GrossProfit)},
		[]any{lang.T("毛损"), round2(m.GrossLoss)},
		[]any{lang.T("手续费"), round2(m.Fees)},
		[]any{lang.T("盈利因子"), factor},
		[]any{lang.T("最大回撤"), round2(m.MaxDrawdown)},
		[]any{lang.T("最大回撤比例"), round2(m.MaxDrawdownPct)},
	)
	trades := [][]any{{lang.T("ID"), lang.T("账户"), lang.T("模式"), lang.T("品种"), lang.T("方向"), lang.T("数量"),
		lang.T("入场价"), lang.T("出场价"), lang.T("手续费"), lang.T("净盈亏"), lang.T("收益率"), lang.T("入场时间"), lang.T("出场时间"),
		lang.T("出场原因"), lang.T("标签"), lang.T("策略"), lang.T("备注")}}
	loc := r.Filter.loc()
	for _, tr := range r.Trades {
		trades = append(trades, []any{tr.ID, tr.AccountID, tr.Mode, tr.Symbol, sideName(tr.Side), tr.Qty, tr.Entry, tr.Exit,
			round2(tr.Fee), round2(tr.NetPnL), round2(tr.ReturnPct),
			xlsxTime(tr.EntryTime, loc), xlsxTime(tr.ExitTime, loc), tr.ExitReason, strings.Join(tr.Tags, "; "), tr.Setup, tr.Note})
	}
	daily := [][]any{{lang.T("日期"), lang.T("净利润"), lang.T("交易数")}}
	byDay := map[string]*breakdownRow{}
	for _, tr := range r.Trades {
		k := time.UnixMilli(tr.ExitTime).In(loc).Format(time.DateOnly)
		row := byDay[k]
		if row == nil {
			row = &breakdownRow{Key: k}
			byDay[k] = row
		}
		row.NetPnL += tr.NetPnL
		row.Trades++
	}
	days := make([]string, 0, len(byDay))
	for k := range byDay {
		days = append(days, k)
	}
	slices.Sort(days)
	for _, k := range days {
		row := byDay[k]
		daily = append(daily, []any{k, round2(row.NetPnL), float64(row.Trades)})
	}
	return []xlsxSheet{{Name: "Summary", Rows: summary}, {Name: "Trades", Rows: trades}, {Name: "Daily", Rows: daily}}
}

func analyticsXLSX(r analyticsReport) ([]byte, error) { return buildXLSX(analyticsSheet(r)) }

func analyticsPDF(r analyticsReport) []byte {
	m := r.Metrics
	winRate, factor := "N/A", "N/A"
	if m.Trades > 0 {
		winRate = formatPct(m.WinRate)
	}
	if m.ProfitFactorValid {
		factor = num(m.ProfitFactor)
	} else if m.GrossProfit > 0 {
		factor = "Infinity"
	}
	loc := r.Filter.loc()
	header := []string{
		"OpenBar Analytics Report",
		fmt.Sprintf("Account: %s   Currency: %s   Time zone: %s", r.Filter.AccountID, r.Currency, loc),
		fmt.Sprintf("Mode: %s   From: %s   To: %s", cmp.Or(r.Filter.Mode, "All"), wsDateField(r.Filter.From, loc), wsDateField(r.Filter.To, loc)),
		fmt.Sprintf("Trades: %d", m.Trades),
		fmt.Sprintf("Wins: %d  Losses: %d  Breakeven: %d", m.Wins, m.Losses, m.Breakeven),
		"Win rate: " + winRate,
		fmt.Sprintf("Net PnL: %.2f", round2(m.NetPnL)),
		fmt.Sprintf("Gross profit: %.2f  Gross loss: %.2f", round2(m.GrossProfit), round2(m.GrossLoss)),
		fmt.Sprintf("Fees: %.2f", round2(m.Fees)),
		"Profit factor: " + factor,
		fmt.Sprintf("Max drawdown: %.2f (%.2f%%)", round2(m.MaxDrawdown), round2(m.MaxDrawdownPct)),
		"",
		"Closed at, Symbol, Side, Qty, Entry, Exit, Fees, Net P&L",
	}
	const rowsPerPage = 38
	pages := max(1, (len(r.Trades)+rowsPerPage-1)/rowsPerPage)
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	writeObj := func(body string) {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", len(offsets)-1, body)
	}
	writeObj("<< /Type /Catalog /Pages 2 0 R >>")
	var kids strings.Builder
	for i := range pages {
		fmt.Fprintf(&kids, "%d 0 R ", 4+2*i)
	}
	writeObj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages))
	writeObj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i := range pages {
		writeObj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		var stream strings.Builder
		stream.WriteString("BT\n/F1 9 Tf\n")
		y := 760
		line := func(text string) {
			fmt.Fprintf(&stream, "1 0 0 1 40 %d Tm (%s) Tj\n", y, pdfEscape(text))
			y -= 14
		}
		for _, text := range header {
			line(text)
		}
		for _, tr := range r.Trades[i*rowsPerPage : min((i+1)*rowsPerPage, len(r.Trades))] {
			line(fmt.Sprintf("%s, %s, %s, %.6g, %.6g, %.6g, %.2f, %.2f",
				time.UnixMilli(tr.ExitTime).In(loc).Format("2006-01-02 15:04"), tr.Symbol, sideName(tr.Side), tr.Qty, tr.Entry, tr.Exit, tr.Fee, tr.NetPnL))
		}
		y = 38
		line(fmt.Sprintf("%d / %d", i+1, pages))
		stream.WriteString("ET\n")
		writeObj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", stream.Len(), stream.String()))
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, off := range offsets[1:] {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return pdf.Bytes()
}

func pdfEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r > 126 {
			b.WriteByte('?')
		} else if r == '(' || r == ')' || r == '\\' {
			b.WriteByte('\\')
			b.WriteRune(r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
