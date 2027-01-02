package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"candle/lang"
	"candle/market"
)

// Local demo accounts. Each account owns a named portfolio: a live paper
// ledger (the account traded on the chart) and separate historical replay
// ledgers kept by session. The settings file keeps the book beside the active
// ledger (set.Paper.Acct) so files written by older builds still load and the
// active account is mirrored on every save.

const (
	demoBookVersion = 1
	legacyAccountID = "demo-legacy"
)

// demoConfig is what an account is created with and what safe edits change.
// Execution costs are mirrored onto the ledger when the account is selected
// or edited, so an edit never re-prices a fill that already happened.
type demoConfig struct {
	Name            string    `json:",omitempty"`
	Currency        string    `json:",omitempty"`
	StartingBalance float64   `json:",omitempty"`
	Leverage        float64   `json:",omitempty"`
	OrderSize       float64   `json:",omitempty"` // share of buying power per order, 0 for the app's choice
	FeeMode         string    `json:",omitempty"` // "", "percent", "perlot", "zero"
	FeeRate         float64   `json:",omitempty"` // fraction per side when FeeMode is percent / empty
	FeePerLot       float64   `json:",omitempty"`
	LotSize         float64   `json:",omitempty"`
	SlippageBps     float64   `json:",omitempty"`
	SpreadBps       float64   `json:",omitempty"`
	AllowedSymbols  []string  `json:",omitempty"`
	Timezone        string    `json:",omitempty"`
	Risk            propRules `json:",omitzero"`
}

// propRules are an optional local practice simulator attached to an account.
// They never place or block live venue orders; they evaluate the local demo
// account's results against the configured thresholds.
type propRules struct {
	Enabled           bool    `json:",omitempty"`
	InitialBalance    float64 `json:",omitempty"` // 0 uses the account's starting balance
	ProfitTargetPct   float64 `json:",omitempty"`
	MaxDailyLossPct   float64 `json:",omitempty"`
	MaxTotalLossPct   float64 `json:",omitempty"`
	DrawdownType      string  `json:",omitempty"` // "static" or "trailing"
	IncludeUnrealized bool    `json:",omitempty"`
	MinTradingDays    int     `json:",omitempty"`
	ConsistencyPct    float64 `json:",omitempty"`
	MaxRiskPct        float64 `json:",omitempty"`
	Timezone          string  `json:",omitempty"`
	WarningOnly       bool    `json:",omitempty"`
}

// demoPeriod is a closed period of an account kept for history: a reset or
// the ledger as it was archived. Journal annotations key on stable trade IDs
// and are never removed by a reset.
type demoPeriod struct {
	ID        string       `json:",omitempty"`
	AccountID string       `json:",omitempty"`
	Label     string       `json:",omitempty"`
	Reason    string       `json:",omitempty"`
	From      int64        `json:",omitempty"`
	To        int64        `json:",omitempty"`
	Ledger    paperAccount `json:",omitzero"`
}

// replaySession is one historical replay portfolio of a demo account. It is
// kept apart from the live paper ledger: the two balances are never merged.
type replaySession struct {
	ID            string       `json:",omitempty"`
	AccountID     string       `json:",omitempty"`
	Symbol        string       `json:",omitempty"`
	Interval      string       `json:",omitempty"`
	CreatedAt     int64        `json:",omitempty"`
	UpdatedAt     int64        `json:",omitempty"`
	Cursor        int64        `json:",omitempty"` // newest bar shown, Unix ms
	StartBalance  float64      `json:",omitempty"`
	Status        string       `json:",omitempty"` // "active", "ended"
	Sim           paperAccount `json:",omitzero"`
	Step          string       `json:",omitempty"`
	Seen          []market.Bar `json:",omitempty"` // already revealed sub-bars of the cursor candle
	TradedThrough int64        `json:",omitempty"`
}

// demoAccount is a local account: its configuration, current ledger and the
// historical periods and replay sessions that belong to it.
type demoAccount struct {
	ID         string          `json:",omitempty"`
	Config     demoConfig      `json:",omitzero"`
	Archived   bool            `json:",omitempty"`
	ArchivedAt int64           `json:",omitempty"`
	CreatedAt  int64           `json:",omitempty"`
	UpdatedAt  int64           `json:",omitempty"`
	Ledger     paperAccount    `json:",omitzero"`
	Periods    []demoPeriod    `json:",omitempty"`
	Replays    []replaySession `json:",omitempty"`
}

// accountBook is the persistent list of local demo accounts.
type accountBook struct {
	Version  int           `json:",omitempty"`
	ActiveID string        `json:",omitempty"`
	Accounts []demoAccount `json:",omitempty"`
}

func (b *accountBook) account(id string) *demoAccount {
	for i := range b.Accounts {
		if b.Accounts[i].ID == id {
			return &b.Accounts[i]
		}
	}
	return nil
}

func (b *accountBook) active() *demoAccount {
	if a := b.account(b.ActiveID); a != nil && !a.Archived {
		return a
	}
	for i := range b.Accounts {
		if !b.Accounts[i].Archived {
			b.ActiveID = b.Accounts[i].ID
			return &b.Accounts[i]
		}
	}
	return nil
}

func normalizeCurrency(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return "USD"
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return "USD"
		}
	}
	if len(s) > 5 {
		s = s[:5]
	}
	return s
}

// loc is the account's reporting timezone, UTC when unknown.
func (c demoConfig) loc() *time.Location {
	if c.Timezone != "" {
		if l, err := time.LoadLocation(c.Timezone); err == nil {
			return l
		}
	}
	return time.UTC
}

func (r propRules) validate() error {
	check := func(name string, v float64, lo, hi float64) error {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < lo || v > hi {
			return fmt.Errorf("%s: %s", name, lang.T("数值超出范围"))
		}
		return nil
	}
	if err := check(lang.T("初始资金"), r.InitialBalance, 0, 1e12); err != nil {
		return err
	}
	if r.ProfitTargetPct != 0 {
		if err := check(lang.T("盈利目标"), r.ProfitTargetPct, 0, 100000); err != nil {
			return err
		}
	}
	if err := check(lang.T("单日最大亏损"), r.MaxDailyLossPct, 0, 100); err != nil {
		return err
	}
	if err := check(lang.T("总最大亏损"), r.MaxTotalLossPct, 0, 100); err != nil {
		return err
	}
	if err := check(lang.T("一致性上限"), r.ConsistencyPct, 0, 100); err != nil {
		return err
	}
	if err := check(lang.T("单笔最大风险"), r.MaxRiskPct, 0, 100); err != nil {
		return err
	}
	if r.MinTradingDays < 0 || r.MinTradingDays > 10000 {
		return errors.New(lang.T("最少交易日超出范围"))
	}
	switch r.DrawdownType {
	case "", "static", "trailing":
	default:
		return errors.New(lang.T("回撤类型无效"))
	}
	if r.Timezone != "" {
		if _, err := time.LoadLocation(r.Timezone); err != nil {
			return errors.New(lang.T("时区无效"))
		}
	}
	return nil
}

func (c demoConfig) validate() error {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return errors.New(lang.T("账户名称不能为空"))
	}
	if len([]rune(name)) > 60 {
		return errors.New(lang.T("账户名称太长"))
	}
	if math.IsNaN(c.StartingBalance) || math.IsInf(c.StartingBalance, 0) || c.StartingBalance <= 0 || c.StartingBalance > 1e12 {
		return errors.New(lang.T("初始资金要是正数"))
	}
	if !slices.Contains(paperLeverages, c.Leverage) {
		return errors.New(lang.T("杠杆无效"))
	}
	if !finite(c.OrderSize) || c.OrderSize < 0 || c.OrderSize > 1 {
		return errors.New(lang.T("下单比例需在 0 到 1 之间"))
	}
	switch c.FeeMode {
	case "", "percent":
		if c.FeeRate < 0 || c.FeeRate > 0.1 || math.IsNaN(c.FeeRate) {
			return errors.New(lang.T("手续费率超出范围"))
		}
	case "perlot":
		if c.FeePerLot < 0 || c.LotSize <= 0 || !finite(c.FeePerLot) || !finite(c.LotSize) {
			return errors.New(lang.T("每手手续费与每手数量必须有效"))
		}
	case "zero":
	default:
		return errors.New(lang.T("手续费模式无效"))
	}
	if c.SlippageBps < 0 || c.SlippageBps > 1000 || math.IsNaN(c.SlippageBps) {
		return errors.New(lang.T("滑点超出范围"))
	}
	if c.SpreadBps < 0 || c.SpreadBps > 1000 || math.IsNaN(c.SpreadBps) {
		return errors.New(lang.T("点差超出范围"))
	}
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return errors.New(lang.T("时区无效"))
		}
	}
	for _, s := range c.AllowedSymbols {
		s = strings.TrimSpace(s)
		if s == "" || len(s) > 40 || strings.ContainsAny(s, "\\/\x00") {
			return errors.New(lang.T("允许的品种列表无效"))
		}
	}
	return c.Risk.validate()
}

// sanitized returns cfg with canonical defaults and trimmed lists.
func (c demoConfig) sanitized() demoConfig {
	c.Name = strings.TrimSpace(c.Name)
	c.Currency = normalizeCurrency(c.Currency)
	c.FeeMode = strings.ToLower(strings.TrimSpace(c.FeeMode))
	c.Timezone = strings.TrimSpace(c.Timezone)
	if c.Timezone == "" {
		c.Timezone = "UTC"
	}
	if s, err := time.LoadLocation(c.Timezone); err != nil {
		_ = s
		c.Timezone = "UTC"
	}
	c.Risk.Timezone = strings.TrimSpace(c.Risk.Timezone)
	if c.Risk.Timezone == "" {
		c.Risk.Timezone = c.Timezone
	}
	if p, err := time.LoadLocation(c.Risk.Timezone); err != nil {
		_ = p
		c.Risk.Timezone = c.Timezone
	}
	c.Risk.DrawdownType = strings.ToLower(strings.TrimSpace(c.Risk.DrawdownType))
	if c.Risk.DrawdownType == "" {
		c.Risk.DrawdownType = "static"
	}
	var syms []string
	for _, s := range c.AllowedSymbols {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" && !slices.Contains(syms, s) {
			syms = append(syms, s)
		}
	}
	slices.Sort(syms)
	c.AllowedSymbols = syms
	return c
}

// applyConfig copies the account's config onto a paper ledger: leverage and
// execution costs apply to future fills only.
func applyConfig(acct *paperAccount, cfg demoConfig) {
	cfg = cfg.sanitized()
	acct.Leverage = cfg.Leverage
	acct.Currency = cfg.Currency
	acct.FeeMode = cfg.FeeMode
	acct.FeeRate = cfg.FeeRate
	acct.FeePerLot = cfg.FeePerLot
	acct.LotSize = cfg.LotSize
	acct.SlippageBps = cfg.SlippageBps
	acct.SpreadBps = cfg.SpreadBps
	acct.AllowedSymbols = slices.Clone(cfg.AllowedSymbols)
}

// configOfLedger reads the execution settings a legacy ledger carries.
func configOfLedger(l paperAccount, name string) demoConfig {
	c := demoConfig{
		Name: name, Currency: normalizeCurrency(l.Currency), StartingBalance: l.Initial,
		Leverage: l.Leverage, FeeMode: l.FeeMode, FeeRate: l.FeeRate, FeePerLot: l.FeePerLot,
		LotSize: l.LotSize, SlippageBps: l.SlippageBps, SpreadBps: l.SpreadBps,
		AllowedSymbols: slices.Clone(l.AllowedSymbols), Timezone: "UTC",
	}
	return c.sanitized()
}

func randomID(prefix string) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return prefix + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
}

func uniqueAccountID(b *accountBook) string {
	for {
		id := randomID("acct-")
		if b.account(id) == nil {
			return id
		}
	}
}

func uniqueLedgerID() string { return randomID("ldg-") }

// fix repairs the account book read from a file or created from legacy
// settings: the original paper account becomes one default account, kept
// with its balance, marks, positions, orders and trades. Running it again
// changes nothing.
func (b *accountBook) fix(legacy *paperAccount) {
	if b.Version == 0 {
		b.Version = demoBookVersion
	}
	if len(b.Accounts) == 0 {
		acct := *legacy
		acct.fix()
		if acct.LedgerID == "" {
			acct.LedgerID = "ldg-legacy"
		}
		l := acct
		b.Accounts = []demoAccount{{
			ID: legacyAccountID, Config: configOfLedger(l, lang.T("默认模拟账户")),
			CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
			Ledger: l,
		}}
		b.ActiveID = legacyAccountID
	}
	seen := map[string]bool{}
	for i := range b.Accounts {
		a := &b.Accounts[i]
		if a.ID == "" || seen[a.ID] {
			a.ID = uniqueAccountID(b)
		}
		seen[a.ID] = true
		a.Ledger.fix()
		if a.Ledger.LedgerID == "" {
			a.Ledger.LedgerID = uniqueLedgerID()
		}
		if a.Config.Name == "" {
			a.Config.Name = lang.F("模拟账户 %d", i+1)
		}
		a.Config = a.Config.sanitized()
		if a.Config.StartingBalance <= 0 {
			a.Config.StartingBalance = cmp.Or(a.Ledger.Initial, paperDefaultCapital)
		}
		if !slices.Contains(paperLeverages, a.Config.Leverage) || a.Config.Leverage <= 0 {
			a.Config.Leverage = a.Ledger.Leverage
		}
		if a.Config.StartingBalance <= 0 {
			a.Config.StartingBalance = paperDefaultCapital
		}
		applyConfig(&a.Ledger, a.Config)
		for j := range a.Periods {
			a.Periods[j].Ledger.fix()
			if a.Periods[j].ID == "" {
				a.Periods[j].ID = uniqueLedgerID()
			}
			a.Periods[j].AccountID = a.ID
		}
		for j := range a.Replays {
			a.Replays[j].Sim.fix()
			if a.Replays[j].ID == "" {
				a.Replays[j].ID = randomID("rpl-")
			}
			a.Replays[j].AccountID = a.ID
		}
	}
	if a := b.account(b.ActiveID); a == nil || a.Archived {
		first := ""
		for i := range b.Accounts {
			if !b.Accounts[i].Archived {
				first = b.Accounts[i].ID
				break
			}
		}
		if first == "" {
			// All archived: keep one usable account so the chart can still trade.
			b.Accounts[0].Archived = false
			first = b.Accounts[0].ID
		}
		b.ActiveID = first
	}
}

// syncActive copies the in-memory active ledger into the book for saving.
func (b *accountBook) syncActive(active paperAccount) {
	if a := b.account(b.ActiveID); a != nil {
		a.Ledger = active
	}
}

// bookFromSettings prepares the copy saved to disk: the active account is
// mirrored from Paper.Acct and the book is repaired.
func bookFromSettings(s settings) accountBook {
	b := s.Accounts
	b.Accounts = slices.Clone(b.Accounts)
	b.syncActive(s.Paper.Acct)
	return b
}

func (a *application) accountList() []demoAccount {
	a.syncBook()
	return a.set.Accounts.Accounts
}

func (a *application) activeAccountID() string {
	b := &a.set.Accounts
	if b.account(b.ActiveID) == nil {
		legacy := a.set.Paper.Acct
		b.fix(&legacy)
	}
	return b.ActiveID
}

func (a *application) activeAccount() *demoAccount {
	id := a.activeAccountID()
	return a.set.Accounts.account(id)
}

func (a *application) activeConfig() demoConfig {
	if acct := a.activeAccount(); acct != nil {
		return acct.Config
	}
	return configOfLedger(a.set.Paper.Acct, lang.T("默认模拟账户"))
}

// accountByID returns a copy of the account with the current active ledger
// mirrored when it is the active one.
func (a *application) accountByID(id string) (demoAccount, bool) {
	acct := a.set.Accounts.account(id)
	if acct == nil {
		return demoAccount{}, false
	}
	copy := *acct
	if id == a.set.Accounts.ActiveID {
		copy.Ledger = a.set.Paper.Acct
	}
	return copy, true
}

// ensureActiveLedgerID gives the live ledger a stable identity for journal
// attribution; legacy files get one on first use.
func (a *application) ensureActiveLedgerID() {
	if a.set.Paper.Acct.LedgerID == "" {
		if acct := a.activeAccount(); acct != nil {
			id := acct.Ledger.LedgerID
			if id == "" {
				id = uniqueLedgerID()
			}
			a.set.Paper.Acct.LedgerID = id
			acct.Ledger.LedgerID = a.set.Paper.Acct.LedgerID
		}
	}
}

func validAccountName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (b *accountBook) nameTaken(name, exceptID string) bool {
	n := validAccountName(name)
	for _, acct := range b.Accounts {
		if acct.ID != exceptID && validAccountName(acct.Config.Name) == n {
			return true
		}
	}
	return false
}

// uniqueName picks name, adding " 2", " 3"… when another account has it.
func (b *accountBook) uniqueName(name, exceptID string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = lang.T("模拟账户")
	}
	if !b.nameTaken(name, exceptID) {
		return name
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s %d", name, i)
		if !b.nameTaken(cand, exceptID) {
			return cand
		}
	}
}

func (a *application) syncBook() {
	a.activeAccountID()
	a.ensureActiveLedgerID()
	a.set.Accounts.syncActive(a.set.Paper.Acct)
}

func (a *application) demoReplayInUse() bool {
	return slices.ContainsFunc(a.allCells(), func(c *cell) bool { return c.replay.active || c.replay.picking })
}

func (a *application) demoSwitchError() error {
	if a.demoReplayInUse() {
		return errors.New(lang.T("回放中不能切换账户，请先退出回放"))
	}
	if a.set.Paper.Acct.busy() {
		return errors.New(lang.T("请先平仓并撤销当前模拟账户的挂单，再切换账户。"))
	}
	return nil
}

// selectDemoAccount makes account id active, keeping the ledger of the one
// left behind in the book and isolating the newly active ledger's state.
func (a *application) selectDemoAccount(id string) error {
	a.syncBook()
	if id == a.set.Accounts.ActiveID {
		return nil
	}
	if err := a.demoSwitchError(); err != nil {
		return err
	}
	acct := a.set.Accounts.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	if acct.Archived {
		return errors.New(lang.T("已归档的账户不能直接交易，请先恢复"))
	}
	a.set.Accounts.syncActive(a.set.Paper.Acct)
	a.set.Paper.Acct = acct.Ledger
	a.set.Accounts.ActiveID = id
	a.set.Paper.Size = acct.Config.OrderSize
	applyConfig(&a.set.Paper.Acct, acct.Config)
	a.ensureActiveLedgerID()
	a.attachActiveHook()
	a.set.Accounts.syncActive(a.set.Paper.Acct)
	a.paper.err = ""
	a.save()
	a.watchQuotes()
	a.publishUI()
	return nil
}

// createDemoAccount validates cfg and adds a new active account.
func (a *application) createDemoAccount(cfg demoConfig) (demoAccount, error) {
	if err := a.demoSwitchError(); err != nil {
		return demoAccount{}, err
	}
	a.syncBook()
	cfg = cfg.sanitized()
	if err := cfg.validate(); err != nil {
		return demoAccount{}, err
	}
	b := &a.set.Accounts
	if b.nameTaken(cfg.Name, "") {
		return demoAccount{}, errors.New(lang.T("账户名称已存在"))
	}
	now := time.Now().UnixMilli()
	ledger := newPaperAccount(cfg.StartingBalance, cfg.Leverage)
	ledger.LedgerID = uniqueLedgerID()
	applyConfig(&ledger, cfg)
	acct := demoAccount{ID: uniqueAccountID(b), Config: cfg, CreatedAt: now, UpdatedAt: now, Ledger: ledger}
	a.set.Paper.Size = cfg.OrderSize
	a.set.Accounts.syncActive(a.set.Paper.Acct)
	b.Accounts = append(b.Accounts, acct)
	a.set.Paper.Acct = ledger
	b.ActiveID = acct.ID
	a.attachActiveHook()
	b.syncActive(a.set.Paper.Acct)
	a.save()
	a.watchQuotes()
	a.publishUI()
	return acct, nil
}

// editDemoAccount changes safe configuration: name, currency, timezone,
// fees, spread/slippage, allowed symbols and optional risk rules always, and
// leverage/starting balance only while the ledger is flat (starting balance
// takes effect on the next reset).
func (a *application) editDemoAccount(id string, cfg demoConfig) error {
	a.syncBook()
	cfg = cfg.sanitized()
	if err := cfg.validate(); err != nil {
		return err
	}
	b := &a.set.Accounts
	acct := b.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	if b.nameTaken(cfg.Name, id) {
		return errors.New(lang.T("账户名称已存在"))
	}
	active := b.ActiveID == id
	if active && a.demoReplayInUse() {
		return errors.New(lang.T("请先退出回放"))
	}
	ledger := acct.Ledger
	if active {
		ledger = a.set.Paper.Acct
	}
	if cfg.Leverage != ledger.Leverage || cfg.StartingBalance != acct.Config.StartingBalance {
		if ledger.busy() {
			return errors.New(lang.T("有持仓或挂单时不能改杠杆或初始资金"))
		}
	}
	// A new starting balance takes effect on the next reset; the current
	// ledger's history is never rewritten by an edit.
	acct.Config = cfg
	applyConfig(&ledger, cfg)
	acct.UpdatedAt = time.Now().UnixMilli()
	if active {
		a.set.Paper.Acct = ledger
		a.set.Paper.Size = cfg.OrderSize
		acct.Ledger = ledger
	} else {
		acct.Ledger = ledger
	}
	a.save()
	a.publishUI()
	return nil
}

// duplicateDemoAccount copies cfg (not the ledger) into a new account with a
// unique name.
func (a *application) duplicateDemoAccount(id string) (demoAccount, error) {
	acct, ok := a.accountByID(id)
	if !ok {
		return demoAccount{}, errors.New(lang.T("账户不存在"))
	}
	cfg := acct.Config
	cfg.Name = a.set.Accounts.uniqueName(acct.Config.Name+" "+lang.T("副本"), "")
	return a.createDemoAccount(cfg)
}

// resetDemoAccount archives the account's current ledger as a period and
// starts a fresh ledger with the configured starting balance. Closed trades,
// journal notes, tags, reviews and snapshots remain; block when positions or
// pending orders are open unless force is set (the period keeps them).
func (a *application) resetDemoAccount(id string, force bool) error {
	a.syncBook()
	b := &a.set.Accounts
	acct := b.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	active := b.ActiveID == id
	if active && a.demoReplayInUse() {
		return errors.New(lang.T("请先退出回放"))
	}
	ledger := acct.Ledger
	if active {
		ledger = a.set.Paper.Acct
	}
	if ledger.busy() && !force {
		return errors.New(lang.T("账户还有持仓或挂单，请先平仓撤单或确认强制重置"))
	}
	start := acct.Config.StartingBalance
	if start <= 0 {
		start = cmp.Or(acct.Config.StartingBalance, paperDefaultCapital)
	}
	now := time.Now().UnixMilli()
	period := demoPeriod{ID: ledger.LedgerID, AccountID: id, Label: lang.T("重置前"), Reason: "reset", From: firstLedgerTime(ledger, acct.CreatedAt), To: now, Ledger: ledger}
	if period.ID == "" {
		period.ID = uniqueLedgerID()
	}
	acct.Periods = append(acct.Periods, period)
	fresh := newPaperAccount(start, acct.Config.Leverage)
	fresh.LedgerID = uniqueLedgerID()
	applyConfig(&fresh, acct.Config)
	acct.Config.StartingBalance = start
	acct.Ledger = fresh
	acct.UpdatedAt = now
	if active {
		a.set.Paper.Acct = fresh
		a.attachActiveHook()
	}
	a.paper.capital = ""
	a.save()
	a.watchQuotes()
	a.publishUI()
	return nil
}

func firstLedgerTime(l paperAccount, fallback int64) int64 {
	t := int64(0)
	for _, tr := range l.Trades {
		if tr.EntryTime > 0 && (t == 0 || tr.EntryTime < t) {
			t = tr.EntryTime
		}
	}
	if t == 0 {
		t = fallback
	}
	return t
}

// archiveDemoAccount hides the account from trading while keeping everything
// it holds. The active account is switched to another usable account first.
func (a *application) archiveDemoAccount(id string) error {
	a.syncBook()
	b := &a.set.Accounts
	acct := b.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	if acct.Archived {
		return nil
	}
	ledger := acct.Ledger
	if b.ActiveID == id {
		ledger = a.set.Paper.Acct
	}
	if ledger.busy() {
		return errors.New(lang.T("账户还有持仓或挂单，请先平仓撤单后再归档"))
	}
	live := 0
	for _, other := range b.Accounts {
		if !other.Archived && other.ID != id {
			live++
		}
	}
	if live == 0 {
		return errors.New(lang.T("至少要保留一个可用账户"))
	}
	wasActive := b.ActiveID == id
	if wasActive {
		if a.demoReplayInUse() {
			return errors.New(lang.T("请先退出回放"))
		}
		b.syncActive(a.set.Paper.Acct)
	}
	now := time.Now().UnixMilli()
	acct.Archived, acct.ArchivedAt, acct.UpdatedAt = true, now, now
	acct.Periods = append(acct.Periods, demoPeriod{ID: acct.Ledger.LedgerID, AccountID: id, Label: lang.T("归档时"), Reason: "archive", From: firstLedgerTime(acct.Ledger, acct.CreatedAt), To: now, Ledger: acct.Ledger})
	if wasActive {
		for i := range b.Accounts {
			if !b.Accounts[i].Archived {
				b.ActiveID = b.Accounts[i].ID
				a.set.Paper.Acct = b.Accounts[i].Ledger
				a.set.Paper.Size = b.Accounts[i].Config.OrderSize
				applyConfig(&a.set.Paper.Acct, b.Accounts[i].Config)
				break
			}
		}
		a.ensureActiveLedgerID()
		a.attachActiveHook()
	}
	a.save()
	a.watchQuotes()
	a.publishUI()
	return nil
}

// restoreDemoAccount makes an archived account usable again.
func (a *application) restoreDemoAccount(id string) error {
	a.syncBook()
	acct := a.set.Accounts.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	acct.Archived, acct.ArchivedAt = false, 0
	acct.UpdatedAt = time.Now().UnixMilli()
	a.save()
	a.publishUI()
	return nil
}

// deleteDemoAccount removes an archived account only, keeping a final
// period's history in the journal (trades are never deleted). Active or
// unarchived accounts must be archived first and another account must stay.
func (a *application) deleteDemoAccount(id string) error {
	a.syncBook()
	b := &a.set.Accounts
	acct := b.account(id)
	if acct == nil {
		return errors.New(lang.T("账户不存在"))
	}
	if !acct.Archived {
		return errors.New(lang.T("只能删除已归档的账户"))
	}
	if slices.ContainsFunc(acct.Replays, func(r replaySession) bool { return r.Sim.busy() }) {
		return errors.New(lang.T("该账户的回放账本仍有持仓或挂单"))
	}
	live := 0
	for _, other := range b.Accounts {
		if !other.Archived && other.ID != id {
			live++
		}
	}
	if live == 0 {
		return errors.New(lang.T("至少要保留一个可用账户"))
	}
	b.Accounts = slices.DeleteFunc(b.Accounts, func(x demoAccount) bool { return x.ID == id })
	a.save()
	a.publishUI()
	return nil
}

// demoAccountStats summarises an account for Home and analytics.
type demoAccountStats struct {
	Balance     float64
	Equity      float64
	Unrealized  float64
	Realized    float64
	OpenPos     int
	Pending     int
	TodayNet    float64
	TodayTrades int
	Trades      int
}

func (a *application) ledgerEquity(acct paperAccount) (eq, unr float64) {
	if len(acct.Marks) == 0 {
		return acct.Cash, 0
	}
	for _, p := range acct.Positions {
		m, ok := acct.Marks[p.Symbol]
		if !ok || !validPrice(m) {
			m = p.Entry
		}
		unr += p.gain(m)
	}
	return acct.Cash + unr, unr
}

func (a *application) demoStats(acct demoAccount, j *journalStore) demoAccountStats {
	eq, unr := a.ledgerEquity(acct.Ledger)
	st := demoAccountStats{Balance: acct.Ledger.Cash, Equity: eq, Unrealized: unr, Realized: acct.Ledger.Cash - acct.Ledger.Initial,
		OpenPos: len(acct.Ledger.Positions), Pending: len(acct.Ledger.Orders), Trades: len(acct.Ledger.Trades)}
	if j != nil {
		loc := acct.Config.loc()
		now := time.Now().In(loc)
		y, m, d := now.Date()
		for _, tr := range j.Trades {
			if tr.AccountID != acct.ID || tr.Mode != "paper" || tr.Status != "closed" || tr.ExitTime == 0 {
				continue
			}
			et := time.UnixMilli(tr.ExitTime).In(loc)
			ey, em, ed := et.Date()
			if ey == y && em == m && ed == d {
				st.TodayNet += tr.NetPnL
				st.TodayTrades++
			}
		}
	}
	return st
}

// propBlocked returns why the active account's local practice rules block a
// new simulation order, "" when allowed. It only applies to local demo
// accounts; live venue orders are never touched by the practice simulator.
func (a *application) propBlocked() string {
	a.syncBook()
	acct := a.activeAccount()
	if acct == nil || !acct.Config.Risk.Enabled || acct.Config.Risk.WarningOnly {
		return ""
	}
	portfolio, at := *acct, time.Now()
	if a.replay.active {
		portfolio.Ledger, at = a.replay.sim, time.UnixMilli(a.replayAt())
	}
	res := evaluateProp(acct.Config.Risk, portfolio, a.journal.Trades, at)
	if !res.Breached {
		return ""
	}
	for _, v := range res.Violations {
		if v.Severity == "breach" {
			return v.Message
		}
	}
	return lang.T("已达到模拟风控限制")
}

// newReplaySim starts a replay ledger under the active demo account,
// carrying the account's leverage and execution cost model.
func (a *application) newReplaySim(sessionID string) paperAccount {
	cfg := a.activeConfig()
	start := cmp.Or(cfg.StartingBalance, a.set.Paper.Acct.Initial, paperDefaultCapital)
	lev := a.set.Paper.Acct.Leverage
	if !slices.Contains(paperLeverages, lev) || lev <= 0 {
		lev = cfg.Leverage
	}
	sim := newPaperAccount(start, lev)
	sim.LedgerID = sessionID
	applyConfig(&sim, cfg)
	sim.Leverage = lev
	return sim
}

// attachReplayHook binds a replay ledger's events to the active account and
// its stable replay session ID.
func (a *application) attachReplayHook(sim *paperAccount, sessionID string) {
	sim.hook = &paperExecHook{app: a, accountID: a.activeAccountID(), mode: "replay", sessionID: sessionID, ledgerID: sessionID}
}

func (a *application) attachActiveHook() {
	a.ensureActiveLedgerID()
	a.set.Paper.Acct.hook = &paperExecHook{app: a, accountID: a.activeAccountID(), mode: "paper", ledgerID: a.set.Paper.Acct.LedgerID}
}

// replaySessions returns every replay session of an account, newest first.
func (a *application) replaySessions(accountID string) []replaySession {
	acct, ok := a.accountByID(accountID)
	if !ok {
		return nil
	}
	out := slices.Clone(acct.Replays)
	slices.SortFunc(out, func(x, y replaySession) int { return cmp.Compare(y.UpdatedAt, x.UpdatedAt) })
	return out
}

// saveReplaySession stores a session snapshot in its account's book.
func (a *application) saveReplaySession(s replaySession) {
	a.syncBook()
	b := &a.set.Accounts
	acct := b.account(s.AccountID)
	if acct == nil {
		acct = b.account(b.ActiveID)
	}
	if acct == nil {
		return
	}
	s.AccountID = acct.ID
	if s.ID == "" {
		s.ID = randomID("rpl-")
	}
	if s.StartBalance <= 0 {
		s.StartBalance = s.Sim.Initial
	}
	now := time.Now().UnixMilli()
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	s.Sim.fix()
	s.Sim.hook = nil
	if i := slices.IndexFunc(acct.Replays, func(r replaySession) bool { return r.ID == s.ID }); i >= 0 {
		s.CreatedAt = acct.Replays[i].CreatedAt
		acct.Replays[i] = s
	} else {
		acct.Replays = append(acct.Replays, s)
	}
	if a.file != "" && (!a.replay.playing || s.Status != "active" || a.replay.savedEvent != a.journal.NextEvent) {
		if err := saveSettings(a.file, a.current()); err != nil {
			a.saveErr = err.Error()
		} else {
			a.replay.savedEvent = a.journal.NextEvent
		}
	}
}

// updateReplaySession saves the running replay of the active chart.
func (a *application) updateReplaySession() {
	r := &a.replay
	if !r.active || r.restoring() || r.sessionID == "" || r.lead != nil {
		return
	}
	cursor := int64(0)
	if r.cut >= 0 && r.cut < len(r.full) {
		cursor = r.full[r.cut].T
	}
	session := replaySession{ID: r.sessionID, AccountID: a.activeAccountID(), Symbol: a.symbol, Interval: a.interval,
		Cursor: cursor, StartBalance: r.startBalance, Status: "active", Sim: r.sim, TradedThrough: r.tradedThrough}
	if r.subbed() {
		session.Step = r.step
		start := firstBarAt(r.sub, cursor)
		session.Seen = slices.Clone(r.sub[start : r.subCut+1])
	}
	a.saveReplaySession(session)
}

func (a *application) replaySessionByID(id string) (replaySession, bool) {
	for _, acct := range a.accountList() {
		for _, r := range acct.Replays {
			if r.ID == id {
				return r, true
			}
		}
	}
	return replaySession{}, false
}

// resumeReplaySession continues a saved replay portfolio on the active chart
// from its saved cursor and balance. The chart must show the session's market
// and interval with the cursor's bar and a later bar already loaded.
func (a *application) resumeReplaySession(id string) error {
	s, ok := a.replaySessionByID(id)
	if !ok {
		return errors.New(lang.T("回放记录不存在"))
	}
	if a.realTrade.On {
		return errors.New(lang.T("请先关闭实盘交易栏并选择模拟账户，再开始回放。"))
	}
	if !strings.EqualFold(a.symbol, s.Symbol) || a.interval != s.Interval {
		return errors.New(lang.T("请先打开该回放对应的品种和周期"))
	}
	bars := a.live()
	for _, cell := range a.allCells() {
		if cell.replay.active && cell.replay.sessionID == s.ID {
			if cell == a.cell {
				return nil
			}
			return errors.New(lang.T("该回放已在另一张图表中打开"))
		}
	}
	cut := firstBarAt(bars, s.Cursor)
	loaded := cut < len(bars) && bars[cut].T == s.Cursor
	if !loaded && !a.loading && (len(bars) < 2 || s.Cursor >= bars[0].T || a.atStart) {
		return errors.New(lang.T("回放游标超出当前历史K线范围"))
	}
	if s.AccountID != "" && s.AccountID != a.activeAccountID() {
		if err := a.selectDemoAccount(s.AccountID); err != nil {
			return err
		}
	}
	if a.replay.active || a.replay.picking {
		a.exitReplay()
	}
	r := &a.replay
	sim := s.Sim
	sim.Positions, sim.Orders, sim.Trades, sim.Curve = slices.Clone(sim.Positions), slices.Clone(sim.Orders), slices.Clone(sim.Trades), slices.Clone(sim.Curve)
	sim.Marks = maps.Clone(sim.Marks)
	*r = replayState{active: true, full: bars, cut: cut, sessionID: s.ID, startBalance: cmp.Or(s.StartBalance, s.Sim.Initial), sim: sim,
		tradedThrough: cmp.Or(s.TradedThrough, sim.lockedAt())}
	r.sim.fix()
	r.sim.hook = nil
	a.attachReplayHook(&r.sim, s.ID)
	if !loaded {
		at := s.Cursor + 1
		if len(s.Seen) > 0 {
			at = s.Seen[len(s.Seen)-1].T + 1
		}
		r.pending = &replayPending{at: at, bars: s.Seen, step: s.Step, saved: true}
		r.step, r.cut, a.bars = s.Step, 0, nil
		a.restoreReplay()
		a.publishUI()
		return nil
	}
	a.bars = slices.Clone(bars[:cut+1])
	if iv, ok := intervalOf(s.Step); ok && formsBars(iv.ms, a.intervalMs()) && len(s.Seen) > 0 &&
		s.Seen[0].T >= s.Cursor && s.Seen[len(s.Seen)-1].T < s.Cursor+a.intervalMs() {
		r.step, r.sub, r.subCut = s.Step, slices.Clone(s.Seen), len(s.Seen)-1
		r.restoredSub = true
		a.showSub()
	}
	r.sim.mark("", a.bars[len(a.bars)-1].C)
	a.view.offset, a.scale = a.home(), prices{}
	for _, pv := range a.paneViews {
		pv.scale = prices{}
	}
	a.creating = nil
	a.syncReplays()
	a.cell.repaintData()
	a.updateReplaySession()
	a.publishUI()
	return nil
}

func accountTypeText() string { return lang.T("本地模拟") }

func feeModeText(mode string) string {
	switch mode {
	case "perlot":
		return lang.T("每手固定")
	case "zero":
		return lang.T("零手续费")
	}
	return lang.T("按成交额比例")
}

func leverageChoices() []float64 { return paperLeverages }
