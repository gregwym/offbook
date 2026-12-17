package router_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type aiSettingsReply struct {
	Data struct {
		CanManage   bool   `json:"can_manage"`
		Version     string `json:"version"`
		Connections []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Protocol string `json:"protocol"`
			Host     string `json:"host"`
			KeySet   bool   `json:"key_set"`
		} `json:"connections"`
		UseCases []struct {
			Key          string  `json:"key"`
			Enabled      bool    `json:"enabled"`
			ConnectionID *int64  `json:"connection_id"`
			Model        string  `json:"model"`
			Effort       *string `json:"effort"`
			Revision     int64   `json:"revision"`
			ActiveSince  *string `json:"active_since"`
		} `json:"use_cases"`
		Adoption *struct {
			PreviewVersion string `json:"preview_version"`
			ConnectionName string `json:"connection_name"`
			Host           string `json:"host"`
			AutoCategorize bool   `json:"auto_categorize"`
			UseCases       []struct {
				Key     string  `json:"key"`
				Enabled bool    `json:"enabled"`
				Model   string  `json:"model"`
				Effort  *string `json:"effort"`
			} `json:"use_cases"`
		} `json:"adoption"`
	} `json:"data"`
}

func decodeAISettings(t *testing.T, body []byte) aiSettingsReply {
	t.Helper()
	var out aiSettingsReply
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode settings %s: %v", body, err)
	}
	return out
}

func useCaseByKey(t *testing.T, r aiSettingsReply, key string) struct {
	Key          string  `json:"key"`
	Enabled      bool    `json:"enabled"`
	ConnectionID *int64  `json:"connection_id"`
	Model        string  `json:"model"`
	Effort       *string `json:"effort"`
	Revision     int64   `json:"revision"`
	ActiveSince  *string `json:"active_since"`
} {
	t.Helper()
	for _, uc := range r.Data.UseCases {
		if uc.Key == key {
			return uc
		}
	}
	t.Fatalf("use case %s missing", key)
	return r.Data.UseCases[0]
}

// TestAIConnectionMigration covers #960's explicit-only upgrade path: old
// credentials never migrate silently, the administrator confirms the shown
// preview, and the confirmed official OpenAI GPT-6 Luna choice yields the
// documented per-use-case models/effort while preserving the old ciphertext.
func TestAIConnectionMigration(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(g.Exec("DELETE FROM ai_use_cases").Error)
	check(g.Exec("DELETE FROM ai_connections").Error)

	cfg := config.Config{SessionSecret: "synthetic-migration-session"}
	sum := sha256.Sum256([]byte(cfg.SessionSecret))
	box, err := crypto.NewSecretBox(sum[:])
	check(err)
	password := "synthetic-migration-password"
	hash, err := auth.HashPassword(password)
	check(err)
	usd := testutil.LookupUSDAssetID(t, g)
	admin := model.User{
		Email: fmt.Sprintf("migration-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(g.Create(&admin).Error)

	// A personal legacy row, including the active auto-categorize depth.
	legacySvc := service.NewUserSettingsService(repository.NewUserSettingsRepository(g), box)
	_, err = legacySvc.Update(t.Context(), admin.ID, service.UpdateUserSettingsInput{
		PreferredProvider: new("openai"), APIEndpoint: new("https://api.openai.com/v1"),
		APIToken: new("legacy-secret-key"), PreferredModel: new("gpt-6-luna"),
		AutoCategorize: new(true), ConfirmCategorization: true, ReasoningEffort: new("high"),
	})
	check(err)
	legacyRow, err := repository.NewUserSettingsRepository(g).Get(t.Context(), admin.ID)
	check(err)
	if len(legacyRow.APITokenEnc) == 0 || legacyRow.CategorizeSince == nil {
		t.Fatal("legacy fixture was not saved")
	}

	app := router.New(cfg, g)
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	signin := request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, admin.Email, password), nil, http.StatusOK)
	cookie := signin.Result().Cookies()[0]

	// Upgrade/read must not copy the old credential or enable anything.
	before := decodeAISettings(t, request("GET", "/ai/settings", "", cookie, http.StatusOK).Body.Bytes())
	if len(before.Data.Connections) != 0 {
		t.Fatalf("old connection auto-migrated: %+v", before.Data.Connections)
	}
	var connCount, useCount int64
	check(g.Model(&model.AIConnection{}).Count(&connCount).Error)
	check(g.Model(&model.AIUseCaseConfig{}).Count(&useCount).Error)
	if connCount != 0 || useCount != 0 {
		t.Fatalf("migration created global rows: connections=%d usecases=%d", connCount, useCount)
	}
	if before.Data.Adoption == nil || !before.Data.Adoption.AutoCategorize || before.Data.Adoption.PreviewVersion == "" {
		t.Fatalf("missing explicit adoption preview: %+v", before.Data.Adoption)
	}
	previewUse := map[string]struct {
		enabled bool
		model   string
		effort  string
	}{}
	for _, uc := range before.Data.Adoption.UseCases {
		effort := ""
		if uc.Effort != nil {
			effort = *uc.Effort
		}
		previewUse[uc.Key] = struct {
			enabled bool
			model   string
			effort  string
		}{uc.Enabled, uc.Model, effort}
	}
	wantPreview := map[string]struct {
		enabled bool
		model   string
		effort  string
	}{
		"categorization":       {true, "gpt-6-luna", "high"},
		"statement_extraction": {true, "gpt-6-luna", ""},
		"personal_qa":          {true, "gpt-4o-mini", ""},
		"household_qa":         {true, "gpt-4o-mini", ""},
	}
	for key, want := range wantPreview {
		if previewUse[key] != want {
			t.Errorf("preview %s = %+v, want %+v", key, previewUse[key], want)
		}
	}

	// Cancel/no confirmation and an expired preview leave the instance clean.
	request("POST", "/ai/connections", fmt.Sprintf(`{"adopt_existing":true,"confirm":false,"preview_version":%q}`, before.Data.Adoption.PreviewVersion), cookie, http.StatusBadRequest)
	request("POST", "/ai/connections", `{"adopt_existing":true,"confirm":true,"preview_version":"stale"}`, cookie, http.StatusConflict)
	check(g.Model(&model.AIConnection{}).Count(&connCount).Error)
	if connCount != 0 {
		t.Fatal("cancelled or stale adoption wrote a connection")
	}

	adopted := decodeAISettings(t, request("POST", "/ai/connections", fmt.Sprintf(`{"adopt_existing":true,"confirm":true,"preview_version":%q}`, before.Data.Adoption.PreviewVersion), cookie, http.StatusOK).Body.Bytes())
	if len(adopted.Data.Connections) != 1 || !adopted.Data.Connections[0].KeySet || adopted.Data.Connections[0].Host != "api.openai.com" {
		t.Fatalf("adopted connections = %+v", adopted.Data.Connections)
	}
	var newConn model.AIConnection
	check(g.First(&newConn).Error)
	if string(newConn.TokenEnc) != string(legacyRow.APITokenEnc) {
		t.Fatal("adoption re-encrypted or changed the legacy ciphertext")
	}
	for key, want := range wantPreview {
		uc := useCaseByKey(t, adopted, key)
		effort := ""
		if uc.Effort != nil {
			effort = *uc.Effort
		}
		if uc.Enabled != want.enabled || uc.Model != want.model || effort != want.effort || uc.ConnectionID == nil || *uc.ConnectionID != newConn.ID {
			t.Errorf("adopted %s = %+v, want %+v", key, uc, want)
		}
	}
	cat := useCaseByKey(t, adopted, "categorization")
	var gotSince time.Time
	if cat.ActiveSince != nil {
		gotSince, _ = time.Parse(time.RFC3339Nano, *cat.ActiveSince)
	}
	if cat.ActiveSince == nil || !gotSince.Equal(legacyRow.CategorizeSince.UTC()) {
		t.Errorf("categorization did not preserve legacy start: got %v want %v", cat.ActiveSince, legacyRow.CategorizeSince)
	}
	// Repeat confirmation cannot create another connection or rerun anything.
	request("POST", "/ai/connections", fmt.Sprintf(`{"adopt_existing":true,"confirm":true,"preview_version":%q}`, before.Data.Adoption.PreviewVersion), cookie, http.StatusConflict)
	check(g.Model(&model.AIConnection{}).Count(&connCount).Error)
	if connCount != 1 {
		t.Fatalf("repeat adoption created %d connections", connCount)
	}

	// Changing personal Q&A leaves the other three use cases intact; changing
	// an existing target requires a fresh categorization confirmation.
	qa := useCaseByKey(t, adopted, "personal_qa")
	changed := decodeAISettings(t, request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-5.6-sol","effort":null,"revision":%d,"config_version":%q}`, newConn.ID, qa.Revision, adopted.Data.Version), cookie, http.StatusOK).Body.Bytes())
	changedQA := useCaseByKey(t, changed, "personal_qa")
	if !changedQA.Enabled || changedQA.Model != "gpt-5.6-sol" || changedQA.Revision != qa.Revision+1 {
		t.Fatalf("changed personal Q&A = %+v", changedQA)
	}
	if useCaseByKey(t, changed, "household_qa").Model != "gpt-4o-mini" ||
		useCaseByKey(t, changed, "statement_extraction").Model != "gpt-6-luna" ||
		useCaseByKey(t, changed, "categorization").Model != "gpt-6-luna" {
		t.Fatal("changing personal Q&A disturbed another use case")
	}
	// Categorization target change without the explicit all-instance confirmation.
	oldCat := useCaseByKey(t, changed, "categorization")
	request("PUT", "/ai/use-cases/categorization", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-4o-mini","revision":%d,"config_version":%q,"confirm":false}`, newConn.ID, oldCat.Revision, changed.Data.Version), cookie, http.StatusBadRequest)
}

// TestAIUseCaseRouting resolves the confirmed targets independently, showing
// the exact provider/model/effort sent by each use case and that switching one
// Q&A does not alter the other three.
// TestSharedCategorizationChoice checks that categorization is one global row
// shared across every signed-in user, independent from the other three use
// cases, and that old per-user allow flags do not add another choice.
func TestSharedCategorizationChoice(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(g.Exec("DELETE FROM ai_use_cases").Error)
	check(g.Exec("DELETE FROM ai_connections").Error)
	sum := sha256.Sum256([]byte("synthetic-shared-session"))
	box, err := crypto.NewSecretBox(sum[:])
	check(err)
	usd := testutil.LookupUSDAssetID(t, g)
	admin := model.User{
		Email: fmt.Sprintf("shared-admin-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	member := model.User{
		Email: fmt.Sprintf("shared-member-%d@example.test", time.Now().UnixNano()), PasswordHash: "x",
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(g.Create(&admin).Error)
	check(g.Create(&member).Error)
	// Legacy per-user enabled rows are history only.
	check(g.Create(&model.UserSettings{UserID: member.ID, PreferredProvider: "openai", AutoCategorize: true, CategorizeSince: new(time.Now().UTC()), ReasoningEffort: "none"}).Error)
	svc := service.NewGlobalAISettingsService(repository.NewGlobalAISettingsRepository(g), repository.NewUserSettingsRepository(g), repository.NewUserRepository(g), box).WithDB(g)
	conn, err := svc.CreateConnection(t.Context(), admin.ID, service.CreateAIConnectionInput{Name: "Shared", Protocol: "openai", Endpoint: "https://api.openai.com/v1", APIKey: "fixture-key"})
	check(err)
	_, err = svc.SaveUseCase(t.Context(), admin.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: "gpt-6-luna", ExpectedRevision: 0, Confirm: true})
	check(err)
	_, err = svc.SaveUseCase(t.Context(), admin.ID, model.AIUseCaseStatementExtraction, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: "gpt-5.6-sol", ExpectedRevision: 0})
	check(err)
	adminView, err := svc.Get(t.Context(), admin.ID)
	check(err)
	memberView, err := svc.Get(t.Context(), member.ID)
	check(err)
	if !memberView.CanManage {
		// Member allowed to read active summaries only.
		memberView, err = svc.Get(t.Context(), member.ID)
		check(err)
	}
	catAdmin := useCaseByKey(t, decodeAISettings(t, mustMarshalView(t, adminView)), "categorization")
	if !catAdmin.Enabled || catAdmin.Model != "gpt-6-luna" {
		t.Fatalf("global categorization = %+v", catAdmin)
	}
	var memberCat, memberExtraction *struct {
		Key     string `json:"key"`
		Enabled bool   `json:"enabled"`
		Model   string `json:"model"`
	}
	for _, uc := range memberView.UseCases {
		copy := uc
		if uc.Key == model.AIUseCaseCategorization {
			memberCat = &struct {
				Key     string `json:"key"`
				Enabled bool   `json:"enabled"`
				Model   string `json:"model"`
			}{copy.Key, copy.Enabled, copy.Model}
		}
		if uc.Key == model.AIUseCaseStatementExtraction {
			memberExtraction = &struct {
				Key     string `json:"key"`
				Enabled bool   `json:"enabled"`
				Model   string `json:"model"`
			}{copy.Key, copy.Enabled, copy.Model}
		}
	}
	if memberCat == nil || !memberCat.Enabled || memberCat.Model != "gpt-6-luna" || memberExtraction == nil || memberExtraction.Model != "gpt-5.6-sol" {
		t.Fatalf("member summaries = cat %+v, extraction %+v", memberCat, memberExtraction)
	}
	var catRows int64
	check(g.Model(&model.AIUseCaseConfig{}).Where("key = ?", model.AIUseCaseCategorization).Count(&catRows).Error)
	if catRows != 1 {
		t.Fatalf("categorization rows = %d, want 1", catRows)
	}
	// Change only categorization; extraction keeps its choice.
	effort := "low"
	updated, err := svc.SaveUseCase(t.Context(), admin.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: "gpt-6-luna", Effort: &effort, ExpectedRevision: catAdmin.Revision, Confirm: true})
	check(err)
	if useCaseByKey(t, decodeAISettings(t, mustMarshalView(t, updated)), "statement_extraction").Model != "gpt-5.6-sol" {
		t.Fatal("changing categorization changed statement extraction")
	}

	// --- Explicit adoption keeps each member's own historical permission. ---
	check(g.Exec("DELETE FROM ai_use_cases").Error)
	check(g.Exec("DELETE FROM ai_connections").Error)
	newUser := func(label string, isAdmin bool) *model.User {
		u := model.User{
			Email: fmt.Sprintf("license-%s-%d@example.test", label, time.Now().UnixNano()), PasswordHash: "x", IsAdmin: isAdmin,
			PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		check(g.Create(&u).Error)
		return &u
	}
	admin2 := newUser("admin2", true)
	licensed := newUser("licensed", false)
	unlicensed := newUser("unlicensed", false)
	otherModel := newUser("other-model", false)
	otherEndpoint := newUser("other-endpoint", false)
	enc := func(v string) []byte { b, e := box.Encrypt([]byte(v)); check(e); return b }
	sinceAdmin := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	sinceLicensed := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sinceOther := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	official := "https://api.openai.com/v1"
	luna, otherName, proxy := "gpt-6-luna", "gpt-4o", "https://proxy.example.test/v1"
	check(g.Create(&model.UserSettings{UserID: admin2.ID, PreferredProvider: "openai", APIEndpoint: new(official), APITokenEnc: enc("admin-legacy-key"), PreferredModel: new(luna), AutoCategorize: true, CategorizeSince: &sinceAdmin, ReasoningEffort: "high"}).Error)
	check(g.Create(&model.UserSettings{UserID: licensed.ID, PreferredProvider: "openai", APIEndpoint: new(official), APITokenEnc: enc("member-legacy-key"), PreferredModel: new(luna), AutoCategorize: true, CategorizeSince: &sinceLicensed, ReasoningEffort: "low"}).Error)
	check(g.Create(&model.UserSettings{UserID: unlicensed.ID, PreferredProvider: "openai", APIEndpoint: new(official), APITokenEnc: enc("member-unlicensed-key"), PreferredModel: new(luna), AutoCategorize: false}).Error)
	check(g.Create(&model.UserSettings{UserID: otherModel.ID, PreferredProvider: "openai", APIEndpoint: new(official), APITokenEnc: enc("member-model-key"), PreferredModel: new(otherName), AutoCategorize: true, CategorizeSince: &sinceOther, ReasoningEffort: "low"}).Error)
	check(g.Create(&model.UserSettings{UserID: otherEndpoint.ID, PreferredProvider: "openai", APIEndpoint: new(proxy), APITokenEnc: enc("member-endpoint-key"), PreferredModel: new(luna), AutoCategorize: true, CategorizeSince: &sinceOther, ReasoningEffort: "low"}).Error)

	legacySvc := service.NewGlobalAISettingsService(repository.NewGlobalAISettingsRepository(g), repository.NewUserSettingsRepository(g), repository.NewUserRepository(g), box).WithDB(g)
	preAdopt, err := legacySvc.Get(t.Context(), admin2.ID)
	check(err)
	if preAdopt.Adoption == nil || !preAdopt.Adoption.AutoCategorize {
		t.Fatalf("adoption preview missing: %+v", preAdopt.Adoption)
	}
	adopted, err := legacySvc.AdoptLegacy(t.Context(), admin2.ID, service.AdoptLegacyInput{Confirm: true, PreviewVersion: preAdopt.Adoption.PreviewVersion})
	check(err)
	adoptedConnID := adopted.Connections[0].ID
	var catCfg model.AIUseCaseConfig
	check(g.First(&catCfg, "key = ?", model.AIUseCaseCategorization).Error)
	if catCfg.CategorizationLicense != model.AICategorizationLicenseLegacy {
		t.Fatalf("adopted categorization license = %q, want legacy", catCfg.CategorizationLicense)
	}
	if catCfg.ActiveSince == nil || !catCfg.ActiveSince.Equal(sinceAdmin) {
		t.Fatalf("adopted active_since = %v, want admin legacy start %v", catCfg.ActiveSince, sinceAdmin)
	}
	// Resolution uses only global model/key/depth, with each member's own start.
	for _, tc := range []struct {
		name string
		uid  int64
		want *time.Time
	}{
		{"admin", admin2.ID, &sinceAdmin},
		{"licensed", licensed.ID, &sinceLicensed},
		{"unlicensed", unlicensed.ID, nil},
		{"other-model", otherModel.ID, nil},
		{"other-endpoint", otherEndpoint.ID, nil},
	} {
		p, rerr := legacySvc.ResolveCategorizationForUser(t.Context(), tc.uid)
		check(rerr)
		if tc.want == nil {
			if p != nil {
				t.Errorf("%s resolved without matching legacy permission: %+v", tc.name, p)
			}
			continue
		}
		if p == nil || p.Since == nil || !p.Since.Equal(*tc.want) || p.Model != luna || p.Effort != "high" || p.Token != "admin-legacy-key" || p.ConnectionID != adoptedConnID {
			t.Errorf("%s resolution = %+v, want global target with own start %v", tc.name, p, tc.want)
		}
	}

	// Daily sends only each permitted member's post-start merchant text, to
	// the global target/model/key, and never sends unlicensed or mismatched
	// members' history.
	makeAccount := func(uid int64, name string) int64 {
		acc := model.Account{UserID: uid, Name: name, InstitutionSlug: "fixture", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
		check(g.Create(&acc).Error)
		return acc.ID
	}
	makeTxn := func(uid, acct int64, merchantName string, date time.Time) {
		desc := merchantName
		tx := model.Transaction{UserID: uid, AccountID: acct, AssetID: usd, Amount: decimal.NewFromInt(-12), Description: &desc, MerchantName: &desc, TransactionDate: date, Source: "manual", Kind: model.KindFlow}
		check(g.Create(&tx).Error)
	}
	seedFor := func(u *model.User, prefix string, rows ...struct {
		merchant string
		date     time.Time
	}) {
		acct := makeAccount(u.ID, prefix+" account")
		for _, r := range rows {
			makeTxn(u.ID, acct, r.merchant, r.date)
		}
	}
	seedFor(admin2, "admin2",
		struct {
			merchant string
			date     time.Time
		}{"ADMIN-OLD-MERCHANT", time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)},
		struct {
			merchant string
			date     time.Time
		}{"ADMIN-NEW-MERCHANT", time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)})
	seedFor(licensed, "licensed",
		struct {
			merchant string
			date     time.Time
		}{"LICENSED-OLD-MERCHANT", time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)},
		struct {
			merchant string
			date     time.Time
		}{"LICENSED-NEW-MERCHANT", time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)})
	seedFor(unlicensed, "unlicensed", struct {
		merchant string
		date     time.Time
	}{"UNAPPROVED-MERCHANT", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)})
	seedFor(otherModel, "other-model", struct {
		merchant string
		date     time.Time
	}{"OTHER-MODEL-MERCHANT", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)})
	seedFor(otherEndpoint, "other-endpoint", struct {
		merchant string
		date     time.Time
	}{"OTHER-ENDPOINT-MERCHANT", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)})

	var recorded []licensingCall
	var recMu sync.Mutex
	factory := func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		call := &licensingCall{provider: *p}
		return &licensingCategorizer{call: call, mu: &recMu, all: &recorded}, nil
	}
	patternsSvc := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).
		WithBulkApply(repository.NewTransactionRepository(g), g).WithVerdictThreshold(.6).WithGlobalPatterns(legacySvc, factory, 20)
	for _, tc := range []struct {
		name   string
		uid    int64
		calls  int
		want   []string
		absent []string
	}{
		{"admin", admin2.ID, 1, []string{"ADMIN-NEW-MERCHANT"}, []string{"ADMIN-OLD-MERCHANT"}},
		{"licensed", licensed.ID, 1, []string{"LICENSED-NEW-MERCHANT"}, []string{"LICENSED-OLD-MERCHANT"}},
		{"unlicensed", unlicensed.ID, 0, nil, []string{"UNAPPROVED-MERCHANT"}},
		{"other-model", otherModel.ID, 0, nil, []string{"OTHER-MODEL-MERCHANT"}},
		{"other-endpoint", otherEndpoint.ID, 0, nil, []string{"OTHER-ENDPOINT-MERCHANT"}},
	} {
		budget := 20
		res, derr := patternsSvc.Daily(t.Context(), tc.uid, &budget)
		if derr != nil || res.Calls != tc.calls {
			t.Errorf("%s Daily calls=%d err=%v, want %d calls", tc.name, res.Calls, derr, tc.calls)
		}
	}
	if len(recorded) != 2 {
		t.Fatalf("recorded outbound batches = %d, want 2 (admin + licensed): %+v", len(recorded), recorded)
	}
	seenMerchants := map[string]bool{}
	for _, call := range recorded {
		if call.provider.Token != "admin-legacy-key" || call.provider.Model != luna || call.provider.Effort != "high" || call.provider.Provider != "openai" || call.provider.Host != "api.openai.com" {
			t.Errorf("outbound target = %+v, want global adopted key/model/high", call.provider)
		}
		for _, cand := range call.candidates {
			if cand.MerchantName == nil {
				t.Fatal("candidate without merchant")
			}
			seenMerchants[*cand.MerchantName] = true
		}
	}
	for _, want := range []string{"ADMIN-NEW-MERCHANT", "LICENSED-NEW-MERCHANT"} {
		if !seenMerchants[want] {
			t.Errorf("outbound candidates missing %s: %+v", want, seenMerchants)
		}
	}
	for _, absent := range []string{"ADMIN-OLD-MERCHANT", "LICENSED-OLD-MERCHANT", "UNAPPROVED-MERCHANT", "OTHER-MODEL-MERCHANT", "OTHER-ENDPOINT-MERCHANT"} {
		if seenMerchants[absent] {
			t.Errorf("outbound candidates unexpectedly included %s", absent)
		}
	}

	// A pure depth change keeps the adopted legacy scope and each member's
	// original start.
	var viewBefore model.AIUseCaseConfig
	check(g.First(&viewBefore, "key = ?", model.AIUseCaseCategorization).Error)
	low := "low"
	_, err = legacySvc.SaveUseCase(t.Context(), admin2.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &adoptedConnID, Model: luna, Effort: &low, ExpectedRevision: viewBefore.Revision})
	check(err)
	var viewAfter model.AIUseCaseConfig
	check(g.First(&viewAfter, "key = ?", model.AIUseCaseCategorization).Error)
	if viewAfter.CategorizationLicense != model.AICategorizationLicenseLegacy || viewAfter.ActiveSince == nil || !viewAfter.ActiveSince.Equal(sinceAdmin) {
		t.Fatalf("depth change altered legacy scope: %+v", viewAfter)
	}
	p, err := legacySvc.ResolveCategorizationForUser(t.Context(), licensed.ID)
	check(err)
	if p == nil || p.Since == nil || !p.Since.Equal(sinceLicensed) || p.Effort != "low" {
		t.Fatalf("licensed member after depth change = %+v, want own start and new depth", p)
	}

	// An explicit new instance-wide enable is the other source: it starts at
	// the administrator's confirmation and never backfills older transactions.
	check(g.Exec("DELETE FROM ai_use_cases").Error)
	check(g.Exec("DELETE FROM ai_connections").Error)
	var mockCalls int
	var mockBodies []string
	var mockMu sync.Mutex
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mockMu.Lock()
		mockCalls++
		mockBodies = append(mockBodies, string(body))
		mockMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"verdicts\":[]}"}}]}`)
	}))
	defer mockSrv.Close()
	admin3 := newUser("admin3", true)
	member3 := newUser("member3", false)
	conn3, err := legacySvc.CreateConnection(t.Context(), admin3.ID, service.CreateAIConnectionInput{Name: "Explicit", Protocol: "openai", Endpoint: mockSrv.URL + "/v1", APIKey: "explicit-key"})
	check(err)
	beforeEnable := time.Now().UTC().Add(-time.Second)
	view3, err := legacySvc.SaveUseCase(t.Context(), admin3.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &conn3.ID, Model: luna, Effort: &low, Confirm: true})
	check(err)
	afterEnable := time.Now().UTC().Add(time.Second)
	catView := useCaseByKey(t, decodeAISettings(t, mustMarshalView(t, view3)), "categorization")
	if catView.ActiveSince == nil {
		t.Fatal("explicit enable missing active_since")
	}
	enabledAt, perr := time.Parse(time.RFC3339Nano, *catView.ActiveSince)
	check(perr)
	if enabledAt.Before(beforeEnable) || enabledAt.After(afterEnable) {
		t.Fatalf("explicit enable start = %v, outside [%v, %v]", enabledAt, beforeEnable, afterEnable)
	}
	var explicitCfg model.AIUseCaseConfig
	check(g.First(&explicitCfg, "key = ?", model.AIUseCaseCategorization).Error)
	if explicitCfg.CategorizationLicense != model.AICategorizationLicenseInstance {
		t.Fatalf("explicit enable license = %q, want instance", explicitCfg.CategorizationLicense)
	}
	// A member with no legacy permission at all is covered by the explicit
	// instance-wide enable from its start onward.
	acct3 := makeAccount(member3.ID, "member3 account")
	now3 := time.Now().UTC()
	makeTxn(member3.ID, acct3, "BEFORE-ENABLE-MERCHANT", now3.Add(-48*time.Hour))
	check(g.Exec("UPDATE transactions SET created_at = ?, transaction_date = ? WHERE user_id = ? AND merchant_name = ?", now3.Add(-48*time.Hour), now3.Add(-48*time.Hour), member3.ID, "BEFORE-ENABLE-MERCHANT").Error)
	makeTxn(member3.ID, acct3, "AFTER-ENABLE-MERCHANT", now3.Add(24*time.Hour))
	check(g.Exec("UPDATE transactions SET created_at = ?, transaction_date = ? WHERE user_id = ? AND merchant_name = ?", now3.Add(2*time.Hour), now3.Add(24*time.Hour), member3.ID, "AFTER-ENABLE-MERCHANT").Error)
	realPatterns := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).
		WithBulkApply(repository.NewTransactionRepository(g), g).WithVerdictThreshold(.6).WithGlobalPatterns(legacySvc, ai.NewPatternCategorizer, 20)
	budget3 := 20
	res3, derr := realPatterns.Daily(t.Context(), member3.ID, &budget3)
	if derr != nil || res3.Calls != 1 {
		t.Fatalf("explicit enable Daily calls=%d err=%v, want 1", res3.Calls, derr)
	}
	mockMu.Lock()
	defer mockMu.Unlock()
	if mockCalls != 1 || len(mockBodies) != 1 {
		t.Fatalf("mock provider calls = %d, want 1", mockCalls)
	}
	if !strings.Contains(mockBodies[0], "AFTER-ENABLE-MERCHANT") || strings.Contains(mockBodies[0], "BEFORE-ENABLE-MERCHANT") {
		t.Fatalf("explicit enable request body candidates mismatch: %s", mockBodies[0])
	}
	if !strings.Contains(mockBodies[0], `"model":"`+luna+`"`) || !strings.Contains(mockBodies[0], `"reasoning_effort":"low"`) {
		t.Fatalf("explicit enable request missing model/depth: %s", mockBodies[0])
	}
}

type licensingCall struct {
	provider   service.ResolvedProvider
	candidates []categorization.Candidate
}

type licensingCategorizer struct {
	call *licensingCall
	mu   *sync.Mutex
	all  *[]licensingCall
}

func (c *licensingCategorizer) Categorize(_ context.Context, candidates []categorization.Candidate, _ []categorization.CategoryOption) ([]categorization.Verdict, error) {
	copyCandidates := append([]categorization.Candidate(nil), candidates...)
	c.call.candidates = copyCandidates
	c.mu.Lock()
	*c.all = append(*c.all, licensingCall{provider: c.call.provider, candidates: copyCandidates})
	c.mu.Unlock()
	return nil, nil
}

func (c *licensingCategorizer) Name() string { return "licensing-mock" }

func mustMarshalView(t *testing.T, view *service.GlobalAISettingsView) []byte {
	t.Helper()
	raw, err := json.Marshal(struct {
		Data *service.GlobalAISettingsView `json:"data"`
	}{Data: view})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAIUseCaseRouting(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(g.Exec("DELETE FROM ai_use_cases").Error)
	check(g.Exec("DELETE FROM ai_connections").Error)
	cfg := config.Config{SessionSecret: "synthetic-routing-session"}
	sum := sha256.Sum256([]byte(cfg.SessionSecret))
	box, err := crypto.NewSecretBox(sum[:])
	check(err)
	usd := testutil.LookupUSDAssetID(t, g)
	admin := model.User{
		Email: fmt.Sprintf("routing-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(g.Create(&admin).Error)
	svc := service.NewGlobalAISettingsService(repository.NewGlobalAISettingsRepository(g), repository.NewUserSettingsRepository(g), repository.NewUserRepository(g), box).WithDB(g)
	conn, err := svc.CreateConnection(t.Context(), admin.ID, service.CreateAIConnectionInput{Name: "Local OpenAI", Protocol: "openai", Endpoint: "https://api.openai.com/v1", APIKey: "fixture-key"})
	check(err)
	confirm := true
	_, err = svc.SaveUseCase(t.Context(), admin.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: "gpt-6-luna", ExpectedRevision: 0, Confirm: confirm})
	check(err)
	for _, key := range []string{model.AIUseCaseStatementExtraction, model.AIUseCasePersonalQA, model.AIUseCaseHouseholdQA} {
		modelID := "gpt-6-luna"
		if key == model.AIUseCasePersonalQA || key == model.AIUseCaseHouseholdQA {
			modelID = "gpt-4o-mini"
		}
		_, err = svc.SaveUseCase(t.Context(), admin.ID, key, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: modelID, ExpectedRevision: 0})
		check(err)
	}
	cat, err := svc.ResolveCategorization(t.Context())
	check(err)
	extract, err := svc.Resolve(t.Context(), model.AIUseCaseStatementExtraction)
	check(err)
	personal, err := svc.Resolve(t.Context(), model.AIUseCasePersonalQA)
	check(err)
	household, err := svc.Resolve(t.Context(), model.AIUseCaseHouseholdQA)
	check(err)
	if cat == nil || cat.Model != "gpt-6-luna" || cat.Effort != "" || extract == nil || extract.Model != "gpt-6-luna" || extract.Effort != "" {
		t.Fatalf("categorization/extraction targets = %+v / %+v", cat, extract)
	}
	if personal == nil || personal.Model != "gpt-4o-mini" || personal.Effort != "" || household == nil || household.Model != "gpt-4o-mini" || household.Effort != "" {
		t.Fatalf("QA targets = %+v / %+v", personal, household)
	}
	// Explicit depth on categorization is the only target that sends effort.
	view, err := svc.Get(t.Context(), admin.ID)
	check(err)
	var catRevision int64
	for _, uc := range view.UseCases {
		if uc.Key == model.AIUseCaseCategorization {
			catRevision = uc.Revision
		}
	}
	effort := "high"
	_, err = svc.SaveUseCase(t.Context(), admin.ID, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: "gpt-6-luna", Effort: &effort, ExpectedRevision: catRevision, Confirm: true})
	check(err)
	cat, err = svc.ResolveCategorization(t.Context())
	check(err)
	if cat.Effort != "high" {
		t.Fatalf("categorization effort = %q, want high", cat.Effort)
	}
	if p, _ := svc.Resolve(t.Context(), model.AIUseCasePersonalQA); p.Model != "gpt-4o-mini" || p.Effort != "" {
		t.Fatalf("personal target changed with categorization: %+v", p)
	}
}
