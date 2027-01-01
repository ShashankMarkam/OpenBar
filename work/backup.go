package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"candle/lang"
)

// Local backup and restore. A backup is a versioned zip of the account book
// (inside a sanitized settings.json), the journal and the snapshot files,
// with a manifest of sizes and SHA-256 sums. Secrets (exchange keys, vaulted
// passwords, webhooks, local API key, broker accounts) are never included.
// Restore validates every path and checksum, previews conflicts, applies a
// chosen conflict policy and keeps a rollback copy.

const backupVersion = 1

type backupFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	Version    int          `json:"version"`
	CreatedAt  string       `json:"createdAt"`
	App        string       `json:"app"`
	Files      []backupFile `json:"files"`
	Accounts   int          `json:"accounts"`
	Trades     int          `json:"trades"`
	Snapshots  int          `json:"snapshots"`
	HasSecrets bool         `json:"hasSecrets"`
}

type backupBundle struct {
	Manifest     backupManifest
	Settings     settings
	SettingsData []byte
	Journal      journalStore
	JournalData  []byte
	Snapshots    map[string][]byte
	Names        []string
}

// sanitizeSettingsForBackup clears every credential and private endpoint
// before a settings copy is written into a backup.
func sanitizeSettingsForBackup(s settings) settings {
	s = cloneSettingsForBackup(s)
	for _, v := range s.vaulted() {
		*v.secret, *v.in = "", ""
	}
	s.TqUser = ""
	s.LocalAPIKey = ""
	s.AutoTrade.SignalHook = false
	s.AutoTrade.SignalWebhook = ""
	s.TradeNotify.Webhook = ""
	for i := range s.Alerts {
		s.Alerts[i].Webhook = ""
	}
	s.Mail.Pass, s.Mail.PassIn = "", ""
	s.TwelveData.Key, s.TwelveData.KeyIn = "", ""
	s.Oanda.Token, s.Oanda.TokenIn = "", ""
	s.Proxy.Pass, s.Proxy.PassIn = "", ""
	s.Oanda.Account = ""
	return s
}

func cloneSettingsForBackup(s settings) settings {
	data, err := json.Marshal(s)
	if err != nil {
		return s
	}
	var out settings
	if json.Unmarshal(data, &out) != nil {
		return s
	}
	return out
}

func backupReadme() string {
	return "OpenBar local backup. Contains demo accounts, demo ledgers, trade journal, playbook, reviews and snapshots. No API keys, passwords or webhooks.\n"
}

// referencedSnapshots lists the snapshot files the journal references.
func (a *application) referencedSnapshots() []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "./")
		if !strings.HasPrefix(name, "snapshots/") || seen[name] {
			return
		}
		base := path.Base(name)
		if base == "" || base == "." || base == ".." || strings.Contains(base, "/") {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, tr := range a.journal.Trades {
		add(tr.EntrySnapshot)
		add(tr.ExitSnapshot)
	}
	for _, att := range a.journal.Attachments {
		add(att.File)
	}
	slices.Sort(out)
	return out
}

// buildBackup archives the local demo workspace. includeSnapshots false makes
// a smaller data-only backup.
func (a *application) currentForBackup() settings {
	if a.chartContext != nil {
		return a.current()
	}
	return a.set
}

func (a *application) buildBackup(includeSnapshots bool) ([]byte, backupManifest, error) {
	san := sanitizeSettingsForBackup(a.currentForBackup())
	// Make sure the active ledger mirrors into the account book.
	san.Accounts = bookFromSettings(san)
	sData, err := json.MarshalIndent(san, "", "  ")
	if err != nil {
		return nil, backupManifest{}, err
	}
	a.journal.Version = journalVersion
	a.journal.clean()
	jData, err := json.MarshalIndent(&a.journal, "", "  ")
	if err != nil {
		return nil, backupManifest{}, err
	}
	files := map[string][]byte{
		"README.txt":    []byte(backupReadme()),
		"settings.json": sData,
		"journal.json":  jData,
	}
	snapCount := 0
	if includeSnapshots {
		dir := a.snapshotsDir()
		if dir != "" {
			for _, rel := range a.referencedSnapshots() {
				full := filepath.Join(a.dataDir(), filepath.FromSlash(rel))
				st, err := os.Lstat(full)
				if err != nil || !st.Mode().IsRegular() {
					continue
				}
				if st.Size() > 32<<20 {
					continue
				}
				data, err := os.ReadFile(full)
				if err != nil {
					continue
				}
				files[rel] = data
				snapCount++
			}
		}
	}
	man := backupManifest{Version: backupVersion, CreatedAt: time.Now().UTC().Format(time.RFC3339), App: "OpenBar",
		Accounts: len(san.Accounts.Accounts), Trades: len(a.journal.Trades), Snapshots: snapCount, HasSecrets: false}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		man.Files = append(man.Files, backupFile{Name: name, Size: int64(len(files[name])), SHA256: hex.EncodeToString(sum[:])})
	}
	var buf bytes.Buffer
	manData, _ := json.MarshalIndent(man, "", "  ")
	zw := zip.NewWriter(&buf)
	if err := zipAdd(zw, "manifest.json", manData); err != nil {
		return nil, man, err
	}
	for _, name := range names {
		if err := zipAdd(zw, name, files[name]); err != nil {
			return nil, man, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, man, err
	}
	return buf.Bytes(), man, nil
}

func zipAdd(zw *zip.Writer, name string, data []byte) error {
	hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// safeBackupName rejects paths that could escape the target directory.
func safeBackupName(name string) error {
	if name == "" || strings.ContainsRune(name, 0) || strings.Contains(name, "\\") {
		return errors.New(lang.T("备份包含无效文件名"))
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return errors.New(lang.T("备份包含无效文件名"))
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return errors.New(lang.T("备份包含无效文件名"))
	}
	if clean != name {
		return errors.New(lang.T("备份包含无效文件名"))
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || strings.TrimRight(seg, ". ") != seg || strings.ContainsAny(seg, `<>?"|*`) {
			return errors.New(lang.T("备份包含无效文件名"))
		}
	}
	return nil
}

// parseBackup reads and verifies a backup archive without changing anything.
func parseBackup(data []byte) (backupBundle, error) {
	var b backupBundle
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return b, errors.New(lang.T("备份文件损坏或不是有效压缩包"))
	}
	entries := map[string][]byte{}
	seen := map[string]bool{}
	var total int64
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return b, errors.New(lang.T("备份包含不安全的符号链接"))
		}
		if f.FileInfo().IsDir() {
			if err := safeBackupName(strings.TrimSuffix(f.Name, "/")); err != nil {
				return b, err
			}
			continue
		}
		if err := safeBackupName(f.Name); err != nil {
			return b, err
		}
		key := strings.ToLower(f.Name)
		if seen[key] {
			return b, errors.New(lang.T("备份包含重复文件"))
		}
		seen[key] = true
		rc, err := f.Open()
		if err != nil {
			return b, errors.New(lang.T("备份文件无法读取"))
		}
		content, err := io.ReadAll(io.LimitReader(rc, 64<<20+1))
		rc.Close()
		if err != nil || len(content) > 64<<20 {
			return b, errors.New(lang.T("备份文件过大或已损坏"))
		}
		total += int64(len(content))
		if total > 512<<20 {
			return b, errors.New(lang.T("备份文件过大"))
		}
		entries[f.Name] = content
	}
	manData, ok := entries["manifest.json"]
	if !ok {
		return b, errors.New(lang.T("备份缺少清单文件"))
	}
	if err := json.Unmarshal(manData, &b.Manifest); err != nil {
		return b, errors.New(lang.T("备份清单损坏"))
	}
	if b.Manifest.Version <= 0 || b.Manifest.Version > backupVersion {
		return b, errors.New(lang.T("不支持的备份版本"))
	}
	listed := map[string]backupFile{}
	for _, f := range b.Manifest.Files {
		if err := safeBackupName(f.Name); err != nil {
			return b, err
		}
		if _, duplicate := listed[f.Name]; duplicate {
			return b, errors.New(lang.T("备份包含重复文件"))
		}
		listed[f.Name] = f
		b.Names = append(b.Names, f.Name)
	}
	for name, f := range listed {
		content, ok := entries[name]
		if !ok {
			return b, errors.New(lang.T("备份文件不完整"))
		}
		if int64(len(content)) != f.Size {
			return b, errors.New(lang.T("备份文件大小不符"))
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			return b, errors.New(lang.T("备份文件校验失败"))
		}
	}
	sData, ok1 := entries["settings.json"]
	jData, ok2 := entries["journal.json"]
	if !ok1 || !ok2 {
		return b, errors.New(lang.T("备份文件不完整"))
	}
	b.SettingsData, b.JournalData = sData, jData
	var raw struct {
		Paper paperSettings `json:"Paper"`
	}
	if err := json.Unmarshal(sData, &raw); err != nil {
		return b, errors.New(lang.T("备份中的设置已损坏"))
	}
	b.Settings = parseSettings(sData)
	// A backup is sanitized; never import credentials even if a tampered
	// archive carries them.
	b.Settings = sanitizeSettingsForBackup(b.Settings)
	var j journalStore
	if err := json.Unmarshal(jData, &j); err != nil {
		return b, errors.New(lang.T("备份中的交易日志已损坏"))
	}
	j.clean()
	b.Journal = j
	b.Snapshots = map[string][]byte{}
	for name, content := range entries {
		if strings.HasPrefix(name, "snapshots/") {
			b.Snapshots[name] = content
		}
	}
	return b, nil
}

type backupPreview struct {
	Manifest  backupManifest
	Accounts  int
	Trades    int
	Snapshots int
	Conflicts []string
	Files     []string
	CreatedAt string
}

func (a *application) previewBackup(b backupBundle) backupPreview {
	p := backupPreview{Manifest: b.Manifest, Accounts: len(b.Settings.Accounts.Accounts), Trades: len(b.Journal.Trades),
		Snapshots: len(b.Snapshots), Files: slices.Clone(b.Names), CreatedAt: b.Manifest.CreatedAt}
	for _, inc := range b.Settings.Accounts.Accounts {
		for _, cur := range a.accountList() {
			if cur.ID == inc.ID || strings.EqualFold(cur.Config.Name, inc.Config.Name) {
				p.Conflicts = append(p.Conflicts, lang.F("账户冲突：%s", inc.Config.Name))
			}
		}
	}
	for _, tr := range b.Journal.Trades {
		if a.journal.trade(tr.ID) != nil {
			p.Conflicts = append(p.Conflicts, lang.F("交易记录冲突：%s", tr.ID))
		}
	}
	return p
}

type backupRollback struct {
	Valid    bool
	Settings settings
	Journal  journalStore
	Snaps    map[string][]byte
	Added    []string
}

func (a *application) snapshotRollback() backupRollback {
	a.journal.clean()
	rb := backupRollback{Valid: true, Settings: cloneSettingsForBackup(a.set), Journal: cloneJournal(a.journal), Snaps: map[string][]byte{}}
	dir := a.snapshotsDir()
	if dir != "" {
		for _, rel := range a.referencedSnapshots() {
			if data, err := os.ReadFile(filepath.Join(a.dataDir(), filepath.FromSlash(rel))); err == nil {
				rb.Snaps[rel] = data
			}
		}
	}
	return rb
}

func cloneJournal(j journalStore) journalStore {
	data, err := json.Marshal(j)
	if err != nil {
		return j
	}
	var out journalStore
	if json.Unmarshal(data, &out) != nil {
		return j
	}
	return out
}

// applyBackup restores b with policy "merge" (default), "skip" or "replace".
// replace also restores the sanitized settings while keeping this machine's
// credentials; merge/skip keep preferences and merge accounts and journal.
func (a *application) applyBackup(b backupBundle, policy string) error {
	if policy == "" {
		policy = "merge"
	}
	if policy != "merge" && policy != "skip" && policy != "replace" {
		return errors.New(lang.T("无效的恢复策略"))
	}
	if policy == "replace" && len(b.Settings.Accounts.Accounts) == 0 {
		return errors.New(lang.T("备份中没有可用账户"))
	}
	rb := a.snapshotRollback()
	next := a.set
	var nextJournal journalStore
	if policy == "replace" {
		next.Accounts = cloneBook(b.Settings.Accounts)
		next.Paper = b.Settings.Paper
		next.LaunchCharts = b.Settings.LaunchCharts
		next.Accounts.fix(&next.Paper.Acct)
		if acct := next.Accounts.active(); acct != nil {
			next.Paper.Acct = acct.Ledger
		}
		nextJournal = cloneJournal(b.Journal)
	} else {
		next.Accounts = cloneBook(a.set.Accounts)
		nextJournal = cloneJournal(a.journal)
		existingNames := map[string]bool{}
		existingIDs := map[string]bool{}
		skipped := map[string]bool{}
		for _, acct := range next.Accounts.Accounts {
			existingNames[validAccountName(acct.Config.Name)] = true
			existingIDs[acct.ID] = true
		}
		for _, inc := range b.Settings.Accounts.Accounts {
			conflictID := existingIDs[inc.ID]
			conflictName := existingNames[validAccountName(inc.Config.Name)]
			if policy == "skip" && (conflictID || conflictName) {
				skipped[inc.ID] = true
				continue
			}
			if conflictID {
				local := next.Accounts.account(inc.ID)
				if inc.Ledger.LedgerID != "" && inc.Ledger.LedgerID != local.Ledger.LedgerID {
					inc.Periods = append(slices.Clone(inc.Periods), demoPeriod{
						ID: inc.Ledger.LedgerID, AccountID: inc.ID, Label: lang.T("恢复副本"),
						Reason: "restore", To: inc.UpdatedAt, Ledger: inc.Ledger,
					})
				}
				for _, period := range inc.Periods {
					if !slices.ContainsFunc(local.Periods, func(p demoPeriod) bool { return p.ID == period.ID }) {
						local.Periods = append(local.Periods, period)
					}
				}
				for _, session := range inc.Replays {
					if !slices.ContainsFunc(local.Replays, func(r replaySession) bool { return r.ID == session.ID }) {
						local.Replays = append(local.Replays, session)
					}
				}
				continue
			}
			if conflictName {
				inc.Config.Name = next.Accounts.uniqueName(inc.Config.Name+" "+lang.T("恢复副本"), "")
			}
			inc.Ledger.fix()
			if inc.Ledger.LedgerID == "" {
				inc.Ledger.LedgerID = uniqueLedgerID()
			}
			applyConfig(&inc.Ledger, inc.Config)
			next.Accounts.Accounts = append(next.Accounts.Accounts, inc)
			existingIDs[inc.ID] = true
			existingNames[validAccountName(inc.Config.Name)] = true
		}
		// Journal: dedupe by stable ID.
		tradeIDs := map[string]bool{}
		evIDs := map[string]bool{}
		pbIDs := map[string]bool{}
		revIDs := map[string]bool{}
		attIDs := map[string]bool{}
		for _, t := range nextJournal.Trades {
			tradeIDs[t.ID] = true
		}
		for _, e := range nextJournal.Events {
			evIDs[e.ID] = true
		}
		for _, p := range nextJournal.Playbooks {
			pbIDs[p.ID] = true
		}
		for _, r := range nextJournal.Reviews {
			revIDs[r.ID] = true
		}
		for _, at := range nextJournal.Attachments {
			attIDs[at.ID] = true
		}
		for _, t := range b.Journal.Trades {
			if !skipped[t.AccountID] && !tradeIDs[t.ID] {
				nextJournal.Trades = append(nextJournal.Trades, t)
				tradeIDs[t.ID] = true
			}
		}
		for _, e := range b.Journal.Events {
			if !skipped[e.AccountID] && !evIDs[e.ID] {
				nextJournal.Events = append(nextJournal.Events, e)
				evIDs[e.ID] = true
			}
		}
		for _, p := range b.Journal.Playbooks {
			if !pbIDs[p.ID] {
				nextJournal.Playbooks = append(nextJournal.Playbooks, p)
				pbIDs[p.ID] = true
			}
		}
		for _, r := range b.Journal.Reviews {
			if !skipped[r.AccountID] && !revIDs[r.ID] {
				nextJournal.Reviews = append(nextJournal.Reviews, r)
				revIDs[r.ID] = true
			}
		}
		for _, at := range b.Journal.Attachments {
			if tradeIDs[at.TradeID] && !attIDs[at.ID] {
				nextJournal.Attachments = append(nextJournal.Attachments, at)
				attIDs[at.ID] = true
			}
		}
		nextJournal.clean()
		nextJournal.NextTrade = max(nextJournal.NextTrade, b.Journal.NextTrade)
		nextJournal.NextEvent = max(nextJournal.NextEvent, b.Journal.NextEvent)
		nextJournal.NextID = max(nextJournal.NextID, b.Journal.NextID)
	}
	// Write snapshots first, then settings and journal. A failure rolls back.
	if dir := a.snapshotsDir(); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		for name, content := range b.Snapshots {
			if safeBackupName(name) != nil || !strings.HasPrefix(name, "snapshots/") {
				continue
			}
			p := filepath.Join(a.dataDir(), filepath.FromSlash(name))
			old, readErr := os.ReadFile(p)
			switch {
			case readErr == nil && bytes.Equal(old, content):
				continue
			case readErr == nil && policy != "replace":
				a.rollback = rb
				_ = a.rollbackRestore()
				return errors.New(lang.F("附件文件冲突：%s", name))
			case readErr == nil:
				rb.Snaps[name] = old
			case errors.Is(readErr, os.ErrNotExist):
				rb.Added = append(rb.Added, name)
			default:
				a.rollback = rb
				_ = a.rollbackRestore()
				return readErr
			}
			if err := writeAtomic(p, content, 0o600); err != nil {
				a.rollback = rb
				_ = a.rollbackRestore()
				return err
			}
		}
	}
	if policy == "replace" {
		a.set = next
		if acct := a.set.Accounts.active(); acct != nil {
			a.set.Paper.Acct = acct.Ledger
			a.set.Accounts.ActiveID = acct.ID
		}
		a.journal = nextJournal
	} else {
		a.set.Accounts = next.Accounts
		a.set.Accounts.fix(&a.set.Paper.Acct)
		a.journal = nextJournal
	}
	a.journal.Version = journalVersion
	a.attachActiveHook()
	a.rebuildJournalPos()
	a.rollback = rb
	a.saveJournal()
	if a.journalErr != "" {
		err := errors.New(a.journalErr)
		_ = a.rollbackRestore()
		return err
	}
	if err := saveSettings(a.file, a.current()); err != nil {
		a.rollback = rb
		_ = a.rollbackRestore()
		a.journalErr = err.Error()
		return err
	}
	a.publishUI()
	return nil
}

func cloneBook(b accountBook) accountBook {
	data, err := json.Marshal(b)
	if err != nil {
		return b
	}
	var out accountBook
	if json.Unmarshal(data, &out) != nil {
		return b
	}
	return out
}

func numericSuffix(id string) (int64, bool) {
	i := strings.LastIndexAny(id, "-")
	if i < 0 || i+1 >= len(id) {
		return 0, false
	}
	var n int64
	for _, r := range id[i+1:] {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int64(r-'0')
	}
	return n, true
}

// rollbackRestore puts back the state captured before the last restore.
func (a *application) rollbackRestore() error {
	rb := a.rollback
	if !rb.Valid {
		return errors.New(lang.T("没有可回滚的恢复操作"))
	}
	a.set.Accounts = cloneBook(rb.Settings.Accounts)
	a.set.Paper = rb.Settings.Paper
	a.set.LaunchCharts = rb.Settings.LaunchCharts
	a.set.Accounts.fix(&a.set.Paper.Acct)
	if acct := a.set.Accounts.active(); acct != nil {
		a.set.Paper.Acct = acct.Ledger
		a.set.Accounts.ActiveID = acct.ID
	}
	a.journal = cloneJournal(rb.Journal)
	if dir := a.snapshotsDir(); dir != "" {
		for rel, content := range rb.Snaps {
			if safeBackupName(rel) == nil && strings.HasPrefix(rel, "snapshots/") {
				if err := writeAtomic(filepath.Join(a.dataDir(), filepath.FromSlash(rel)), content, 0o600); err != nil {
					return err
				}
			}
		}
		for _, rel := range rb.Added {
			if err := os.Remove(filepath.Join(a.dataDir(), filepath.FromSlash(rel))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	a.attachActiveHook()
	a.rebuildJournalPos()
	a.saveJournal()
	if a.journalErr != "" {
		return errors.New(a.journalErr)
	}
	if err := saveSettings(a.file, a.current()); err != nil {
		return err
	}
	rb.Valid = false
	a.rollback = rb
	a.publishUI()
	return nil
}

// listBackups lists local backup files in backups/ next to the settings.
func (a *application) listBackups() []string {
	dir := filepath.Join(a.dataDir(), "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".zip") && e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

// saveBackup writes a backup zip into backups/ and returns its path.
func (a *application) saveBackup(includeSnapshots bool) (string, backupManifest, error) {
	dir := a.dataDir()
	if dir == "" {
		return "", backupManifest{}, errors.New(lang.T("没有可保存的目录"))
	}
	data, man, err := a.buildBackup(includeSnapshots)
	if err != nil {
		return "", man, err
	}
	bdir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		return "", man, err
	}
	name := "openbar-backup-" + time.Now().UTC().Format("20060102-150405") + ".zip"
	path := filepath.Join(bdir, name)
	if err := writeAtomic(path, data, 0o600); err != nil {
		return "", man, err
	}
	return path, man, nil
}

// readBackupFile reads a backup from the backups folder by base name.
func (a *application) readBackupFile(name string) ([]byte, error) {
	if safeBackupName(name) != nil || strings.Contains(name, "/") {
		return nil, errors.New(lang.T("备份文件名无效"))
	}
	dir := filepath.Join(a.dataDir(), "backups")
	full := filepath.Join(dir, name)
	st, err := os.Lstat(full)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New(lang.T("备份文件不存在"))
	}
	return os.ReadFile(full)
}

// exportAnalytics writes the report in format "csv", "xlsx" or "pdf" and
// returns the saved path (empty when the user canceled).
func (a *application) exportAnalytics(r analyticsReport, format string) (string, error) {
	name := "openbar-analytics-" + time.Now().In(r.Filter.loc()).Format("20060102-150405")
	switch format {
	case "csv":
		if a.saveCSV == nil {
			return "", errors.New(lang.T("没有可保存的目录"))
		}
		return a.saveCSV(name+".csv", analyticsCSV(r))
	case "xlsx":
		data, err := analyticsXLSX(r)
		if err != nil {
			return "", err
		}
		if a.saveXLSX == nil {
			return "", errors.New(lang.T("没有可保存的目录"))
		}
		return a.saveXLSX(name+".xlsx", data)
	case "pdf":
		if a.savePDF != nil {
			return a.savePDF(name+".pdf", analyticsPDF(r))
		}
		if a.dataDir() == "" {
			return "", errors.New(lang.T("没有可保存的目录"))
		}
		dir := filepath.Join(a.dataDir(), "exports")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		p := filepath.Join(dir, name+".pdf")
		return p, writeAtomic(p, analyticsPDF(r), 0o600)
	}
	return "", errors.New(lang.T("不支持的导出格式"))
}

var _ = fs.ErrNotExist
