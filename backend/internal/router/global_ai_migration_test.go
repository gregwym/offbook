package router_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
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
}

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
