package router

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func registerRecords(t *mcpserver.DebugTools, svc *plaid.CorrectionReceipts) {
	if !t.IsUnified() {
		return
	}
	result := func(data any, err error) (mcpserver.DebugResult, error) {
		if err != nil {
			return mcpserver.DebugResult{}, mcpserver.DebugError("Check ownership, editable fields, references and current values. Check the receipt before retrying with a fresh preview.")
		}
		return mcpserver.DebugResult{Data: data}, nil
	}
	mcpserver.AddDebugTool(t, "records", "Supply table to list writable fields, plus id to read a row. Tables: accounts (manual USD creation), transactions (manual cash creation, unpaired flows), categories, categorization_rules, budgets, savings_goals, plaid_transaction_links (retired unresolved decisions). Use the domain reads for lists.",
		func(ctx context.Context, user int64, in struct {
			Table string `json:"table"`
			ID    int64  `json:"id,omitempty"`
		}) (mcpserver.DebugResult, error) {
			return result(svc.ReadRecord(ctx, user, in.Table, in.ID))
		})
	mcpserver.AddDebugTool(t, "record_preview", "Preview edits across tables. Use read_records for fields. Creates omit id. Delete is soft. Final domain validation runs at apply. No file, bank or sharing changes.",
		func(ctx context.Context, user int64, in struct {
			Edits []plaid.RecordEdit `json:"edits"`
		}) (mcpserver.DebugResult, error) {
			return result(svc.PreviewRecords(ctx, user, plaid.RecordRequest{Edits: in.Edits}))
		})
	mcpserver.AddCorrectionTool(t, "apply_records", "With owner approval submit the same edits, preview digest and a unique operation_id. Get separate deletion approval. Check ledger read_correction_receipt after lost responses.", true,
		func(ctx context.Context, user int64, in struct {
			Edits       []plaid.RecordEdit `json:"edits"`
			Digest      string             `json:"digest"`
			OperationID string             `json:"operation_id"`
		}) (mcpserver.DebugResult, error) {
			return result(svc.ApplyRecords(ctx, user, plaid.RecordOrder{RecordRequest: plaid.RecordRequest{Edits: in.Edits}, OperationID: in.OperationID, Digest: in.Digest}))
		})
	mcpserver.AddDebugTool(t, "record_undo", "Preview reversal of one unchanged apply_records receipt.", func(ctx context.Context, user int64, in struct {
		UndoOf int64 `json:"undo_of"`
	}) (mcpserver.DebugResult, error) {
		return result(svc.PreviewRecords(ctx, user, plaid.RecordRequest{UndoOf: in.UndoOf}))
	})
	mcpserver.AddCorrectionTool(t, "undo_records", "After separate owner approval copy undo_of, digest from read_record_undo and a new operation_id.", true,
		func(ctx context.Context, user int64, in struct {
			UndoOf      int64  `json:"undo_of"`
			Digest      string `json:"digest"`
			OperationID string `json:"operation_id"`
		}) (mcpserver.DebugResult, error) {
			return result(svc.ApplyRecords(ctx, user, plaid.RecordOrder{RecordRequest: plaid.RecordRequest{UndoOf: in.UndoOf}, OperationID: in.OperationID, Digest: in.Digest}))
		})
}
