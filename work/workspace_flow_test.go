package main

import (
	"archive/zip"
	"bytes"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"candle/lang"

	"github.com/egoist/mygo/ui"
)

func testDemoConfig(name string) demoConfig {
	return demoConfig{Name: name, Currency: "USD", StartingBalance: 5000, Leverage: 2,
		OrderSize: 0.1, FeeMode: "percent", FeeRate: 0.001, Timezone: "Asia/Kolkata"}
}

func TestWorkspaceStartupAndNativeTabs(t *testing.T) {
	language := lang.Shown()
	lang.Set("en")
	t.Cleanup(func() { lang.Set(language) })
	for _, dark := range []bool{false, true} {
		a := testApp()
		first := a.cell
		a.start()
		a.loading, a.bars = false, fakeBars(600, 3_600_000)
		month := time.Date(2026, time.May, 1, 15, 0, 0, 0, time.UTC)
		a.ws.month = month
		for i, result := range []float64{32, -18, 46, 8, 22, -11, 35, 13, -9, 53, 26, 12} {
			at := month.AddDate(0, 0, i*2).UnixMilli()
			a.changePaper(func(l *paperAccount) bool {
				return l.fill("BTCUSDT", 1, 2, 100, at) &&
					l.closeAll("BTCUSDT", 0, 100+result, at+int64(time.Hour/time.Millisecond), exitManual)
			})
		}
		theme := "light"
		if dark {
			theme = "dark"
		}
		tt := newTester(a, dark)
		shot(t, tt, "workspace-home-"+theme)
		if a.wsPage != "home" || a.tabs[a.visibleTab()].Kind != "home" || a.cell != first {
			t.Fatal("startup should show a real Home tab over the existing chart")
		}
		click(t, tt, pageName("journal"))
		if a.wsPage != "journal" {
			t.Fatal("Journal did not open")
		}
		shot(t, tt, "workspace-journal-"+theme)
		click(t, tt, pageName("analytics"))
		if _, ok := tt.Find(lang.T("最近 30 天每日净盈亏")); !ok {
			t.Fatal("daily P&L chart did not render from the closed trades")
		}
		shot(t, tt, "workspace-analytics-"+theme)
		click(t, tt, pageName("calendar"))
		fill := a.journal.Trades[0]
		date := time.UnixMilli(fill.ExitTime).UTC().Format(time.DateOnly)
		click(t, tt, lang.F("%s · %d 笔 · %s", date, 1, moneyText(fill.NetPnL)))
		if a.ws.day != date {
			t.Fatal("calendar did not select the actual close date")
		}
		a.ws.day = ""
		a.workspaceChanged(nil)
		tt.Frame()
		shot(t, tt, "workspace-calendar-"+theme)
		click(t, tt, pageName("tools"))
		click(t, tt, lang.T("模拟挑战"))
		click(t, tt, lang.T("备份与恢复"))
		click(t, tt, pageName("watch"))
		click(t, tt, pageName(""))
		if a.wsPage != "" || a.cell != first || len(a.tabs[0].cells) != 1 {
			t.Fatal("returning to Charts changed the chart tab")
		}
		shot(t, tt, "workspace-chart-"+theme)
		tt.Resize(390, 700)
		tt.Frame()
		click(t, tt, pageName("home"))
		if _, ok := tt.Find(lang.T("新建模拟账户")); !ok {
			t.Fatal("Home actions disappeared in a narrow window")
		}
		shot(t, tt, "workspace-narrow-"+theme)
	}
}

func TestWorkspaceLaunchChartsPreference(t *testing.T) {
	a := testApp()
	a.set.LaunchCharts = true
	a.start()
	tt := newTester(a, false)
	if a.wsPage != "" {
		t.Fatal("LaunchCharts should skip Home")
	}
	click(t, tt, pageName("home"))
	if a.wsPage != "home" {
		t.Fatal("Home is not accessible from a chart-first launch")
	}
}

func TestWorkspaceDemoLifecycleAndJournalOnRestart(t *testing.T) {
	a := testApp()
	a.file = filepath.Join(t.TempDir(), "settings.json")
	original := a.activeAccountID()
	demo, err := a.createDemoAccount(testDemoConfig("Practice A"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.createDemoAccount(testDemoConfig("practice a")); err == nil {
		t.Fatal("duplicate account name accepted")
	}
	now := time.Date(2024, 2, 29, 18, 0, 0, 0, time.UTC)
	a.changePaper(func(ledger *paperAccount) bool {
		return ledger.fill("BTCUSDT", 1, 2, 100, now.UnixMilli())
	})
	if err := a.selectDemoAccount(original); err == nil {
		t.Fatal("switched away from a busy ledger")
	}
	a.changePaper(func(ledger *paperAccount) bool {
		return ledger.closeAll("BTCUSDT", 0, 110, now.Add(time.Hour).UnixMilli(), exitManual)
	})
	if len(a.journal.Trades) != 1 {
		t.Fatalf("got %d journal records", len(a.journal.Trades))
	}
	tr := a.journal.Trades[0]
	if tr.Status != "closed" || tr.AccountID != demo.ID || tr.LedgerID == "" ||
		math.Abs(tr.NetPnL-19.58) > 1e-9 || math.Abs(tr.Fee-.42) > 1e-9 {
		t.Fatalf("incorrect journal attribution or P&L: %+v", tr)
	}
	b := testAppFrom(loadSettings(a.file))
	b.file = a.file
	b.loadJournal()
	b.rebuildJournalPos()
	if b.activeAccountID() != demo.ID || b.set.Paper.Acct.Cash != a.set.Paper.Acct.Cash {
		t.Fatal("active ledger was not restored")
	}
	if err := b.annotateTrade(tr.ID, func(tr *journalTrade) { tr.Note, tr.Tags = "Plan followed", []string{"FVG", "FVG"} }); err != nil {
		t.Fatal(err)
	}
	if err := b.resetDemoAccount(demo.ID, false); err != nil {
		t.Fatal(err)
	}
	b.loadJournal()
	record := b.journal.trade(tr.ID)
	if record == nil || record.Note != "Plan followed" || len(record.Tags) != 1 || b.set.Paper.Acct.Cash != 5000 {
		t.Fatalf("reset did not preserve annotations or restore capital: %+v", record)
	}
	if err := b.archiveDemoAccount(demo.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.restoreDemoAccount(demo.ID); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceJournalInspectorAndNotes(t *testing.T) {
	a := testApp()
	a.openPage("journal")
	a.changePaper(func(ledger *paperAccount) bool { return ledger.fill(a.symbol, 1, 1, 100, time.Now().UnixMilli()) })
	id := a.journal.Trades[0].ID
	tt := newTester(a, true)
	click(t, tt, wsTradeLabel(a.journal.Trades[0], time.UTC))
	if a.ws.trade != id {
		t.Fatal("click did not select the trade inspector")
	}
	tt.Scroll(ui.Point{X: 500, Y: 650}, 0, 1700)
	tt.Frame()
	if _, ok := tt.Find(lang.T("保存笔记")); !ok {
		t.Fatal("trade annotation form is unavailable")
	}
}

func TestWorkspaceAnalyticsCalendarDSTAndExports(t *testing.T) {
	a := testApp()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	id := a.activeAccountID()
	at := time.Date(2024, 3, 10, 23, 45, 0, 0, loc)
	a.journal.Trades = []journalTrade{
		{ID: "x", AccountID: id, Mode: "paper", Symbol: "=UNSAFE()", EntryTime: at.Add(-time.Hour).UnixMilli(), ExitTime: at.UnixMilli(), Status: "closed", NetPnL: 75, Fee: 2},
		{ID: "y", AccountID: id, Mode: "replay", ExitTime: at.UnixMilli(), Status: "closed", NetPnL: 500},
	}
	from, to, err := wsDateRange("2024-03-10", "2024-03-10", loc)
	if err != nil || to+1-from != (23*time.Hour).Milliseconds() {
		t.Fatalf("incorrect DST calendar-day boundaries: %d..%d (%v)", from, to, err)
	}
	filter := journalFilter{AccountID: id, Mode: "paper", From: from, To: to, Location: loc}
	report := a.analytics(filter)
	cal := pnlCalendar(a.journal.Trades, filter, 2024, time.March, loc)
	if report.Metrics.NetPnL != 75 || cal.Total != 75 || cal.Days["2024-03-10"].Trades != 1 {
		t.Fatalf("filtered report and calendar disagree: report=%+v calendar=%+v", report.Metrics, cal)
	}
	if csv := analyticsCSV(report); !bytes.Contains(csv, []byte("'=UNSAFE()")) {
		t.Fatal("CSV sheet formula protection missing")
	}
	if xlsx, err := analyticsXLSX(report); err != nil || !bytes.HasPrefix(xlsx, []byte("PK")) {
		t.Fatalf("invalid spreadsheet: %v", err)
	}
	if pdf := analyticsPDF(report); !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("invalid PDF signature")
	}
}

func TestWorkspaceBackupIntegrityAndRollback(t *testing.T) {
	a := testApp()
	a.file = filepath.Join(t.TempDir(), "settings.json")
	a.set.LocalAPIKey = "fixture-not-a-real-key"
	demo, err := a.createDemoAccount(testDemoConfig("Backed up demo"))
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := a.buildBackup(false)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := parseBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Settings.LocalAPIKey != "" {
		t.Fatal("backup included a local API key")
	}
	var invalid bytes.Buffer
	w := zip.NewWriter(&invalid)
	file, err := w.Create("../outside")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte("traversal fixture"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := parseBackup(invalid.Bytes()); err == nil {
		t.Fatal("restore accepted a traversal path")
	}
	if err := a.editDemoAccount(demo.ID, testDemoConfig("Changed demo")); err != nil {
		t.Fatal(err)
	}
	if err := a.applyBackup(bundle, "replace"); err != nil {
		t.Fatal(err)
	}
	if a.activeConfig().Name != "Backed up demo" || a.set.LocalAPIKey != "fixture-not-a-real-key" {
		t.Fatal("replace failed to restore the account or preserve the machine key")
	}
	if err := a.rollbackRestore(); err != nil || a.activeConfig().Name != "Changed demo" {
		t.Fatalf("cannot roll back with the old account intact: %v", err)
	}
	if _, err := os.Stat(a.file); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceSizingAndPracticeRules(t *testing.T) {
	r := calcPositionSize(sizingInput{Balance: 5000, RiskPct: 1, Entry: 100, Stop: 95, Side: 1, Leverage: 1, LotSize: 1, FeeRate: .001})
	if r.Err != "" || r.QtyRounded != 9 || math.Abs(r.FeeEstimate-1.755) > 1e-9 {
		t.Fatalf("invalid round-trip fee or sizing: %+v", r)
	}
	wrongSide := calcPositionSize(sizingInput{Balance: 5000, RiskPct: 1, Entry: 100, Stop: 102, Side: 1})
	if wrongSide.Err == "" {
		t.Fatal("wrong-side stop accepted")
	}
	ledger := newPaperAccount(5000, 1)
	ledger.Cash, ledger.LedgerID = 4750, "current"
	at := time.Now()
	trades := []journalTrade{
		{AccountID: "local", LedgerID: "old", Status: "closed", ExitTime: at.UnixMilli(), NetPnL: -200},
		{AccountID: "local", LedgerID: "current", Status: "closed", ExitTime: at.UnixMilli(), NetPnL: -250},
	}
	got := evaluateProp(propRules{Enabled: true, MaxDailyLossPct: 5}, demoAccount{ID: "local", Ledger: ledger}, trades, at)
	if !got.Breached || got.DailyLoss != 250 {
		t.Fatalf("daily equality or ledger scope is wrong: %+v", got)
	}
}

func TestWorkspaceReplayPortfolioResume(t *testing.T) {
	a := testApp()
	a.file = filepath.Join(t.TempDir(), "settings.json")
	bars := a.live()
	a.cutAt(200)
	id := a.replay.sessionID
	a.replayOrder(1)
	if id == "" || len(a.replay.sim.Positions) != 1 || len(a.set.Paper.Acct.Positions) != 0 {
		t.Fatal("replay order did not stay in a separate portfolio")
	}
	a.exitReplay()
	b := testAppFrom(loadSettings(a.file))
	b.file = a.file
	b.loadJournal()
	b.rebuildJournalPos()
	if err := b.resumeReplaySession(id); err != nil {
		t.Fatal(err)
	}
	if len(b.bars) != 201 || b.bars[200].T != bars[200].T || len(b.replay.sim.Positions) != 1 {
		t.Fatal("replay did not retain the cursor and position")
	}
	b.replayFlatten()
	if len(b.journal.Trades) != 1 || b.journal.Trades[0].Status != "closed" {
		t.Fatal("resumed fill was not linked to its original journal entry")
	}
}

func TestWorkspaceAccountEditorIsNative(t *testing.T) {
	a := testApp()
	a.openPage("home")
	tt := newTester(a, false)
	click(t, tt, lang.T("新建模拟账户"))
	if _, ok := tt.Find(lang.T("账户名称")); !ok {
		t.Fatalf("%s was not rendered", lang.T("账户名称"))
	}
}

func TestWorkspaceMigratesLegacyTradeHistoryOnce(t *testing.T) {
	set := defaultSettings()
	ledger := newPaperAccount(5000, 1)
	if !ledger.fill("BTCUSDT", 1, 1, 100, 1000) || !ledger.closeAll("BTCUSDT", 0, 101, 2000, exitManual) {
		t.Fatal("fixture execution failed")
	}
	if !ledger.fill("BTCUSDT", 1, 1, 99, 3000) {
		t.Fatal("fixture open position failed")
	}
	set.Paper.Acct = ledger
	a := testAppFrom(set)
	a.file = filepath.Join(t.TempDir(), "settings.json")
	a.saveJournal()
	a.save()
	for i := 0; i < 2; i++ {
		b := testAppFrom(loadSettings(a.file))
		b.file = a.file
		b.loadJournal()
		b.importLegacyJournal()
		b.rebuildJournalPos()
		if b.activeAccountID() != legacyAccountID || len(b.journal.Trades) != 2 || len(b.journalPos) != 1 {
			t.Fatalf("legacy position or closed trade was lost or duplicated: %+v", b.journal.Trades)
		}
	}
}

func TestWorkspaceReconstructedSnapshotExcludesUnfinishedCandles(t *testing.T) {
	a := testApp()
	a.file = filepath.Join(t.TempDir(), "settings.json")
	event := a.bars[450].T + a.intervalMs()/2
	bars := a.snapshotBars(a.symbol, a.interval, event)
	if len(bars) != 50 || bars[len(bars)-1].T >= a.bars[450].T {
		t.Fatalf("snapshot used incomplete or future candles")
	}
	a.changePaper(func(ledger *paperAccount) bool {
		return ledger.fill(a.symbol, 1, 1, 100, event)
	})
	trade := a.journal.Trades[0]
	if trade.EntrySnapKind != "reconstructed" || trade.EntrySnapshot == "" {
		t.Fatalf("no labeled entry snapshot: %+v", trade)
	}
	file, err := os.Open(filepath.Join(a.dataDir(), filepath.FromSlash(trade.EntrySnapshot)))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := png.DecodeConfig(file); err != nil {
		t.Fatalf("invalid snapshot: %v", err)
	}
}
