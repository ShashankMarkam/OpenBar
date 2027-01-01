package main

import (
	"fmt"
 "math"
 "candle/trading"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"candle/lang"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) openDemoHome() {
	if a.modalOpen() {return}
 a.set.Paper.initDemo()
	a.demoHome = true
	a.publishUI()
}

func (a *application) demoScreenshot() string {
	if a.file=="" || a.chartContext==nil || a.cell==nil || a.cell!=a.activeCell() { return "" }
	data,err:=a.snapshot()
	if err!=nil { return "" }
	dir:=filepath.Join(filepath.Dir(a.file),"trade-snapshots")
	if err=os.MkdirAll(dir,0700);err!=nil { return "" }
	f,err:=os.CreateTemp(dir,"trade-*.png")
	if err!=nil { return "" }
	_,err=f.Write(data)
	closeErr:=f.Close()
	if err!=nil || closeErr!=nil { _=os.Remove(f.Name());return "" }
	return filepath.Base(f.Name())
}

func (a *application) saveDemoScreenshot(name string) {
	if name=="" || filepath.Base(name)!=name { return }
	data,err:=os.ReadFile(filepath.Join(filepath.Dir(a.file),"trade-snapshots",name))
	if err!=nil { a.notify("Screenshot unavailable",err.Error());return }
	if _,err=a.saveImage(name,data);err!=nil { a.notify("Screenshot export failed",err.Error()) }
}

// Only capture an actually displayed matching market. Background fills and
// earlier replay bars must not be represented by a misleading current image.
func (a *application) captureDemoEvents(acct *paperAccount, oldSeq,oldCount int, symbol string, replay bool) {
	if a.replay.active!=replay || a.symbol!=symbol || a.cell!=a.activeCell() { return }
	for i:=range acct.Positions {
		p:=&acct.Positions[i]
		if p.ID>oldSeq && (replay || p.Symbol==symbol) { p.EntrySnapshot=a.demoScreenshot() }
	}
	for i:=oldCount;i<len(acct.Trades);i++ {
		tr:=&acct.Trades[i]
		if replay || tr.Symbol==symbol { tr.ExitSnapshot=a.demoScreenshot() }
	}
}

func (a *application) demoHomeDialog(t *ui.Theme,k palette) {
	if !a.demoHome { return }
	p:=&a.set.Paper
	p.initDemo()
	size:=ui.Current().Size()
	a.tradingModal("demo-home",func(){a.demoHome=false},func()bool{return a.demoHome},func(backdrop,panel ui.Element){
		backdrop.Style(s.Background(s.RGBA(0,0,0,.45)))
		panel.Style(s.Width(860),s.Height(680),s.Radius(10),s.Background(k.bg),s.BorderWidth(1),s.BorderColor(k.line))
		a.dialogSize(panel,size,860,680,10)
		version:=ui.NewSignal(0)
		refresh:=func(){version.Set(version.Peek()+1);a.publishUI()}
		name,capital,leverage:=ui.NewSignal(""),ui.NewSignal("5000"),ui.NewSignal("1")
 fee:=ui.NewSignal("0.04")
 profiles:=a.trading.Profiles
 if path:=a.tradingPath();path!=""&&len(profiles)==0{if all,err:=trading.LoadConfigs(path,vault);err==nil{profiles=all}}
		selected:=p.ActiveID
		mode,month,day:="Paper",time.Now().Format("2006-01"),""
		var selectedKey string
		errText:=""
		notice:=func(err error){if err!=nil{errText=err.Error()}else{errText=""};refresh()}
		ui.Column().Style(s.Width(s.Fill),s.Height(s.Fill),s.Gap(6)).Children(func(){
			dialogHeader(t,k,"交易工作台","关闭",func(){a.demoHome=false;a.publishUI()})
			ui.DynamicOn(version.Get,func(_ int){
				rows:=p.journal(selected)
				filtered:=make([]demoJournalRow,0,len(rows))
				for _,r:=range rows {
					if r.Mode!=mode {continue}
					if day!="" && time.UnixMilli(r.Trade.ExitTime).In(time.FixedZone("IST",19800)).Format("2006-01-02")!=day{continue}
					filtered=append(filtered,r)
				}
				initial:=p.Acct.Initial
				if selected!=p.ActiveID {for _,d:=range p.Demos{if d.ID==selected{initial=d.Acct.Initial;break}}}
				report:=demoReport(rows,mode,initial,time.FixedZone("IST",19800))
				title:=func(text string){ui.Text(text).Style(s.FontSize(15),s.FontWeight(600),s.TextColor(t.Text))}
				caption:=func(text string){ui.Text(text).Style(s.FontSize(12),s.TextColor(t.TextMuted))}
				button:=func(label string,click func()){ui.Button(lang.T(label)).OnClick(click)}
				header:=func(){
					ui.Column().Style(s.Width(s.Fill),s.Padding(10,18),s.Gap(8)).Children(func(){
						ui.Row().Style(s.Gap(8),s.Align(s.Center)).Children(func(){
							button("打开图表",func(){a.demoHome=false;a.publishUI()})
							button("新图表标签",func(){a.demoHome=false;a.tabAdd();a.publishUI()})
							button("自选列表",func(){a.demoHome=false;a.set.Chart.Watchlist="right";a.set.Chart.WatchFolded=false;a.save()})
							button("交易所 API",func(){a.demoHome=false;a.openTrading();a.publishUI()})
						})
						title(lang.T("交易账户"))
 for _,cfg:=range profiles{caption(tradingProfileLabel(cfg))}
 title(lang.T("模拟账户"))
						acctRow:=func(id uint64,n string,acct paperAccount){
							ui.Row().Key(fmt.Sprintf("demo-account-%d",id)).Style(s.Width(s.Fill),s.Gap(8),s.Align(s.Center),s.Padding(6),s.Radius(6),s.Background(k.field)).Children(func(){
								ui.Text(n).Style(s.Grow(1),s.MinWidth(0),s.SingleLine(true),s.FontSize(14),s.TextColor(t.Text))
								caption(formatUSD(acct.Cash))
								if id==p.ActiveID{caption(lang.T("当前账户"))}else{
									button("设为当前账户",func(){if a.replay.active {errText="End the current replay before switching accounts.";refresh();return};e:=p.selectDemo(id);if e==nil{a.save();a.watchQuotes()};notice(e)})
								}
								button("查看报告",func(){selected=id;selectedKey="";day="";refresh()})
							})
						}
						acctRow(p.ActiveID,p.ActiveName,p.Acct)
						for _,d:=range p.Demos{acctRow(d.ID,d.Name,d.Acct)}
						ui.Row().Style(s.Width(s.Fill),s.Gap(8),s.Align(s.Center)).Children(func(){
							ui.TextInput(name).Key("demo-name").Placeholder(lang.T("账户名称")).Style(s.Grow(1),s.MinWidth(0),s.Height(30))
							ui.TextInput(capital).Key("demo-capital").Placeholder(lang.T("初始资金")).Style(s.Width(100),s.Height(30))
							ui.TextInput(leverage).Key("demo-leverage").Placeholder(lang.T("杠杆")).Style(s.Width(70),s.Height(30))
 ui.TextInput(fee).Key("demo-fee").Label(lang.T("手续费百分比")).Placeholder(lang.T("手续费百分比")).Style(s.Width(80),s.Height(30))
							button("创建模拟账户",func(){
								c,e:=strconv.ParseFloat(strings.TrimSpace(capital.Peek()),64)
								l,le:=strconv.ParseFloat(strings.TrimSpace(leverage.Peek()),64)
								f,fe:=strconv.ParseFloat(strings.TrimSpace(fee.Peek()),64)
 if e!=nil || le!=nil || fe!=nil || math.IsNaN(f)||math.IsInf(f,0)||f<0||f>5{errText="Enter valid capital, leverage and fee (0–5%).";refresh();return}
								id,e:=p.createDemo(name.Peek(),c,l)
								if e==nil{for i:=range p.Demos{if p.Demos[i].ID==id{p.Demos[i].Acct.CustomFee=true;p.Demos[i].Acct.FeeRate=f/100}};selected=id;name.Set("");a.save()}
								notice(e)
							})
						})
						if errText!=""{ui.Text(errText).Style(s.TextColor(k.down),s.FontSize(12))}
						title(lang.T("交易日志"))
						ui.Row().Style(s.Gap(8),s.Align(s.Center)).Children(func(){
							button("模拟交易",func(){mode="Paper";day="";selectedKey="";refresh()})
							button("回放交易",func(){mode="Replay";day="";selectedKey="";refresh()})
							caption(mode)
							ui.Box().Style(s.Grow(1))
							button("导出 CSV",func(){a.exportDemoJournal(filtered)})
						})
						pf:="—"
						if report.GrossLoss>0{pf=fmt.Sprintf("%.2f",report.GrossWin/report.GrossLoss)}else if report.GrossWin>0{pf="∞"}
						wr:=0.0;if report.Count>0{wr=float64(report.Wins)/float64(report.Count)*100}
						ui.Row().Style(s.Width(s.Fill),s.Gap(16)).Children(func(){
							caption(fmt.Sprintf("%s %s",lang.T("净盈亏"),formatSignedUSD(report.Net)))
							caption(fmt.Sprintf("%s %.1f%%",lang.T("胜率"),wr))
							caption(fmt.Sprintf("%s %s",lang.T("盈亏比"),pf))
							if mode=="Paper"{caption(fmt.Sprintf("Closed-trade drawdown %.2f%%",report.MaxDrawdown))}
						})
						caption(fmt.Sprintf("%s %d · %s %s · %s %s",lang.T("交易笔数"),report.Count,lang.T("手续费"),formatUSD(report.Fees),lang.T("期望值"),formatSignedUSD(report.Expectancy)))
						ui.Row().Style(s.Gap(12)).Children(func(){
							for _,session:=range []string{"Asia","London","New York"}{caption(session+" "+formatSignedUSD(report.Sessions[session]))}
						})
						title(lang.T("交易日历"))
						ui.Row().Style(s.Gap(8),s.Align(s.Center)).Children(func(){
							button("←",func(){if m,e:=time.Parse("2006-01",month);e==nil{month=m.AddDate(0,-1,0).Format("2006-01")};day="";refresh()})
							caption(month)
							button("→",func(){if m,e:=time.Parse("2006-01",month);e==nil{month=m.AddDate(0,1,0).Format("2006-01")};day="";refresh()})
							button("全部交易",func(){day="";refresh()})
							caption(day)
						})
						if m,e:=time.Parse("2006-01",month);e==nil {
							start:=m.AddDate(0,0,-(int(m.Weekday())+6)%7)
							for week:=0;week<6;week++{
								ui.Row().Style(s.Width(s.Fill),s.Gap(4)).Children(func(){
									for d:=0;d<7;d++{
										date:=start.AddDate(0,0,week*7+d)
										key:=date.Format("2006-01-02")
										if date.Month()!=m.Month(){ui.Box().Style(s.Grow(1),s.MinWidth(0));continue}
										value:=report.Days[key]
										el:=ui.ButtonBase().Key("demo-day-"+key).Style(s.Grow(1),s.MinWidth(0),s.Height(32),s.Radius(4),s.Background(k.field))
										el.Children(func(){
											ui.Text(fmt.Sprintf("%d · %s",date.Day(),formatCompactSignedUSD(value))).Style(s.FontSize(11),s.TextColor(k.move(value)),s.SingleLine(true))
										}).OnClick(func(){day=key;selectedKey="";refresh()})
									}
								})
							}
						}
						if selectedKey!=""{
							for _,r:=range rows{if r.Key!=selectedKey{continue};tr:=r.Trade
								title(tr.Symbol+" · "+formatSignedUSD(tr.PnL))
								caption(fmt.Sprintf("%s %.6g → %.6g · %s %.6g · SL %.6g · TP %.6g",sideText(tr.Side),tr.Entry,tr.Exit,lang.T("数量"),tr.Qty,tr.SL,tr.TP))
								note,tags:=ui.NewSignal(tr.Note),ui.NewSignal(tr.Tags)
								ui.TextInput(note).Placeholder(lang.T("交易笔记")).Style(s.Width(s.Fill),s.Height(34))
								ui.TextInput(tags).Placeholder(lang.T("交易标签")).Style(s.Width(s.Fill),s.Height(30))
								ui.Row().Style(s.Gap(8)).Children(func(){
									button("保存笔记",func(){if p.review(selected,selectedKey,note.Peek(),tags.Peek()){a.save();refresh()}})
									if tr.EntrySnapshot!=""{button("开仓截图",func(){a.saveDemoScreenshot(tr.EntrySnapshot)})}
									if tr.ExitSnapshot!=""{button("平仓截图",func(){a.saveDemoScreenshot(tr.ExitSnapshot)})}
									if tr.EntrySnapshot==""||tr.ExitSnapshot==""{caption(lang.T("部分截图不可用"))}
								})
								break
							}
						}
						title(lang.T("成交记录"))
					})
				}
				ids:=make(map[string]int,len(filtered))
				for i,r:=range filtered{ids[r.Key]=i+1}
				tradeReport(func()[]demoJournalRow{return filtered},func(r demoJournalRow)int{return ids[r.Key]},header,func(r demoJournalRow){
					tr:=r.Trade
					ui.Row().Style(s.Width(s.Fill),s.Padding(4,18),s.Gap(8),s.Align(s.Center)).Children(func(){
						caption(time.UnixMilli(tr.ExitTime).In(time.FixedZone("IST",19800)).Format("02 Jan 15:04"))
						ui.Text(tr.Symbol).Style(s.Grow(1),s.MinWidth(0),s.SingleLine(true))
						caption(sideText(tr.Side))
						caption(fmt.Sprintf("%.6g → %.6g",tr.Entry,tr.Exit))
						ui.Text(formatSignedUSD(tr.PnL)).Style(s.TextColor(k.move(tr.PnL)),s.FontWeight(600))
						button("查看",func(){selectedKey=r.Key;refresh()})
					})
				})
			})
		})
	})
}

func (a *application) exportDemoJournal(rows []demoJournalRow) {
	data:=demoJournalCSV(rows)
	if _,err:=a.saveCSV("trade-journal.csv",data);err!=nil{a.notify("Journal export failed",err.Error())}
}

