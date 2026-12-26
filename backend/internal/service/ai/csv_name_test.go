package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestCSVNameHTTPRoundtrip(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"0,Savings transfer\n1,Payroll from Northwind\n"}}]}`)
	}))
	defer srv.Close()
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.(categorization.Namer).NameCSV(context.Background(), []categorization.NameCandidate{
		{Ref: 0, Direction: "debit", Description: "Transfer To Savings"},
		{Ref: 1, Direction: "credit", Description: "Deposit From Northwind Payroll"},
	}, nil)
	if err != nil {
		t.Fatalf("NameCSV: %v", err)
	}
	if len(got) != 2 || got[0].Name != "Savings transfer" || got[1].Name != "Payroll from Northwind" {
		t.Fatalf("names = %+v", got)
	}
	var sent struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Model != "demo" || len(sent.Messages) != 2 || !strings.Contains(sent.Messages[0].Content, "short, readable names") {
		t.Errorf("request = %s", body)
	}
	for _, want := range []string{"ref,direction,description", "0,debit,Transfer To Savings", "1,credit,Deposit From Northwind Payroll"} {
		if !strings.Contains(sent.Messages[1].Content, want) {
			t.Errorf("user prompt missing %q: %s", want, sent.Messages[1].Content)
		}
	}
	for _, forbidden := range []string{"account_id", "transaction_id", "user_id", "123456789"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("request leaked %q: %s", forbidden, body)
		}
	}
}

func TestCSVNameHTTPPartialAndGarbled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"0,Netflix\n1,\nbad-row\n"}}]}`)
	}))
	defer srv.Close()
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.(categorization.Namer).NameCSV(context.Background(), []categorization.NameCandidate{
		{Ref: 0, Direction: "debit", Description: "Netflix"},
		{Ref: 1, Direction: "debit", Description: "Harbor Market"},
	}, nil)
	if !errors.Is(err, service.AnalysisInvalid) {
		t.Fatalf("err = %v, want AnalysisInvalid", err)
	}
	if len(got) != 1 || got[0].Ref != 0 || got[0].Name != "Netflix" {
		t.Fatalf("valid partial answer lost: %+v", got)
	}
}
