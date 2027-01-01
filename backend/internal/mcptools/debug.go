package mcptools

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// maxSQLBytes keeps a result under the size of one MCP message. It is checked
// before anything is saved, so a write never succeeds without its answer.
const maxSQLBytes = 512 << 10

// actsAs is the user a call works for: the one it names, or the key's own.
func (src Sources) actsAs(ctx context.Context, own int64, named mcpserver.ID) (int64, error) {
	if named == 0 || int64(named) == own {
		return own, nil
	}
	if !AccessFrom(ctx).Debug() {
		return 0, service.NewInputError("user_id needs a Debug key. An administrator can change this key in Settings → AI assistant access.")
	}
	var found int64
	if err := src.DB.WithContext(ctx).Model(&model.User{}).Where("id = ?", int64(named)).Count(&found).Error; err != nil {
		return 0, err
	}
	if found == 0 {
		return 0, service.NewInputError("there is no user %d", named)
	}
	return int64(named), nil
}

type sqlInput struct {
	Statements []string `json:"statements" jsonschema:"PostgreSQL statements, one in each item. They run in order and are saved together: if one fails, none is kept."`
	Preview    bool     `json:"preview,omitempty" jsonschema:"Run the statements and show their results without keeping them."`
}

// sqlResult is what one statement returned. Values are PostgreSQL text, so
// amounts stay exact.
type sqlResult struct {
	Columns []string    `json:"columns,omitempty"`
	Rows    [][]*string `json:"rows,omitempty"`
	Command string      `json:"command"`
}

// endsTransaction matches a statement that would save a preview, or part of a
// list that fails later. Comments can stand before it.
var endsTransaction = regexp.MustCompile(`(?is)^(?:\s|;|--[^\n]*(?:\n|$)|/\*.*?\*/)*(commit|end|rollback|abort)\b`)

var errSQLPreview = errors.New("mcptools: preview")

func (src Sources) sqlTool() mcpserver.Tool {
	return mcpserver.NewTool("sql", "Run SQL", "Read or write any table of this Offbook, for every user. Look in information_schema for the tables and columns. "+
		"This changes stored rows directly: balances are not worked out again, and there is no receipt or undo. For ledger records prefer change with user_id.",
		mcpserver.Effect{Writes: true, Destroys: true}, src.runSQL).ForDebug()
}

func (src Sources) runSQL(ctx context.Context, _ int64, in sqlInput) (any, error) {
	if len(in.Statements) == 0 {
		return nil, service.NewInputError("provide at least one statement")
	}
	for _, statement := range in.Statements {
		if found := endsTransaction.FindStringSubmatch(statement); found != nil {
			return nil, service.NewInputError("leave out %s: the statements already run in one transaction", found[1])
		}
	}
	pool, err := src.DB.DB()
	if err != nil {
		return nil, err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, err
	}
	// SET, temporary tables and locks outlive a transaction, so this connection
	// is thrown away instead of serving other requests.
	defer func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }()
	results, err := runInOne(ctx, conn, in)
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return nil, service.NewInputError("%s", strings.TrimSpace(refused.Error()+" "+refused.Detail+" "+refused.Hint))
	}
	if err != nil {
		return nil, err
	}
	return struct {
		ReadAt  time.Time   `json:"read_at"`
		Preview bool        `json:"preview,omitempty"`
		Results []sqlResult `json:"results"`
	}{time.Now().UTC(), in.Preview, results}, nil
}

func runInOne(ctx context.Context, conn *sql.Conn, in sqlInput) ([]sqlResult, error) {
	results := make([]sqlResult, 0, len(in.Statements))
	err := conn.Raw(func(raw any) error {
		return pgx.BeginFunc(ctx, raw.(*stdlib.Conn).Conn(), func(tx pgx.Tx) error {
			size := 0
			for _, statement := range in.Statements {
				out, err := runOne(ctx, tx.Conn().PgConn(), statement, &size)
				if err != nil {
					return err
				}
				results = append(results, out)
			}
			if in.Preview {
				return errSQLPreview
			}
			return nil
		})
	})
	if errors.Is(err, errSQLPreview) {
		err = nil
	}
	return results, err
}

func runOne(ctx context.Context, conn *pgconn.PgConn, statement string, size *int) (sqlResult, error) {
	var out sqlResult
	reader := conn.ExecParams(ctx, statement, nil, nil, nil, nil)
	for _, field := range reader.FieldDescriptions() {
		out.Columns = append(out.Columns, field.Name)
	}
	for reader.NextRow() {
		row := make([]*string, len(reader.Values()))
		for i, value := range reader.Values() {
			if value != nil {
				row[i] = new(string(value))
			}
		}
		// Escaping can make the answer several times longer than its values.
		encoded, err := json.Marshal(row)
		if err != nil {
			_, _ = reader.Close()
			return out, err
		}
		if *size += len(encoded) + 1; *size > maxSQLBytes {
			_, _ = reader.Close()
			return out, service.NewInputError("the result is too large, so nothing was saved; select fewer rows or columns")
		}
		out.Rows = append(out.Rows, row)
	}
	tag, err := reader.Close()
	out.Command = tag.String()
	return out, err
}
