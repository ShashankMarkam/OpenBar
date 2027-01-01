package main

import (
	"errors"
	"bytes"
	"encoding/csv"
	"strconv"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// The active account remains in Acct for compatibility with the paper engine
// and old settings files. Inactive accounts retain their own ledger and marks.
type demoProfile struct {
	ID uint64
	Name string
	Acct paperAccount
}
type demoReplayTrade struct {
	AccountID, SessionID uint64
	Trade paperTrade
}

type demoArchivedTrade struct {
 AccountID, ArchiveID uint64
 Trade paperTrade
}

func (p *paperSettings) archivePaper() {
 p.initDemo()
 if len(p.Acct.Trades)==0{return}
 p.NextArchiveID++
 for _,tr:=range p.Acct.Trades{p.ArchiveJournal=append(p.ArchiveJournal,demoArchivedTrade{p.ActiveID,p.NextArchiveID,tr})}
}

func (p *paperSettings) initDemo() {
	if p.ActiveID == 0 {
		p.ActiveID = 1
		p.ActiveName = "Demo"
	}
	p.NextDemoID = max(p.NextDemoID, p.ActiveID)
	for i := range p.Demos {
		p.NextDemoID = max(p.NextDemoID, p.Demos[i].ID)
		p.Demos[i].Acct.fix()
	}
	for _, r := range p.ReplayJournal {
		p.NextReplayID = max(p.NextReplayID, r.SessionID)
	}
}

func (p *paperSettings) createDemo(name string, capital, leverage float64) (uint64, error) {
	p.initDemo()
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return 0, errors.New("Enter an account name (1–80 characters).")
	}
	if math.IsNaN(capital) || math.IsInf(capital, 0) || capital <= 0 {
		return 0, errors.New("Starting balance must be a positive finite number.")
	}
	if !slices.Contains(paperLeverages, leverage) {
		return 0, errors.New("Choose a supported leverage.")
	}
	if strings.EqualFold(name, p.ActiveName) {
		return 0, errors.New("An account with that name already exists.")
	}
	for _, d := range p.Demos {
		if strings.EqualFold(d.Name, name) {
			return 0, errors.New("An account with that name already exists.")
		}
	}
	p.NextDemoID++
	d := demoProfile{ID:p.NextDemoID, Name:name, Acct:newPaperAccount(capital, leverage)}
	p.Demos = append(p.Demos,d)
	return d.ID,nil
}

func (p *paperSettings) selectDemo(id uint64) error {
	p.initDemo()
	if p.ActiveID == id { return nil }
	// Do not abandon orders/positions: only the active account is subscribed
	// to prices by the legacy paper engine.
	if p.Acct.busy() {
		return errors.New("Close positions and cancel pending orders before switching accounts.")
	}
	for i, d := range p.Demos {
		if d.ID != id { continue }
		if d.Acct.busy() {
			return errors.New("This account holds unmonitored positions or orders.")
		}
		p.Acct.ReportOpen = false
		p.Demos[i] = demoProfile{ID:p.ActiveID, Name:p.ActiveName, Acct:p.Acct}
		p.ActiveID, p.ActiveName, p.Acct = d.ID, d.Name, d.Acct
		p.Acct.ReportOpen = false
		return nil
	}
	return errors.New("Account not found.")
}

func (p *paperSettings) startDemoReplay() paperAccount {
	p.initDemo()
	p.NextReplayID++
	r := newPaperAccount(p.Acct.Initial,p.Acct.Leverage)
	r.DemoID, r.ReplayID = p.ActiveID,p.NextReplayID
 r.CustomFee,r.FeeRate=p.Acct.CustomFee,p.Acct.FeeRate
	return r
}

// appendReplay is idempotent across repeated steps, timeframe changes and
// saves. A replay's result is journaled, never credited to the live-paper cash.
func (p *paperSettings) appendReplay(r *paperAccount, symbol string) bool {
	if r.ReplayID == 0 || r.DemoID == 0 { return false }
	changed := false
	for _, tr := range r.Trades {
		if slices.ContainsFunc(p.ReplayJournal, func(j demoReplayTrade) bool {
			return j.AccountID == r.DemoID && j.SessionID == r.ReplayID && j.Trade.ID == tr.ID
		}) { continue }
		tr.Symbol = symbol
		p.ReplayJournal = append(p.ReplayJournal,demoReplayTrade{AccountID:r.DemoID,SessionID:r.ReplayID,Trade:tr})
		changed = true
	}
	return changed
}

type demoJournalRow struct {
	Key string
	Mode string
	Trade paperTrade
}

func (p *paperSettings) journal(id uint64) []demoJournalRow {
	p.initDemo()
	var trades []paperTrade
	if id == p.ActiveID { trades = p.Acct.Trades } else {
		for _, d := range p.Demos { if d.ID == id { trades = d.Acct.Trades; break } }
	}
	rows := make([]demoJournalRow,0,len(trades))
	for _, tr := range trades { rows = append(rows,demoJournalRow{fmt.Sprintf("paper-%d",tr.ID),"Paper",tr}) }
	for _, j := range p.ArchiveJournal {
 if j.AccountID==id{rows=append(rows,demoJournalRow{fmt.Sprintf("archive-%d-%d",j.ArchiveID,j.Trade.ID),"Paper",j.Trade})}
 }
 for _, j := range p.ReplayJournal {
		if j.AccountID == id { rows = append(rows,demoJournalRow{fmt.Sprintf("replay-%d-%d",j.SessionID,j.Trade.ID),"Replay",j.Trade}) }
	}
	slices.SortStableFunc(rows,func(a,b demoJournalRow) int {
		if a.Trade.ExitTime < b.Trade.ExitTime { return -1 }
		if a.Trade.ExitTime > b.Trade.ExitTime { return 1 }
		return strings.Compare(a.Key,b.Key)
	})
	return rows
}

func (p *paperSettings) review(id uint64,key,note,tags string) bool {
	if id == p.ActiveID {
		for i := range p.Acct.Trades {
			tr := &p.Acct.Trades[i]
			if fmt.Sprintf("paper-%d",tr.ID)==key { tr.Note,tr.Tags=note,tags; return true }
		}
	} else {
		for i := range p.Demos {
			d := &p.Demos[i]
			if d.ID != id { continue }
			for j := range d.Acct.Trades {
				tr := &d.Acct.Trades[j]
				if fmt.Sprintf("paper-%d",tr.ID)==key { tr.Note,tr.Tags=note,tags; return true }
			}
		}
	}
	for i:=range p.ArchiveJournal{j:=&p.ArchiveJournal[i];if j.AccountID==id&&fmt.Sprintf("archive-%d-%d",j.ArchiveID,j.Trade.ID)==key{j.Trade.Note,j.Trade.Tags=note,tags;return true}}
 for i := range p.ReplayJournal {
		j := &p.ReplayJournal[i]
		if j.AccountID==id && fmt.Sprintf("replay-%d-%d",j.SessionID,j.Trade.ID)==key {
			j.Trade.Note,j.Trade.Tags=note,tags
			return true
		}
	}
	return false
}

type demoAnalytics struct {
	Count, Wins, Losses, Breakeven, LongestWin, LongestLoss int
	Net, GrossWin, GrossLoss, Fees, Expectancy, AvgHoldMinutes, MaxDrawdown float64
	Days map[string]float64
	Sessions map[string]float64
	Symbols map[string]float64
}

func demoReport(rows []demoJournalRow,mode string,initial float64,zone *time.Location) demoAnalytics {
	if zone==nil { zone=time.UTC }
	s := demoAnalytics{Days:map[string]float64{},Sessions:map[string]float64{},Symbols:map[string]float64{}}
	win,loss:=0,0
	curve,peak:=initial,initial
	for _, row:=range rows {
		if mode!="" && row.Mode!=mode { continue }
		tr:=row.Trade
		s.Count++; s.Net+=tr.PnL; s.Fees+=tr.Fee
		switch {
		case tr.PnL>0: s.Wins++; s.GrossWin+=tr.PnL; win++; loss=0
		case tr.PnL<0: s.Losses++; s.GrossLoss-=tr.PnL; loss++; win=0
		default: s.Breakeven++;win,loss=0,0
		}
		s.LongestWin=max(s.LongestWin,win);s.LongestLoss=max(s.LongestLoss,loss)
		s.AvgHoldMinutes+=float64(max(int64(0),tr.ExitTime-tr.EntryTime))/60000
		t:=time.UnixMilli(tr.ExitTime).In(zone)
		s.Days[t.Format("2006-01-02")]+=tr.PnL
		entry:=time.UnixMilli(tr.EntryTime).In(time.FixedZone("IST",19800))
		minute:=entry.Hour()*60+entry.Minute()
		session:="New York"
		if minute>=330 && minute<750 { session="Asia" } else if minute>=750 && minute<1140 { session="London" }
		s.Sessions[session]+=tr.PnL
		s.Symbols[tr.Symbol]+=tr.PnL
		curve+=tr.PnL; peak=max(peak,curve)
		if peak>0 { s.MaxDrawdown=max(s.MaxDrawdown,(peak-curve)/peak*100) }
	}
	if s.Count>0 { s.Expectancy=s.Net/float64(s.Count); s.AvgHoldMinutes/=float64(s.Count) }
	return s
}


func demoJournalCSV(rows []demoJournalRow) []byte {
	var b bytes.Buffer
	w:=csv.NewWriter(&b)
	_ = w.Write([]string{"id","mode","symbol","side","entry","exit","quantity","net_pnl","fees","entry_time_utc","exit_time_utc","stop_loss","take_profit","note","tags","entry_snapshot","exit_snapshot"})
	safe:=func(v string)string{if len(v)>0 && strings.ContainsRune("=+-@\t\r",rune(v[0])){return "'"+v};return v}
	f:=func(v float64)string{return strconv.FormatFloat(v,'f',-1,64)}
	for _,r:=range rows{t:=r.Trade;_ = w.Write([]string{r.Key,r.Mode,safe(t.Symbol),strconv.Itoa(t.Side),f(t.Entry),f(t.Exit),f(t.Qty),f(t.PnL),f(t.Fee),time.UnixMilli(t.EntryTime).UTC().Format(time.RFC3339Nano),time.UnixMilli(t.ExitTime).UTC().Format(time.RFC3339Nano),f(t.SL),f(t.TP),safe(t.Note),safe(t.Tags),t.EntrySnapshot,t.ExitSnapshot})}
	w.Flush()
	return b.Bytes()
}
