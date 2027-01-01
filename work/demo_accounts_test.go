package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestDemoAccountIsolationAndPersistence(t *testing.T) {
	p:=paperSettings{Acct:newPaperAccount(10000,1)}
	id,err:=p.createDemo("Forex practice",5000,10)
	if err!=nil { t.Fatal(err) }
	if err=p.selectDemo(id);err!=nil {t.Fatal(err)}
	if p.Acct.Initial!=5000 || p.Acct.Cash!=5000 || p.Acct.Leverage!=10 {t.Fatalf("unexpected account %+v",p.Acct)}
	if !p.Acct.open("FX:EURUSD",1,.1,1.1,1000){t.Fatal("not opened")}
	if p.selectDemo(1)==nil {t.Fatal("switched with open position")}
	if !p.Acct.closeAll("FX:EURUSD",0,1.11,2000,exitManual){t.Fatal("not closed")}
	balance:=p.Acct.Cash
	if err=p.selectDemo(1);err!=nil{t.Fatal(err)}
	if p.Acct.Cash!=10000 || len(p.Acct.Trades)!=0 {t.Fatal("account contamination")}
	raw,err:=json.Marshal(p);if err!=nil{t.Fatal(err)}
	var got paperSettings
	if err=json.Unmarshal(raw,&got);err!=nil{t.Fatal(err)}
	if err=got.selectDemo(id);err!=nil{t.Fatal(err)}
	if got.Acct.Cash!=balance || len(got.Acct.Trades)!=1 {t.Fatal("trade lost after restart")}
	if !got.review(id,"paper-1","Entry confirmation","FVG") {t.Fatal("review not saved")}
	if got.journal(id)[0].Trade.Note!="Entry confirmation" {t.Fatal("note missing")}
}

func TestDemoReplayJournalIsolation(t *testing.T){
	p:=paperSettings{Acct:newPaperAccount(5000,1)}
	r:=p.startDemoReplay()
	if !r.open("",1,.5,100,1000)||!r.closeAll("",0,110,2000,exitManual){t.Fatal("replay trade not executed")}
	if !p.appendReplay(&r,"FX:EURUSD") || p.appendReplay(&r,"FX:EURUSD"){t.Fatal("bad replay deduplication")}
	if p.Acct.Cash!=5000 || len(p.Acct.Trades)!=0{t.Fatal("replay affected paper balance")}
	first:=p.journal(p.ActiveID)
	if len(first)!=1||first[0].Mode!="Replay"||first[0].Trade.Symbol!="FX:EURUSD"{t.Fatalf("bad journal %+v",first)}
	next:=p.startDemoReplay()
	if next.ReplayID==r.ReplayID{t.Fatal("reused session ID")}
}

func TestDemoValidationAndReports(t *testing.T){
	p:=paperSettings{Acct:newPaperAccount(5000,1)}
	for _,v:=range []float64{0,-1,math.Inf(1),math.NaN()}{if _,e:=p.createDemo("bad",v,1);e==nil{t.Fatalf("accepted %v",v)}}
	if _,e:=p.createDemo("Demo",5000,1);e==nil{t.Fatal("duplicate name")}
	ts:=time.Date(2027,1,1,20,0,0,0,time.UTC).UnixMilli()
	rows:=[]demoJournalRow{{"paper-1","Paper",paperTrade{ID:1,PnL:100,Fee:2,EntryTime:ts-60000,ExitTime:ts,Note:"=1+1"}},{"paper-2","Paper",paperTrade{ID:2,PnL:-50,Fee:1,EntryTime:ts,ExitTime:ts+60000}},{"replay-1-1","Replay",paperTrade{ID:1,PnL:999}}}
	r:=demoReport(rows,"Paper",5000,time.FixedZone("IST",19800))
	if r.Net!=50||r.Count!=2||r.Wins!=1||r.Losses!=1||r.GrossLoss!=50||r.Expectancy!=25||r.Days["2027-01-02"]!=50{t.Fatalf("bad report %+v",r)}
	if !strings.Contains(string(demoJournalCSV(rows)),"'=1+1"){t.Fatal("CSV formula not escaped")}
}

func TestDemoDashboardOpensAndCloses(t *testing.T){
	a:=testApp()
	tt:=newTester(a,true)
	click(t,tt,"交易工作台")
	if !a.demoHome {t.Fatal("dashboard did not open")}
	click(t,tt,"打开图表")
	if a.demoHome {t.Fatal("dashboard did not close")}
}

func TestDemoArchiveAndCommission(t *testing.T) {
	p := paperSettings{Acct: newPaperAccount(5000, 1)}
	p.initDemo()
	p.Acct.CustomFee, p.Acct.FeeRate = true, 0
	if !p.Acct.open("FX:EURUSD", 1, .1, 100, 1000) {
		t.Fatal("open failed")
	}
	if !p.Acct.closeAll("FX:EURUSD", 0, 110, 2000, exitManual) {
		t.Fatal("close failed")
	}
	if got := p.Acct.Trades[0].Fee; got != 0 {
		t.Fatalf("zero commission produced fee %v", got)
	}
	p.archivePaper()
	p.Acct.reset()
	rows := p.journal(p.ActiveID)
	if len(rows) != 1 || rows[0].Trade.PnL <= 0 {
		t.Fatalf("reset lost the archived trade: %+v", rows)
	}
	if !p.Acct.CustomFee || p.Acct.FeeRate != 0 {
		t.Fatal("reset lost custom commission setting")
	}
	if replay := p.startDemoReplay(); !replay.CustomFee || replay.FeeRate != 0 {
		t.Fatal("replay did not inherit commission setting")
	}
}
