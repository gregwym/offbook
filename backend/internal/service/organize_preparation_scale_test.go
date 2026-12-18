package service_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// prepSQLStats counts executed SQL statements and their wall time through a
// GORM logger so scale tests can show repeated queries without production
// instrumentation.
type prepSQLStats struct {
	mu      sync.Mutex
	queries int
	total   time.Duration
	max     time.Duration
	worst   string
	slow    []string
}

func (s *prepSQLStats) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries, s.total, s.max, s.worst = 0, 0, 0, ""
	s.slow = nil
}

func (s *prepSQLStats) snapshot() (int, time.Duration, time.Duration, string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queries, s.total, s.max, s.worst, append([]string(nil), s.slow...)
}

type prepSQLLogger struct {
	base  gormlogger.Interface
	stats *prepSQLStats
}

func (l *prepSQLLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	l.base = l.base.LogMode(level)
	return l
}
func (l *prepSQLLogger) Info(_ context.Context, _ string, _ ...any)  {}
func (l *prepSQLLogger) Warn(_ context.Context, _ string, _ ...any)  {}
func (l *prepSQLLogger) Error(_ context.Context, _ string, _ ...any) {}
func (l *prepSQLLogger) Trace(_ context.Context, begin time.Time, fc func() (string, int64), _ error) {
	d := time.Since(begin)
	sql, _ := fc()
	l.stats.mu.Lock()
	defer l.stats.mu.Unlock()
	l.stats.queries++
	l.stats.total += d
	line := strings.Join(strings.Fields(sql), " ")
	if len(line) > 160 {
		line = line[:160] + "…"
	}
	if d > l.stats.max {
		l.stats.max = d
		l.stats.worst = line
	}
	if d >= 50*time.Millisecond {
		l.stats.slow = append(l.stats.slow, fmt.Sprintf("%s %s", d.Round(time.Millisecond), line))
	}
}

type prepScaleFixture struct {
	svc      *service.CategorizationRuleService
	db       *gorm.DB
	uid      int64
	accounts []int64
	fake     *fakeCategorizer
	stats    *prepSQLStats
	seeded   int
	since    time.Time
}

// seedPrepScaleFixture inserts a synthetic ledger of about 6,000 rows across
// four accounts: 1,600 paired broker trade legs (600 unresolved buys and
// 1,000 settled transfers), 2,795 reviewed bank history rows and 5 pending
// purchases. Every value is fictional and no external service is called.
func seedPrepScaleFixture(t testing.TB) *prepScaleFixture {
	t.Helper()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	ctx := context.Background()

	cashAssetID := testutil.LookupUSDAssetID(t, g)
	security, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, "SYNTHINV", model.AssetKindCrypto, "Synthetic scale investment unit")
	if err != nil {
		t.Fatalf("seed synthetic asset: %v", err)
	}

	accounts := make([]int64, 0, 4)
	items := make([]model.PlaidItem, 0, 4)
	accountTypes := []string{"investment", "investment", "checking", "checking"}
	for i := range 4 {
		acc := &model.Account{
			UserID: uid, Name: fmt.Sprintf("Prep Scale %d", i), InstitutionSlug: "fixture",
			AccountType: accountTypes[i], Currency: "USD", PrimaryQuoteAssetID: cashAssetID,
		}
		if err := g.Create(acc).Error; err != nil {
			t.Fatalf("seed scale account: %v", err)
		}
		accounts = append(accounts, acc.ID)
		item := model.PlaidItem{UserID: uid, PlaidItemID: fmt.Sprintf("prep-scale-item-%d-%d", uid, i), AccessTokenEnc: []byte("fake"), Status: "active"}
		if err := g.Create(&item).Error; err != nil {
			t.Fatalf("seed scale item: %v", err)
		}
		items = append(items, item)
	}
	// Cleanup runs before seedTestUser's own cleanup, which deletes the user's
	// transactions and accounts.
	t.Cleanup(func() {
		for _, item := range items {
			g.Exec("DELETE FROM pii_store WHERE entity_type='plaid_source_row' AND entity_id IN (SELECT id FROM plaid_source_rows WHERE plaid_item_id = ?)", item.ID)
			g.Exec("DELETE FROM plaid_items WHERE id = ?", item.ID)
		}
	})

	shopping := categorySlugID(t, g, "shopping")
	groceries := categorySlugID(t, g, "groceries")
	transport := categorySlugID(t, g, "transportation")
	cats := []int64{groceries, shopping, transport}

	const bankLow = `{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_ONLINE_MARKETPLACES","confidence_level":"LOW"}}`
	const invBuy = `{"type":"buy","subtype":"buy"}`
	const invTransfer = `{"type":"transfer","subtype":"transfer"}`

	type txSeed struct {
		tx      model.Transaction
		raw     string
		product string
		event   string
	}
	var seeds []txSeed
	baseDate := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	reviewed := time.Date(2026, time.April, 1, 9, 0, 0, 0, time.UTC)
	add := func(tx model.Transaction, product, event, raw string) {
		seeds = append(seeds, txSeed{tx: tx, product: product, event: event, raw: raw})
	}
	text := func(s string) *string { return &s }
	reviewedOpt := func(r *model.Transaction, cat int64, method string) {
		r.CategoryID = new(cat)
		r.CategorizationMethod = new(method)
		r.ReviewedAt = new(reviewed)
	}

	// 3,200 trade legs: 600 unresolved buy pairs + 1,000 settled transfer pairs.
	// Interleave accounts so every account carries a realistic mix.
	for pair := range 1600 {
		account := accounts[pair%len(accounts)]
		day := baseDate.AddDate(0, 0, pair%360)
		secAmt := int64(1 + pair%10)
		cashAmt := int64(-(15 + pair%70))
		desc := fmt.Sprintf("SYNTHETIC BUY %04d", pair)
		raw := invBuy
		if pair >= 600 {
			desc = fmt.Sprintf("SYNTHETIC TRANSFER %04d", pair)
			raw = invTransfer
			secAmt = int64(1 + pair%5)
			cashAmt = int64(100 + pair%50)
		}
		base := fmt.Sprintf("prep-inv-%d", pair)
		sec := model.Transaction{
			UserID: uid, AccountID: account, AssetID: security.ID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(secAmt), Description: text(desc), DescriptionClean: text(desc),
			MerchantName: text(desc), TransactionDate: day, Source: "plaid",
			ExternalID: text(base + ":sec"), PlaidTransactionID: text(base),
		}
		cash := model.Transaction{
			UserID: uid, AccountID: account, AssetID: cashAssetID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(cashAmt), Description: text(desc), DescriptionClean: text(desc),
			MerchantName: text(desc), TransactionDate: day, Source: "plaid",
			ExternalID: text(base + ":cash"), PlaidTransactionID: text(base + ":cash"),
		}
		if pair >= 600 {
			// Settled transfers stay reviewed without a category; the
			// investment type/subtype marks them as transfers.
			sec.ReviewedAt = new(reviewed)
			sec.CategorizationMethod = new("manual")
			cash.ReviewedAt = new(reviewed)
			cash.CategorizationMethod = new("manual")
		}
		add(sec, "investment", "investment", raw)
		add(cash, "investment", "investment", raw)
	}

	// 2,000 reviewed manual bank rows fill each account's 500-row history.
	for i := range 2000 {
		account := accounts[i%len(accounts)]
		merchant := fmt.Sprintf("Synthetic History %d-%d", i%len(accounts), i%10)
		date := baseDate.AddDate(0, 0, i%360)
		r := model.Transaction{
			UserID: uid, AccountID: account, AssetID: cashAssetID, Kind: model.KindFlow,
			Amount: decimal.NewFromInt(int64(-(8 + i%40))), Description: text(merchant), DescriptionClean: text(merchant),
			MerchantName: text(merchant), TransactionDate: date, Source: "plaid",
			PlaidTransactionID: text(fmt.Sprintf("prep-hist-%d", i)),
		}
		reviewedOpt(&r, cats[i%len(cats)], "manual")
		add(r, "bank", "added", bankLow)
	}

	// 795 reviewed predictions/rule rows keep the ledger realistic while the
	// model tasks stay close to the production re-analysis size.
	for i := range 795 {
		account := accounts[i%len(accounts)]
		merchant := fmt.Sprintf("Posted Vendor %d-%d", i%len(accounts), i%8)
		date := baseDate.AddDate(0, 0, i%360)
		r := model.Transaction{
			UserID: uid, AccountID: account, AssetID: cashAssetID, Kind: model.KindFlow,
			Amount: decimal.NewFromInt(int64(-(5 + i%30))), Description: text(merchant), DescriptionClean: text(merchant),
			MerchantName: text(merchant), TransactionDate: date, Source: "plaid",
			PlaidTransactionID: text(fmt.Sprintf("prep-posted-%d", i)),
		}
		method := "ai"
		if i%3 == 0 {
			method = "rule"
		}
		reviewedOpt(&r, cats[i%len(cats)], method)
		add(r, "bank", "added", bankLow)
	}

	// Five pending purchases are the only unreviewed rows.
	for i := range 5 {
		account := accounts[i%len(accounts)]
		merchant := fmt.Sprintf("Pending Neo Store %d", i)
		r := model.Transaction{
			UserID: uid, AccountID: account, AssetID: cashAssetID, Kind: model.KindFlow,
			Amount: decimal.NewFromInt(int64(-(12 + i))), Description: text(merchant), DescriptionClean: text(merchant),
			MerchantName: text(merchant), TransactionDate: baseDate.AddDate(0, 0, 100+i), Source: "plaid",
			PlaidTransactionID: text(fmt.Sprintf("prep-pending-%d", i)), Pending: true,
		}
		add(r, "bank", "added", bankLow)
	}

	txs := make([]model.Transaction, len(seeds))
	for i := range seeds {
		txs[i] = seeds[i].tx
	}
	if err := g.CreateInBatches(&txs, 500).Error; err != nil {
		t.Fatalf("seed scale transactions: %v", err)
	}
	// Link each paired trade leg to its partner now that IDs exist, mirroring
	// the real cross-linked pairs used across the ledger.
	type pairLink struct{ a, b int64 }
	var links []pairLink
	for i := 0; i < len(txs)-1 && i < 3200; i += 2 {
		links = append(links, pairLink{txs[i].ID, txs[i+1].ID})
	}
	if len(links) > 0 {
		var sb strings.Builder
		sb.WriteString("UPDATE transactions SET transfer_pair_id = CASE id")
		for _, l := range links {
			fmt.Fprintf(&sb, " WHEN %d THEN %d WHEN %d THEN %d", l.a, l.b, l.b, l.a)
		}
		sb.WriteString(" END WHERE id IN (")
		for i, l := range links {
			if i > 0 {
				sb.WriteString(",")
			}
			fmt.Fprintf(&sb, "%d,%d", l.a, l.b)
		}
		sb.WriteString(")")
		if err := g.Exec(sb.String()).Error; err != nil {
			t.Fatalf("link synthetic trade pairs: %v", err)
		}
	}

	sources := make([]plaidsource.Row, 0, len(txs))
	payloads := make([]string, 0, len(txs))
	byAccountItem := map[int64]int64{}
	for i, acc := range accounts {
		byAccountItem[acc] = items[i].ID
	}
	// The source row for an investment pair's security leg is enough for the
	// shared BankCategories projection; cash legs share the pair lookup.
	for i := range txs {
		tx := &txs[i]
		if tx.Kind == model.KindTradeLeg && i%2 == 1 && i < 3200 {
			continue
		}
		provider := fmt.Sprintf("prep-src-%d", tx.ID)
		firstSeen := tx.TransactionDate
		src := plaidsource.Row{
			UserID: uid, PlaidItemID: byAccountItem[tx.AccountID], AccountID: &tx.AccountID,
			ProviderAccountID: fmt.Sprintf("prep-provider-acct-%d", tx.AccountID),
			ProviderID:        provider, Product: seeds[i].product, Event: seeds[i].event,
			BookedDate: tx.TransactionDate.Format(time.DateOnly), PayloadDigest: fmt.Sprintf("digest-%d", tx.ID),
			FirstRequestID: fmt.Sprintf("prep-req-%d", tx.ID), FirstSeenAt: firstSeen, LastSeenAt: firstSeen,
			Outcome: "booked", TransactionID: &tx.ID,
		}
		sources = append(sources, src)
		payloads = append(payloads, seeds[i].raw)
	}
	if err := g.CreateInBatches(&sources, 500).Error; err != nil {
		t.Fatalf("seed scale source rows: %v", err)
	}
	pii := make([]model.PIIRecord, len(sources))
	for i := range sources {
		pii[i] = model.PIIRecord{EntityType: "plaid_source_row", EntityID: sources[i].ID, FieldName: "payload", Value: payloads[i]}
	}
	if err := g.CreateInBatches(&pii, 500).Error; err != nil {
		t.Fatalf("seed scale source payloads: %v", err)
	}

	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .93, Reason: "synthetic preparation scale"})
		}
		return out
	}}
	svc, _ := patternsForTest(t, g, uid, fake)
	for _, table := range []string{"transactions", "accounts", "plaid_source_rows", "pii_store", "categories", "ai_categorization_verdicts"} {
		if err := g.Exec("ANALYZE " + table).Error; err != nil {
			t.Fatalf("analyze %s: %v", table, err)
		}
	}

	stats := &prepSQLStats{}
	g.Logger = &prepSQLLogger{base: gormlogger.New(log.New(io.Discard, "", 0), gormlogger.Config{LogLevel: gormlogger.Silent}), stats: stats}

	return &prepScaleFixture{
		svc: svc, db: g, uid: uid, accounts: accounts, fake: fake, stats: stats,
		seeded: len(txs), since: time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC),
	}
}

func prepScaleSnapshot(t testing.TB, f *prepScaleFixture) (verdicts int64, updated string) {
	t.Helper()
	var vc int64
	if err := f.db.Model(&model.AICategorizationVerdict{}).Where("user_id = ?", f.uid).Count(&vc).Error; err != nil {
		t.Fatalf("count verdicts: %v", err)
	}
	if err := f.db.Raw("SELECT COALESCE(MAX(updated_at)::text, '') FROM transactions WHERE user_id = ?", f.uid).Scan(&updated).Error; err != nil {
		t.Fatalf("snapshot transactions: %v", err)
	}
	return vc, updated
}

func prepScaleMeasure(t testing.TB, f *prepScaleFixture, label string, fn func()) time.Duration {
	t.Helper()
	f.stats.reset()
	start := time.Now()
	fn()
	elapsed := time.Since(start)
	q, total, max, worst, slow := f.stats.snapshot()
	t.Logf("%s: elapsed=%s sql_queries=%d sql_total=%s sql_max=%s", label, elapsed.Round(time.Millisecond), q, total.Round(time.Millisecond), max.Round(time.Millisecond))
	if worst != "" {
		t.Logf("%s slowest sql: %s", label, worst)
	}
	for _, entry := range slow {
		t.Logf("%s sql>=50ms: %s", label, entry)
	}
	return elapsed
}

func TestOrganizePreparationScale(t *testing.T) {
	ctx := t.Context()
	f := seedPrepScaleFixture(t)
	if f.seeded != 6000 {
		t.Fatalf("seeded rows = %d, want 6000", f.seeded)
	}
	beforeCache, beforeUpdated := prepScaleSnapshot(t, f)

	// Ordinary Organize preview.
	var preview service.ApplyResult
	previewDur := prepScaleMeasure(t, f, "organize preview", func() {
		var err error
		preview, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("organize preview: %v", err)
		}
	})
	if !preview.DryRun || preview.Scanned != 6000 || preview.Estimate != nil {
		t.Fatalf("preview shape: dry=%v scanned=%d estimate=%+v", preview.DryRun, preview.Scanned, preview.Estimate)
	}
	if len(preview.Groups) != 605 || preview.PendingPatterns == 0 {
		t.Fatalf("preview coverage: groups=%d pending=%d, want 605 groups with pending work", len(preview.Groups), preview.PendingPatterns)
	}
	if f.fake.calls != 0 {
		t.Fatalf("preview called model %d times", f.fake.calls)
	}
	afterCache, afterUpdated := prepScaleSnapshot(t, f)
	if afterCache != beforeCache || afterUpdated != beforeUpdated {
		t.Fatalf("preview wrote data: verdicts %d→%d updated %q→%q", beforeCache, afterCache, beforeUpdated, afterUpdated)
	}

	// Re-analysis estimate (dry run, no model call, no writes).
	since := f.since
	var offer service.ApplyResult
	estimateDur := prepScaleMeasure(t, f, "reanalyze estimate", func() {
		var err error
		offer, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: &since})
		if err != nil {
			t.Fatalf("reanalyze estimate: %v", err)
		}
	})
	if offer.Estimate == nil || offer.Estimate.Patterns != offer.PendingPatterns || offer.Estimate.Patterns != 689 || offer.Estimate.Calls == 0 {
		t.Fatalf("estimate shape: estimate=%+v pending=%d want 689", offer.Estimate, offer.PendingPatterns)
	}
	if f.fake.calls != 0 {
		t.Fatalf("estimate called model %d times", f.fake.calls)
	}
	if afterCache, afterUpdated = prepScaleSnapshot(t, f); afterCache != beforeCache || afterUpdated != beforeUpdated {
		t.Fatalf("estimate wrote data: verdicts %d→%d updated %q→%q", beforeCache, afterCache, beforeUpdated, afterUpdated)
	}

	// Subsequent manual batch: same preparation plus one paid batch.
	var batch service.ApplyResult
	batchDur := prepScaleMeasure(t, f, "first analyze batch", func() {
		var err error
		batch, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: &since, Analyze: true, AnalysisKey: offer.AnalysisKey,
		})
		if err != nil {
			t.Fatalf("first analyze batch: %v", err)
		}
	})
	if f.fake.calls != 1 || batch.Calls != 1 || batch.SavedPatterns == 0 || batch.SavedPatterns > 20 || batch.SavedPatterns != offer.Estimate.Patterns-batch.PendingPatterns {
		t.Fatalf("batch shape: fake=%d calls=%d saved=%d pending=%d offer.patterns=%d", f.fake.calls, batch.Calls, batch.SavedPatterns, batch.PendingPatterns, offer.Estimate.Patterns)
	}
	if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) == 0 || len(f.fake.candidates[0]) > 20 {
		t.Fatalf("batch candidate count = %d", len(f.fake.candidates))
	}
	for _, c := range f.fake.candidates[0] {
		if c.AccountID != f.fake.candidates[0][0].AccountID {
			t.Fatalf("batch mixed accounts: %d and %d", c.AccountID, f.fake.candidates[0][0].AccountID)
		}
	}
	if batch.AnalysisKey == offer.AnalysisKey {
		t.Fatal("analysis key did not advance after a saved batch")
	}
	if got, _ := prepScaleSnapshot(t, f); got != int64(batch.SavedPatterns) {
		t.Fatalf("saved verdict rows = %d, want %d", got, batch.SavedPatterns)
	}

	t.Logf("preview_groups=%d preview_pending=%d pending_patterns=%d estimate_calls=%d scanned=%d", len(preview.Groups), preview.PendingPatterns, offer.PendingPatterns, offer.Estimate.Calls, preview.Scanned)
	t.Logf("timings: preview=%s estimate=%s batch=%s", previewDur.Round(time.Millisecond), estimateDur.Round(time.Millisecond), batchDur.Round(time.Millisecond))
	for _, m := range []struct {
		label string
		d     time.Duration
	}{{"organize preview", previewDur}, {"reanalyze estimate", estimateDur}, {"analyze batch", batchDur}} {
		if m.d > 20*time.Second {
			t.Errorf("%s took %s; preparation exceeded the 20s guard", m.label, m.d.Round(time.Millisecond))
		}
	}
}

func BenchmarkOrganizePreparation(b *testing.B) {
	ctx := context.Background()
	f := seedPrepScaleFixture(b)
	since := f.since
	base, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: &since})
	if err != nil {
		b.Fatalf("warm key: %v", err)
	}
	key := base.AnalysisKey

	b.Run("Preview", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Estimate", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: &since}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("FirstBatch", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			if err := f.db.Where("user_id = ?", f.uid).Delete(&model.AICategorizationVerdict{}).Error; err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: &since, Analyze: true, AnalysisKey: key}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
