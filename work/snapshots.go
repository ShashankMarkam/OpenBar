package main

import (
	"bytes"
	"errors"
	"image/png"
	"slices"
	"strings"
	"time"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"candle/lang"
	"candle/market"
)

// simpleSnapshotCard draws a labelled snapshot card for a trade when the live
// chart cannot be captured (another symbol shown, no bars yet, journal opened
// after the fact). It is saved as a "reconstructed" snapshot and never
// pretends to be the chart the trade was placed on.
func (a *application) simpleSnapshotCard(trade *journalTrade, phase string) ([]byte, error) {
	symbol, interval := trade.Symbol, trade.Interval
	if symbol == "" {
		return nil, errors.New(lang.T("没有可保存的图表"))
	}
	k := a.pal
	if a.chartContext == nil {
		k = chartPalette(a.set.Chart.Theme != "light", &a.set.Chart)
	}
	loc := a.set.Chart.loc()
	title := symbol
	if interval != "" {
		title += " · " + interval
	}
	phaseText := lang.T("入场")
	at, fill := trade.EntryTime, trade.Entry
	if phase == "exit" {
		phaseText = lang.T("出场")
		at, fill = trade.ExitTime, trade.Exit
	}
	lines := []string{
		lang.F("快照类型：%s", phaseText),
		lang.F("标记价格：%s", a.commaPrice(symbol, fill)),
	}
	if at != 0 {
		lines = append(lines, lang.F("时间：%s", time.UnixMilli(at).In(loc).Format("2006-01-02 15:04:05")))
	}
	bars := a.snapshotBars(symbol, interval, at)
	lines = append(lines, lang.T("此图为交易记录生成的重建快照，非当时图表截图。"))
	img := ui.Render(func() {
		ui.Box().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.Background(k.bg)).Children(func() {
			ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.Padding(24), mygostyle.Gap(8)).Children(func() {
				ui.Text(title).Style(mygostyle.FontSize(24), mygostyle.FontWeight(700), mygostyle.TextColor(k.text))
				ui.Text(lang.T("OpenBar 交易快照")).Style(mygostyle.FontSize(14), mygostyle.FontWeight(600), mygostyle.TextColor(k.accent))
				for _, ln := range lines {
					ui.Text(ln).Style(mygostyle.FontSize(14), mygostyle.TextColor(k.muted))
				}
				if len(bars) > 0 {
					ui.Box().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(240), mygostyle.Background(k.field)).
						Draw(func(p *ui.Painter, r ui.Rect) { snapshotCandles(p, r, k, bars, fill) })
				}
			})
		})
	}, 900, 520, 1)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Only use complete candles known by the execution time. In particular, do
// not use the finalized values of a replay's then-forming candle.
func (a *application) snapshotBars(symbol, interval string, at int64) []market.Bar {
	if interval == "" || at == 0 {
		return nil
	}
	for _, c := range a.allCells() {
		if !strings.EqualFold(c.symbol, symbol) || c.interval != interval {
			continue
		}
		bars := c.live()
		end := firstBarAt(bars, at)
		if end > 1 {
			// The start of the next candle is the conservative close bound.
			// Exclude the last candle before at, whose next opening may be later.
			end--
			return slices.Clone(bars[max(0, end-50):end])
		}
	}
	return nil
}

func snapshotCandles(p *ui.Painter, r ui.Rect, k palette, bars []market.Bar, fill float64) {
	lo, hi := fill, fill
	for _, bar := range bars {
		lo, hi = min(lo, bar.L), max(hi, bar.H)
	}
	if hi <= lo {
		return
	}
	y := func(value float64) float32 { return r.Y + 10 + (r.H-20)*float32((hi-value)/(hi-lo)) }
	p.Line(r.X, y(fill), r.X+r.W, y(fill), 1, k.accent)
	width := (r.W - 16) / float32(len(bars))
	for i, bar := range bars {
		x := r.X + 8 + width*(float32(i)+0.5)
		color := k.move(bar.C - bar.O)
		top, bottom := y(max(bar.C, bar.O)), y(min(bar.C, bar.O))
		p.Line(x, y(bar.H), x, y(bar.L), 1, color)
		p.Fill(ui.Rect{X: x - width/4, Y: top, W: width / 2, H: max(1, bottom-top)}, color, 0)
	}
}
