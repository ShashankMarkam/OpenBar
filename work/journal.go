package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"candle/lang"
)

// The trade journal. Every fill, order change, stop change, close and
// annotation is kept in a versioned file beside the settings, with stable
// IDs: a trade ID never changes and annotations live on the trade, so a
// reset, archive or account switch cannot lose or duplicate a note.
//
// Snapshots are PNGs in snapshots/ next to it, linked by name. A snapshot
// failure never stops an order: the trade records that it has none.

const journalVersion = 1

type journalTrade struct {
	ID         string  `json:",omitempty"`
	AccountID  string  `json:",omitempty"`
	LedgerID   string  `json:",omitempty"`
	Mode       string  `json:",omitempty"` // "paper" or "replay"
	SessionID  string  `json:",omitempty"`
	Symbol     string  `json:",omitempty"`
	Interval   string  `json:",omitempty"`
	Side       int     `json:",omitempty"`
	Qty        float64 `json:",omitempty"`
	Entry      float64 `json:",omitempty"`
	Exit       float64 `json:",omitempty"`
	Fee        float64 `json:",omitempty"`
	NetPnL     float64 `json:",omitempty"`
	ReturnPct  float64 `json:",omitempty"`
	EntryTime  int64   `json:",omitempty"`
	ExitTime   int64   `json:",omitempty"`
	ExitReason string  `json:",omitempty"` // "", "stop", "target", "liquidation"
	Status     string  `json:",omitempty"` // "open" or "closed"
	OrderKind  string  `json:",omitempty"`
	PositionID int     `json:",omitempty"`
	OrderID    int     `json:",omitempty"`
	Leverage   float64 `json:",omitempty"`
	InitialSL  float64 `json:",omitempty"`
	InitialTP  float64 `json:",omitempty"`
	FinalSL    float64 `json:",omitempty"`
	FinalTP    float64 `json:",omitempty"`
	MFE        float64 `json:",omitempty"`
	MAE        float64 `json:",omitempty"`
	Excursion  bool    `json:",omitempty"`
	// User annotations, never rewritten by execution.
	Note          string   `json:",omitempty"`
	Tags          []string `json:",omitempty"`
	Setup         string   `json:",omitempty"`
	PlaybookID    string   `json:",omitempty"`
	ChecklistDone []string `json:",omitempty"`
	Rating        int      `json:",omitempty"`
	FollowedPlan  bool     `json:",omitempty"`
	Plan          string   `json:",omitempty"`
	EntryReason   string   `json:",omitempty"`
	Bias          string   `json:",omitempty"`
	Confirmation  string   `json:",omitempty"`
	Emotion       string   `json:",omitempty"`
	Mistakes      string   `json:",omitempty"`
	Lessons       string   `json:",omitempty"`
	AttachmentIDs []string `json:",omitempty"`
	// Automatic snapshots, relative names in snapshots/.
	EntrySnapshot string `json:",omitempty"`
	EntrySnapKind string `json:",omitempty"` // "representative" or "reconstructed"
	ExitSnapshot  string `json:",omitempty"`
	ExitSnapKind  string `json:",omitempty"`
	SnapError     string `json:",omitempty"`
	UpdatedAt     int64  `json:",omitempty"`
}

type journalEvent struct {
	ID        string  `json:",omitempty"`
	Sequence  int64   `json:",omitempty"`
	TradeID   string  `json:",omitempty"`
	AccountID string  `json:",omitempty"`
	LedgerID  string  `json:",omitempty"`
	Mode      string  `json:",omitempty"`
	SessionID string  `json:",omitempty"`
	Type      string  `json:",omitempty"` // entry, fill, exit, order_placed, order_canceled, stop, target
	Time      int64   `json:",omitempty"`
	Symbol    string  `json:",omitempty"`
	Side      int     `json:",omitempty"`
	Qty       float64 `json:",omitempty"`
	Price     float64 `json:",omitempty"`
	OrderID   int     `json:",omitempty"`
	Message   string  `json:",omitempty"`
}

type playbookEntry struct {
	ID          string   `json:",omitempty"`
	Name        string   `json:",omitempty"`
	Description string   `json:",omitempty"`
	Rules       []string `json:",omitempty"`
	Checklist   []string `json:",omitempty"`
	CreatedAt   int64    `json:",omitempty"`
	UpdatedAt   int64    `json:",omitempty"`
}

type journalReview struct {
	ID        string  `json:",omitempty"`
	AccountID string  `json:",omitempty"`
	Period    string  `json:",omitempty"` // e.g. 2027-W01 or 2027-01
	From      int64   `json:",omitempty"`
	To        int64   `json:",omitempty"`
	Text      string  `json:",omitempty"`
	Grade     string  `json:",omitempty"`
	NetPnL    float64 `json:",omitempty"`
	Trades    int     `json:",omitempty"`
	UpdatedAt int64   `json:",omitempty"`
}

type journalAttachment struct {
	ID        string `json:",omitempty"`
	TradeID   string `json:",omitempty"`
	Name      string `json:",omitempty"`
	File      string `json:",omitempty"` // relative in snapshots/
	Kind      string `json:",omitempty"` // "snapshot" or "attachment"
	Size      int64  `json:",omitempty"`
	CreatedAt int64  `json:",omitempty"`
}

type journalStore struct {
	Version     int                 `json:",omitempty"`
	NextTrade   int64               `json:",omitempty"`
	NextEvent   int64               `json:",omitempty"`
	NextID      int64               `json:",omitempty"`
	Trades      []journalTrade      `json:",omitempty"`
	Events      []journalEvent      `json:",omitempty"`
	Playbooks   []playbookEntry     `json:",omitempty"`
	Reviews     []journalReview     `json:",omitempty"`
	Attachments []journalAttachment `json:",omitempty"`
	tradeIndex  map[string]int
	indexed     int
}

func (j *journalStore) nextName(prefix string) string {
	j.NextID++
	return randomID(prefix)
}

func (j *journalStore) trade(id string) *journalTrade {
	if id == "" {
		return nil
	}
	if j.tradeIndex == nil || j.indexed != len(j.Trades) {
		j.tradeIndex = make(map[string]int, len(j.Trades))
		for i := range j.Trades {
			j.tradeIndex[j.Trades[i].ID] = i
		}
		j.indexed = len(j.Trades)
	}
	if i, ok := j.tradeIndex[id]; ok {
		return &j.Trades[i]
	}
	return nil
}

func (j *journalStore) playbook(id string) *playbookEntry {
	for i := range j.Playbooks {
		if j.Playbooks[i].ID == id {
			return &j.Playbooks[i]
		}
	}
	return nil
}

func (j *journalStore) addEvent(ev journalEvent) {
	if ev.ID == "" {
		j.NextEvent++
		ev.ID = randomID("ev-")
		ev.Sequence = j.NextEvent
	}
	j.Events = append(j.Events, ev)
}

// cleanJournal repairs damaged data and makes IDs unique.
func (j *journalStore) clean() {
	j.tradeIndex = nil
	if j.Version == 0 {
		j.Version = journalVersion
	}
	seen := map[string]bool{}
	for i := range j.Trades {
		t := &j.Trades[i]
		if t.ID == "" || seen[t.ID] {
			j.NextTrade++
			t.ID = randomID("tr-")
		}
		seen[t.ID] = true
		t.Tags = cleanTags(t.Tags)
		if t.Status == "" {
			t.Status = "closed"
		}
	}
	evSeen := map[string]bool{}
	for i := range j.Events {
		e := &j.Events[i]
		if e.ID == "" || evSeen[e.ID] {
			j.NextEvent++
			e.ID = randomID("ev-")
		}
		evSeen[e.ID] = true
	}
	j.Playbooks = slices.DeleteFunc(j.Playbooks, func(p playbookEntry) bool { return strings.TrimSpace(p.Name) == "" })
	ids := map[string]bool{}
	for i := range j.Playbooks {
		p := &j.Playbooks[i]
		if p.ID == "" || ids[p.ID] {
			j.NextID++
			p.ID = randomID("pb-")
		}
		ids[p.ID] = true
	}
	j.Attachments = slices.DeleteFunc(j.Attachments, func(a journalAttachment) bool { return a.ID == "" || a.File == "" })
}

func cleanTags(tags []string) []string {
	var out []string
	for _, tag := range tags {
		tag = strings.TrimSpace(strings.TrimPrefix(tag, "#"))
		if tag == "" || len([]rune(tag)) > 40 {
			continue
		}
		if !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func (a *application) journalPath() string {
	if a.file == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.file), "journal.json")
}

func (a *application) dataDir() string {
	if a.file == "" {
		return ""
	}
	return filepath.Dir(a.file)
}

func (a *application) snapshotsDir() string {
	if d := a.dataDir(); d != "" {
		return filepath.Join(d, "snapshots")
	}
	return ""
}

func (a *application) loadJournal() {
	a.journal = journalStore{Version: journalVersion}
	a.journalPos = map[string]string{}
	path := a.journalPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			a.journalBlocked, a.journalErr = true, err.Error()
		}
		return
	}
	var j journalStore
	if json.Unmarshal(data, &j) == nil && j.Version <= journalVersion && j.Version >= 0 {
		j.clean()
		a.journal = j
	} else {
		name := "journal-recovery-" + randomID("") + ".json"
		if err := writeAtomic(filepath.Join(a.dataDir(), name), data, 0o600); err != nil {
			a.journalBlocked, a.journalErr = true, err.Error()
			return
		}
		a.journalErr = lang.F("原交易日志已保留在 %s", name)
	}
}

func (a *application) importLegacyJournal() {
	if len(a.journal.Trades) != 0 || a.journalBlocked {
		return
	}
	acct, ok := a.accountByID(legacyAccountID)
	if !ok {
		return
	}
	ledger := acct.Ledger
	for _, fill := range ledger.Trades {
		a.journal.NextTrade++
		a.journal.Trades = append(a.journal.Trades, journalTrade{
			ID: randomID("tr-"), AccountID: acct.ID, LedgerID: ledger.LedgerID,
			Mode: "paper", Symbol: fill.Symbol, Side: fill.Side, Qty: fill.Qty,
			Entry: fill.Entry, Exit: fill.Exit, Fee: fill.Fee, NetPnL: fill.PnL, ReturnPct: fill.ReturnPct,
			EntryTime: fill.EntryTime, ExitTime: fill.ExitTime, Status: "closed", ExitReason: exitReasonCode(fill.Why),
		})
	}
	for _, position := range ledger.Positions {
		a.journal.NextTrade++
		a.journal.Trades = append(a.journal.Trades, journalTrade{
			ID: randomID("tr-"), AccountID: acct.ID, LedgerID: ledger.LedgerID,
			Mode: "paper", Symbol: position.Symbol, Side: position.Side, Qty: position.Qty,
			Entry: position.Entry, Fee: position.Fee, EntryTime: position.Time, Status: "open",
			PositionID: position.ID, Leverage: ledger.Leverage, FinalSL: position.SL, FinalTP: position.TP,
		})
	}
	if len(a.journal.Trades) > 0 {
		a.saveJournal()
	}
}

func (a *application) saveJournal() {
	path := a.journalPath()
	if path == "" || a.journalBlocked {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		a.journalErr = err.Error()
		return
	}
	_ = os.Chmod(dir, 0o700)
	a.journal.Version = journalVersion
	data, err := json.MarshalIndent(&a.journal, "", "  ")
	if err != nil {
		a.journalErr = err.Error()
		return
	}
	if err := writeAtomic(path, data, 0o600); err != nil {
		a.journalErr = err.Error()
		return
	}
	a.journalErr = ""
}

// paperExecHook receives the ledger's execution events. Direct use of a
// paperAccount (unit tests) has no hook.
type paperExecHook struct {
	app       *application
	accountID string
	ledgerID  string
	mode      string // "paper" or "replay"
	sessionID string
}

func (h *paperExecHook) key(id int) string {
	return h.ledgerID + "|" + h.mode + "|" + strconv.Itoa(id)
}

func (h *paperExecHook) tradeSymbol(sym string) (string, string) {
	a := h.app
	if sym == "" || strings.EqualFold(sym, a.symbol) {
		return cmp.Or(sym, a.symbol), a.interval
	}
	for _, c := range a.allCells() {
		if strings.EqualFold(c.symbol, sym) {
			return sym, c.interval
		}
	}
	return sym, ""
}

func (a *application) rememberPos(key, tradeID string) {
	if a.journalPos == nil {
		a.journalPos = map[string]string{}
	}
	a.journalPos[key] = tradeID
}

func (a *application) forgetPos(key string) {
	if a.journalPos != nil {
		delete(a.journalPos, key)
	}
}

func exitReasonCode(why paperExit) string {
	switch why {
	case exitStop:
		return "stop"
	case exitTarget:
		return "target"
	case exitLiquidated:
		return "liquidation"
	}
	return ""
}

func sideName(side int) string {
	if side > 0 {
		return "long"
	}
	return "short"
}

// positionOpened records a new open trade and its entry snapshot.
func (h *paperExecHook) positionOpened(acct *paperAccount, pos paperPosition, price float64, t int64, orderID int) {
	a := h.app
	if a == nil {
		return
	}
	sym, iv := h.tradeSymbol(pos.Symbol)
	a.journal.NextTrade++
	tr := journalTrade{
		ID: randomID("tr-"), AccountID: h.accountID, LedgerID: h.ledgerID,
		Mode: cmp.Or(h.mode, "paper"), SessionID: h.sessionID, Symbol: sym, Interval: iv, Side: pos.Side,
		Qty: pos.Qty, Entry: pos.Entry, Fee: pos.Fee, EntryTime: pos.Time, Status: "open", UpdatedAt: time.Now().UnixMilli(),
		PositionID: pos.ID, OrderID: orderID, Leverage: acct.Leverage, InitialSL: pos.SL, InitialTP: pos.TP,
	}
	if orderID != 0 {
		tr.OrderKind = "order:" + strconv.Itoa(orderID)
	}
	a.journal.Trades = append(a.journal.Trades, tr)
	a.rememberPos(h.key(pos.ID), tr.ID)
	a.journal.addEvent(journalEvent{TradeID: tr.ID, AccountID: h.accountID, LedgerID: h.ledgerID, Mode: tr.Mode, SessionID: h.sessionID,
		Type: "entry", Time: t, Symbol: sym, Side: pos.Side, Qty: pos.Qty, Price: price, OrderID: orderID})
	if orderID != 0 {
		a.journal.addEvent(journalEvent{TradeID: tr.ID, AccountID: h.accountID, LedgerID: h.ledgerID, Mode: tr.Mode, SessionID: h.sessionID,
			Type: "fill", Time: t, Symbol: sym, Side: pos.Side, Qty: pos.Qty, Price: price, OrderID: orderID})
	}
	if snap := a.captureTradeSnapshot(tr.ID, "entry"); snap != "" {
		a.journal.Trades[len(a.journal.Trades)-1].EntrySnapshot = snap
	}
	a.saveJournal()
}

// positionClosed closes the open trade for pos, or records a closed trade
// when the position came from a file written before the journal existed.
func (h *paperExecHook) positionClosed(acct *paperAccount, pos paperPosition, tr paperTrade, why paperExit, net float64) {
	a := h.app
	if a == nil {
		return
	}
	key := h.key(pos.ID)
	id := a.journalPos[key]
	a.forgetPos(key)
	jt := a.journal.trade(id)
	sym, iv := h.tradeSymbol(pos.Symbol)
	if jt == nil {
		a.journal.NextTrade++
		a.journal.Trades = append(a.journal.Trades, journalTrade{
			ID: randomID("tr-"), AccountID: h.accountID, LedgerID: h.ledgerID,
			Mode: cmp.Or(h.mode, "paper"), SessionID: h.sessionID, Symbol: sym, Interval: iv, Side: pos.Side,
			Qty: pos.Qty, Entry: pos.Entry, EntryTime: pos.Time,
			PositionID: pos.ID, Leverage: acct.Leverage,
		})
		jt = &a.journal.Trades[len(a.journal.Trades)-1]
	}
	jt.Symbol = cmp.Or(jt.Symbol, sym)
	jt.Interval = cmp.Or(jt.Interval, iv)
	jt.Exit = tr.Exit
	jt.Fee = tr.Fee
	jt.NetPnL = tr.PnL
	jt.ReturnPct = tr.ReturnPct
	jt.ExitTime = tr.ExitTime
	jt.ExitReason = exitReasonCode(why)
	jt.FinalSL, jt.FinalTP = pos.SL, pos.TP
	if jt.Excursion {
		move := pos.gain(tr.Exit)
		jt.MFE, jt.MAE = max(jt.MFE, move), min(jt.MAE, move)
	}
	jt.Status = "closed"
	jt.UpdatedAt = time.Now().UnixMilli()
	a.journal.addEvent(journalEvent{TradeID: jt.ID, AccountID: h.accountID, LedgerID: h.ledgerID, Mode: jt.Mode, SessionID: h.sessionID,
		Type: "exit", Time: tr.ExitTime, Symbol: jt.Symbol, Side: jt.Side, Qty: jt.Qty, Price: tr.Exit, Message: jt.ExitReason})
	if snap := a.captureTradeSnapshot(jt.ID, "exit"); snap != "" {
		jt.ExitSnapshot = snap
	} else if jt.SnapError != "" {
		// keep the error recorded; a missing snapshot never blocks execution
	}
	a.saveJournal()
}

func (h *paperExecHook) orderPlaced(acct *paperAccount, o paperOrder) {
	a := h.app
	if a == nil {
		return
	}
	sym, _ := h.tradeSymbol(o.Symbol)
	kind := "limit"
	if o.Kind == orderStop {
		kind = "stop"
	}
	a.journal.addEvent(journalEvent{AccountID: h.accountID, LedgerID: h.ledgerID, Mode: cmp.Or(h.mode, "paper"), SessionID: h.sessionID,
		Type: "order_placed", Time: o.Placed, Symbol: sym, Side: o.Side, Qty: o.Qty, Price: o.Price, OrderID: o.ID, Message: kind})
	a.saveJournal()
}

func (h *paperExecHook) orderCanceled(acct *paperAccount, o paperOrder) {
	a := h.app
	if a == nil {
		return
	}
	sym, _ := h.tradeSymbol(o.Symbol)
	a.journal.addEvent(journalEvent{AccountID: h.accountID, LedgerID: h.ledgerID, Mode: cmp.Or(h.mode, "paper"), SessionID: h.sessionID,
		Type: "order_canceled", Time: time.Now().UnixMilli(), Symbol: sym, Side: o.Side, Qty: o.Qty, Price: o.Price, OrderID: o.ID})
	a.saveJournal()
}

func (h *paperExecHook) stopChanged(acct *paperAccount, p paperPosition, loss bool, old, at float64) {
	a := h.app
	if a == nil {
		return
	}
	id := a.journalPos[h.key(p.ID)]
	sym, _ := h.tradeSymbol(p.Symbol)
	kind := "target"
	if loss {
		kind = "stop"
	}
	when := time.Now().UnixMilli()
	if h.mode == "replay" {
		when = a.replayAt()
	}
	a.journal.addEvent(journalEvent{TradeID: id, AccountID: h.accountID, LedgerID: h.ledgerID, Mode: cmp.Or(h.mode, "paper"), SessionID: h.sessionID,
		Type: kind, Time: when, Symbol: sym, Side: p.Side, Qty: p.Qty, Price: at})
	if tr := a.journal.trade(id); tr != nil && tr.Status == "open" {
		tr.FinalSL, tr.FinalTP = p.SL, p.TP
		tr.UpdatedAt = time.Now().UnixMilli()
	}
	a.saveJournal()
}

func (h *paperExecHook) observe(acct *paperAccount, sym string, hi, lo float64, at int64) {
	for _, pos := range acct.Positions {
		if pos.Symbol != sym || at <= pos.Time {
			continue
		}
		tr := h.app.journal.trade(h.app.journalPos[h.key(pos.ID)])
		if tr == nil {
			continue
		}
		tr.Excursion = true
		up, down := pos.gain(hi), pos.gain(lo)
		tr.MFE, tr.MAE = max(tr.MFE, up, down), min(tr.MAE, up, down)
	}
}

// captureTradeSnapshot saves a PNG of the current chart for the trade phase
// ("entry" or "exit") and returns its name in snapshots/. It is
// "representative" when the chart shows the trade's market and timeframe,
// "reconstructed" when only a labelled card can be made. Any failure is
// recorded on the trade and never returned to the execution path.
func (a *application) captureTradeSnapshot(tradeID, phase string) (name string) {
	dir := a.snapshotsDir()
	if dir == "" {
		return ""
	}
	defer func() {
		if r := recover(); r != nil {
			a.recordSnapError(tradeID, lang.T("快照生成失败"))
			name = ""
		}
	}()
	tr := a.journal.trade(tradeID)
	if tr == nil {
		return ""
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		a.recordSnapError(tradeID, err.Error())
		return ""
	}
	kind := "representative"
	var data []byte
	var err error
	cl := a.activeCell()
	replayMatches := tr.Mode == "replay" && cl.replay.active && cl.replay.sessionID == tr.SessionID && !cl.replay.restoring()
	paperMatches := tr.Mode == "paper" && !cl.replay.active && !cl.replay.picking
	if a.chartContext != nil && a.wsPage == "" && cl.bounds.W <= 4096 && cl.bounds.H <= 4096 && strings.EqualFold(cl.symbol, tr.Symbol) &&
		cl.interval == tr.Interval && (paperMatches || replayMatches) {
		data, err = a.snapshotPNG(1)
	}
	if len(data) == 0 || len(data) > maxAttachmentBytes || err != nil {
		kind = "reconstructed"
		data, err = a.reconstructedSnapshot(tr, phase)
	}
	if err != nil || len(data) == 0 {
		if err != nil {
			a.recordSnapError(tradeID, err.Error())
		}
		return ""
	}
	base := tradeID + "-" + phase + ".png"
	if err := writeAtomic(filepath.Join(dir, base), data, 0o600); err != nil {
		a.recordSnapError(tradeID, err.Error())
		return ""
	}
	if tr = a.journal.trade(tradeID); tr != nil {
		if phase == "entry" {
			tr.EntrySnapKind = kind
		} else {
			tr.ExitSnapKind = kind
		}
	}
	return "snapshots/" + base
}

func (a *application) recordSnapError(tradeID, msg string) {
	if tr := a.journal.trade(tradeID); tr != nil {
		tr.SnapError = msg
	}
}

func (a *application) reconstructedSnapshot(tr *journalTrade, phase string) ([]byte, error) {
	return a.simpleSnapshotCard(tr, phase)
}

// rebuildJournalPos reconnects open positions of restored accounts and
// replay sessions with their open journal trades after a restart.
func (a *application) rebuildJournalPos() {
	if a.journalPos == nil {
		a.journalPos = map[string]string{}
	}
	used := map[string]bool{}
	for k, id := range a.journalPos {
		if tr := a.journal.trade(id); tr == nil || tr.Status != "open" {
			delete(a.journalPos, k)
		} else {
			used[id] = true
		}
	}
	match := func(accountID, ledgerID, mode, sessionID string, positions []paperPosition) {
		for _, p := range positions {
			h := &paperExecHook{ledgerID: ledgerID, mode: mode, sessionID: sessionID}
			key := h.key(p.ID)
			if _, ok := a.journalPos[key]; ok {
				continue
			}
			for i := range a.journal.Trades {
				tr := &a.journal.Trades[i]
				if tr.Status != "open" || used[tr.ID] || tr.AccountID != accountID || tr.Mode != mode {
					continue
				}
				if mode == "replay" && tr.SessionID != sessionID {
					continue
				}
				if mode == "paper" && tr.LedgerID != ledgerID {
					continue
				}
				if tr.PositionID == p.ID || (tr.PositionID == 0 && tr.Side == p.Side && tr.EntryTime == p.Time &&
					tr.Qty == p.Qty && tr.Entry == p.Entry && (mode == "replay" || tr.Symbol == p.Symbol)) {
					a.journalPos[key] = tr.ID
					used[tr.ID] = true
					break
				}
			}
		}
	}
	for _, acct := range a.set.Accounts.Accounts {
		match(acct.ID, acct.Ledger.LedgerID, "paper", "", acct.Ledger.Positions)
		for _, rs := range acct.Replays {
			match(acct.ID, rs.ID, "replay", rs.ID, rs.Sim.Positions)
		}
	}
}

// journalTrades returns copies of the journal's trades, newest first.
func (a *application) journalTrades() []journalTrade {
	out := slices.Clone(a.journal.Trades)
	slices.SortFunc(out, func(x, y journalTrade) int {
		return cmp.Compare(cmp.Or(y.ExitTime, y.EntryTime), cmp.Or(x.ExitTime, x.EntryTime))
	})
	return out
}

// annotateTrade replaces the user-owned annotation fields of a trade.
func (a *application) annotateTrade(id string, edit func(tr *journalTrade)) error {
	tr := a.journal.trade(id)
	if tr == nil {
		return errors.New(lang.T("交易不存在"))
	}
	edit(tr)
	tr.Tags = cleanTags(tr.Tags)
	tr.UpdatedAt = time.Now().UnixMilli()
	a.saveJournal()
	return nil
}

// addPlaybook creates a playbook entry and returns its stable ID.
func (a *application) addPlaybook(p playbookEntry) (string, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return "", errors.New(lang.T("策略名称不能为空"))
	}
	now := time.Now().UnixMilli()
	if p.ID == "" {
		p.ID = a.journal.nextName("pb-")
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if i := slices.IndexFunc(a.journal.Playbooks, func(x playbookEntry) bool { return x.ID == p.ID }); i >= 0 {
		a.journal.Playbooks[i] = p
	} else {
		a.journal.Playbooks = append(a.journal.Playbooks, p)
	}
	a.saveJournal()
	return p.ID, nil
}

func (a *application) deletePlaybook(id string) {
	a.journal.Playbooks = slices.DeleteFunc(a.journal.Playbooks, func(p playbookEntry) bool { return p.ID == id })
	for i := range a.journal.Trades {
		if a.journal.Trades[i].PlaybookID == id {
			a.journal.Trades[i].PlaybookID = ""
		}
	}
	a.saveJournal()
}

// addReview stores or updates a period review.
func (a *application) addReview(r journalReview) (string, error) {
	r.Text = strings.TrimSpace(r.Text)
	if r.Text == "" {
		return "", errors.New(lang.T("复盘内容不能为空"))
	}
	now := time.Now().UnixMilli()
	if r.ID == "" {
		r.ID = a.journal.nextName("rv-")
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = now
	}
	if i := slices.IndexFunc(a.journal.Reviews, func(x journalReview) bool { return x.ID == r.ID }); i >= 0 {
		a.journal.Reviews[i] = r
	} else {
		a.journal.Reviews = append(a.journal.Reviews, r)
	}
	a.saveJournal()
	return r.ID, nil
}

// safeAttachmentName returns a base file name under snapshots/ for a user
// attachment, rejecting traversal.
func safeAttachmentName(name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if name == "" || name == "." || name == ".." {
		return "", errors.New(lang.T("附件名称无效"))
	}
	return name, nil
}

const maxAttachmentBytes = 8 << 20

// saveAttachmentFile stores a local attachment under snapshots/ with a safe
// base name and a size limit, linking it to the trade. Only local files are
// written; nothing is uploaded.
func (a *application) saveAttachmentFile(tradeID, name string, data []byte) (journalAttachment, error) {
	tr := a.journal.trade(tradeID)
	if tr == nil {
		return journalAttachment{}, errors.New(lang.T("交易不存在"))
	}
	dir := a.snapshotsDir()
	if dir == "" {
		return journalAttachment{}, errors.New(lang.T("没有可保存的目录"))
	}
	if len(data) == 0 {
		return journalAttachment{}, errors.New(lang.T("附件为空"))
	}
	if len(data) > maxAttachmentBytes {
		return journalAttachment{}, errors.New(lang.T("附件超过 8 MB 上限"))
	}
	base, err := safeAttachmentName(name)
	if err != nil {
		return journalAttachment{}, err
	}
	lower := strings.ToLower(base)
	allowed := []string{".png", ".jpg", ".jpeg", ".txt", ".log", ".csv", ".pdf"}
	if !slices.ContainsFunc(allowed, func(ext string) bool { return strings.HasSuffix(lower, ext) }) {
		return journalAttachment{}, errors.New(lang.T("不支持的附件类型"))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return journalAttachment{}, err
	}
	att := journalAttachment{ID: a.journal.nextName("at-"), TradeID: tradeID, Name: base, Kind: "attachment", Size: int64(len(data)), CreatedAt: time.Now().UnixMilli()}
	att.File = "snapshots/" + att.ID + "-" + base
	if err := writeAtomic(filepath.Join(a.dataDir(), filepath.FromSlash(att.File)), data, 0o600); err != nil {
		return journalAttachment{}, err
	}
	a.journal.Attachments = append(a.journal.Attachments, att)
	tr.AttachmentIDs = append(tr.AttachmentIDs, att.ID)
	tr.UpdatedAt = time.Now().UnixMilli()
	a.saveJournal()
	return att, nil
}

// addAttachmentFromPicker reads a local file chosen by the user and attaches
// it to the trade.
func (a *application) addAttachmentFromPicker(tradeID string) (journalAttachment, error) {
	if a.openAttach == nil {
		return journalAttachment{}, errors.New(lang.T("无法选择文件"))
	}
	name, data, err := a.openAttach()
	if err != nil {
		return journalAttachment{}, err
	}
	if len(data) == 0 {
		return journalAttachment{}, errors.New(lang.T("附件为空"))
	}
	return a.saveAttachmentFile(tradeID, name, data)
}

func (a *application) removeAttachment(id string) {
	idx := slices.IndexFunc(a.journal.Attachments, func(x journalAttachment) bool { return x.ID == id })
	if idx >= 0 {
		name := a.journal.Attachments[idx].File
		if a.dataDir() != "" && strings.HasPrefix(name, "snapshots/") && safeBackupName(name) == nil {
			p := filepath.Join(a.dataDir(), filepath.FromSlash(name))
			_ = os.Remove(p)
		}
		a.journal.Attachments = slices.Delete(a.journal.Attachments, idx, idx+1)
	}
	for i := range a.journal.Trades {
		a.journal.Trades[i].AttachmentIDs = slices.DeleteFunc(a.journal.Trades[i].AttachmentIDs, func(x string) bool { return x == id })
	}
	a.saveJournal()
}

func (a *application) journalFiltered(f journalFilter) []journalTrade {
	out := make([]journalTrade, 0, len(a.journal.Trades))
	for _, tr := range a.journal.Trades {
		if f.matches(tr, a) {
			out = append(out, tr)
		}
	}
	slices.SortFunc(out, func(x, y journalTrade) int {
		return cmp.Compare(cmp.Or(y.ExitTime, y.EntryTime), cmp.Or(x.ExitTime, x.EntryTime))
	})
	return out
}
