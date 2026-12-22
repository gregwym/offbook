package mcpserver

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/gregwym/offbook/backend/internal/service"
)

// ID is a record ID.
type ID int64

// Day is a calendar day; the zero value means none was given.
type Day struct{ time.Time }

func (d *Day) UnmarshalJSON(raw []byte) (err error) {
	if string(raw) == "null" {
		return nil
	}
	var text string
	if err = json.Unmarshal(raw, &text); err == nil {
		d.Time, err = time.Parse(time.DateOnly, text)
	}
	if err != nil {
		return fmt.Errorf("%s is not a date as YYYY-MM-DD", raw)
	}
	return nil
}

// Page selects part of a list.
type Page struct {
	Limit  int `json:"limit,omitempty" jsonschema:"Rows per page, up to 200. The default is 50."`
	Offset int `json:"offset,omitempty" jsonschema:"Rows to skip."`
}

// Size is the number of rows to return.
func (p Page) Size() int {
	if p.Limit <= 0 {
		return 50
	}
	return min(p.Limit, 200)
}

// Skip is the number of rows to pass over.
func (p Page) Skip() int { return max(p.Offset, 0) }

var valueSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[ID]():              {Type: "integer", Minimum: new(1.0)},
	reflect.TypeFor[Day]():             {Type: "string", Format: "date"},
	reflect.TypeFor[json.RawMessage](): {Type: "object"},
}

// Input reads arguments into I and rejects anything I does not describe, so a
// misspelled filter is an error and not a wider result.
type Input[I any] struct{ rules *jsonschema.Resolved }

// NewInput panics on a type that has no JSON schema; that is a coding error
// and shows at startup.
func NewInput[I any]() Input[I] {
	schema, err := jsonschema.For[I](&jsonschema.ForOptions{TypeSchemas: valueSchemas})
	if err != nil {
		panic(err)
	}
	rules, err := schema.Resolve(nil)
	if err != nil {
		panic(err)
	}
	return Input[I]{rules}
}

func (in Input[I]) Schema() *jsonschema.Schema { return in.rules.Schema() }

func (in Input[I]) Decode(raw json.RawMessage) (I, error) {
	var out I
	value := map[string]any{}
	if len(raw) > 0 && json.Unmarshal(raw, &value) != nil {
		return out, service.NewInputError("the input is not a JSON object")
	}
	// Some clients send null for what they leave out.
	maps.DeleteFunc(value, func(_ string, v any) bool { return v == nil })
	if err := in.rules.Validate(value); err != nil {
		return out, service.NewInputError("invalid input: %s", strings.TrimPrefix(err.Error(), "validating root: "))
	}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, service.NewInputError("invalid input: %s", err)
	}
	return out, nil
}
