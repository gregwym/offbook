package statementfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Upload takes a file through the import dialog over HTTP and returns the answer
// that the owner sees at the end: {"data": result} of the preview or, with
// commit=true, of the import. do sends a request as the owner.
//
// Fields: commit, review (JSON), row_categories (JSON), consent, config_version,
// and the columns that the owner chose: date_col, date_format, amount_col, …
//
// A file whose columns stay open answers 400 IMPORT_UNMAPPABLE with those columns,
// and one that could not be read 422 with the code of the failure.
func Upload(t testing.TB, do func(*http.Request) *httptest.ResponseRecorder, accountID int64, filename string, data []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	commit := fields["commit"] == "true"
	columns := columnsOf(fields)
	form := map[string]string{"allow_duplicate": "true"}
	if !commit && columns == nil {
		form["consent"], form["config_version"] = fields["consent"], fields["config_version"]
	}
	rec := do(Multipart(t, fmt.Sprintf("/api/v1/imports?account_id=%d", accountID), filename, data, form))
	if rec.Code != http.StatusAccepted {
		return rec
	}
	job := decodeJob(t, rec)
	waited := job.Status == "extracted" // from an earlier upload
	job = wait(t, do, job.ID)
	again := columns != nil
	if waited && commit && job.Preview != nil && (columns == nil || reflect.DeepEqual(*columns, job.Preview.Mapping)) {
		again = false // the owner commits what they saw
	} else if waited && !commit {
		again = true
	}
	if again {
		read := map[string]any{"columns": columns}
		if !commit {
			read["consent"], read["config_version"] = fields["consent"] == "true", fields["config_version"]
		}
		if rec := do(post(t, job.ID, "read", read)); rec.Code != http.StatusAccepted {
			return rec
		}
		job = wait(t, do, job.ID)
	}
	switch {
	case job.Status == "failed":
		return answer(t, http.StatusUnprocessableEntity, map[string]any{"code": job.ErrorCode, "error": job.ErrorMessage})
	case job.Columns != nil:
		return answer(t, http.StatusBadRequest, struct {
			Code string `json:"code"`
			*service.OpenColumns
		}{"IMPORT_UNMAPPABLE", job.Columns})
	}
	body := map[string]any{}
	if raw := fields["review"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
	}
	if raw := fields["row_categories"]; raw != "" {
		if !json.Valid([]byte(raw)) {
			req := post(t, job.ID, "commit", nil)
			req.Body = io.NopCloser(strings.NewReader(`{"row_categories":` + raw + `}`))
			return do(req)
		}
		body["row_categories"] = json.RawMessage(raw)
	}
	if !commit && len(body) == 0 {
		return answer(t, http.StatusOK, map[string]any{"data": job.Preview})
	}
	if version, _ := body["version"].(string); !commit || version == "" {
		body["preview"] = true
		rec := do(post(t, job.ID, "commit", body))
		if !commit || rec.Code != http.StatusOK {
			return rec
		}
		var seen struct{ Data service.ImportResult }
		if err := json.Unmarshal(rec.Body.Bytes(), &seen); err != nil {
			t.Fatal(err)
		}
		delete(body, "preview")
		body["version"] = seen.Data.Version
	}
	return do(post(t, job.ID, "commit", body))
}

// Multipart is the upload of one file.
func Multipart(t testing.TB, path, filename string, data []byte, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func columnsOf(fields map[string]string) *ingestion.ColumnMapping {
	m := ingestion.ColumnMapping{
		Date: fields["date_col"], DateFormat: fields["date_format"], Description: fields["description_col"],
		Amount: fields["amount_col"], Debit: fields["debit_col"], Credit: fields["credit_col"],
		Activity: fields["activity_col"], Symbol: fields["symbol_col"], Quantity: fields["quantity_col"],
		Balance: fields["balance_col"], Currency: fields["currency_col"], CurrencyCode: fields["currency_code"],
		FlipSign: fields["flip_sign"] == "true", Unsigned: fields["unsigned"] == "true",
	}
	if reflect.DeepEqual(m, ingestion.ColumnMapping{}) {
		return nil
	}
	return &m
}

func post(t testing.TB, jobID int64, action string, body any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/imports/%d/%s", jobID, action), bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func wait(t testing.TB, do func(*http.Request) *httptest.ResponseRecorder, jobID int64) *service.ImportJobView {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rec := do(httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/imports/%d", jobID), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("import %d = %d %s", jobID, rec.Code, rec.Body)
		}
		if job := decodeJob(t, rec); job.Status != "processing" {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("import %d did not end", jobID)
		}
	}
}

func decodeJob(t testing.TB, rec *httptest.ResponseRecorder) *service.ImportJobView {
	t.Helper()
	var body struct{ Data service.ImportJobView }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode import: %v body=%s", err, rec.Body)
	}
	return &body.Data
}

func answer(t testing.TB, status int, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	rec.WriteHeader(status)
	_, _ = rec.Write(raw)
	return rec
}
