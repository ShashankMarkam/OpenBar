# Trading workspace (development preview)

This first increment keeps the existing native chart and exchange execution
paths. Home opens at desktop launch; the title bar and Tools menu reopen it.
It adds named demo accounts, configurable starting USD balance, supported
leverage and a fee percentage. Switching is refused while the current paper
account has open positions or orders; inactive balances do not receive quotes.

The journal is account-scoped. Paper and historical replay are separate modes:
a new replay starts with the selected demo's configured balance and leverage.
Its closed trades are indexed by account, session and trade ID and persisted
after a close or a replay step that closes positions; replay P&L never changes
the paper cash balance. Existing closed paper records are archived on reset.
Open replay positions and a resumable replay timeline are not persisted.

Chart screenshots are best effort, saved as local PNGs in trade-snapshots
beside settings.json; no current chart image substitutes for a different
background market. Captures may be unavailable if there is no rendered
chart; the journal shows this explicitly. Notes and tags are saved per
closed trade. CSV export retains trade metadata and escapes formula-like
user text. The calendar groups by close date in IST and session breakdown
uses entry time in IST. Profit factor uses net winning/loss trades.
Closed-trade drawdown is not an intraday equity drawdown.

The existing live exchange management and reports remain accessible; this
increment does not alter real order execution or promise a complete broker
history. This is a draft for verification rather than a production release.

## Follow-up scope
- Persistent replay portfolios with resumable open positions; exact historical
  fill-time and background-chart snapshots.
- Native home/report tabs rather than a modal; responsive narrow/mobile
  layouts, existing chart and watchlist tabs retained.
- Fully reconciled per-broker journal, live account equity and execution
  screenshots; no inferred fills when exchange history is incomplete.
- Spread/slippage and asset-specific sizing, risk and prop-firm simulation,
  period reviews, multi-strategy analytics and complete XLSX/PDF backup.
- MFE/MAE, planned risk/reward, risk-adjusted returns, advanced analytics
  and attachments. Do not synthesize values that are unavailable from fills.

## Verification
Run the existing offline Go and native headless UI suite in work/,
including TestDemoAccountIsolationAndPersistence, TestDemoReplayJournalIsolation,
TestDemoValidationAndReports and TestDemoDashboardOpensAndCloses. Run the
existing platform cross-builds. The editing environment lacked the required
Go compiler; these checks are pending CI.
