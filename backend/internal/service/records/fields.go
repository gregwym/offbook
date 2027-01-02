package records

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Field is a value an edit may set, clear with null, or leave out.
type Field[T any] struct {
	Set   bool
	Value *T
}

// Cleared reports an explicit null.
func (f Field[T]) Cleared() bool { return f.Set && f.Value == nil }

// Or returns the value, or the given default when it was left out or cleared.
func (f Field[T]) Or(fallback T) T {
	if f.Value == nil {
		return fallback
	}
	return *f.Value
}

func (f *Field[T]) set(raw json.RawMessage) error {
	f.Set = true
	if string(raw) == "null" {
		return nil
	}
	f.Value = new(T)
	return strict(raw, f.Value)
}

func (f *Field[T]) kind() string { return kindOf(reflect.TypeFor[T]()) }

// settable is what decode and describe need from any Field.
type settable interface {
	set(json.RawMessage) error
	kind() string
}

// Amount is an exact decimal written as a JSON string.
type Amount struct{ decimal.Decimal }

func (a *Amount) UnmarshalJSON(raw []byte) (err error) {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return fmt.Errorf("must be %s", kindOf(reflect.TypeFor[Amount]()))
	}
	if a.Decimal, err = model.ParseLedgerAmount(text); err != nil {
		return fmt.Errorf("must be %s", kindOf(reflect.TypeFor[Amount]()))
	}
	return nil
}

// Date is a calendar day.
type Date struct{ time.Time }

func (d *Date) UnmarshalJSON(raw []byte) (err error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if d.Time, err = time.Parse(time.DateOnly, text); err == nil {
			return nil
		}
	}
	return fmt.Errorf("must be %s", kindOf(reflect.TypeFor[Date]()))
}

func kindOf(t reflect.Type) string {
	switch t {
	case reflect.TypeFor[Amount]():
		return "a decimal string such as \"-12.50\""
	case reflect.TypeFor[Date]():
		return "a date as YYYY-MM-DD"
	}
	switch t.Kind() {
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int64:
		return "a whole number"
	case reflect.Slice:
		return "a list; each item is " + kindOf(t.Elem())
	case reflect.Struct:
		parts := make([]string, 0, t.NumField())
		for i := range t.NumField() {
			f := t.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag == "-" {
				continue
			}
			if f.Type.Kind() == reflect.Pointer {
				f.Type = f.Type.Elem()
			}
			parts = append(parts, tag+" ("+kindOf(f.Type)+")")
		}
		return "an object with " + strings.Join(parts, ", ")
	}
	return t.String()
}

// FieldDoc explains one field to a client.
type FieldDoc struct {
	Name     string   `json:"name"`
	Value    string   `json:"value"`
	Use      []string `json:"use"`
	Required bool     `json:"required_on_create,omitempty"`
	Null     bool     `json:"null_clears,omitempty"`
	About    string   `json:"about,omitempty"`
}

// tagged reads a field's `use` tag: the actions that accept it, "required" for
// create, and "null" when null clears it. The default is create and update.
func tagged(f reflect.StructField, value settable) FieldDoc {
	doc := FieldDoc{Name: f.Tag.Get("json"), Value: value.kind(), About: f.Tag.Get("about")}
	for _, word := range strings.Fields(f.Tag.Get("use")) {
		switch word {
		case "required":
			doc.Required = true
		case "null":
			doc.Null = true
		default:
			doc.Use = append(doc.Use, word)
		}
	}
	if doc.Use == nil {
		doc.Use = []string{"create", "update"}
	}
	return doc
}

func fieldDocs[F any]() []FieldDoc {
	var value F
	return each(&value, func(doc FieldDoc, _ settable) error { return nil })
}

// each visits the fields of a table's field struct in order.
func each[F any](value *F, visit func(FieldDoc, settable) error) []FieldDoc {
	v := reflect.ValueOf(value).Elem()
	docs := make([]FieldDoc, 0, v.NumField())
	for i := range v.NumField() {
		field := v.Field(i).Addr().Interface().(settable)
		doc := tagged(v.Type().Field(i), field)
		docs = append(docs, doc)
		if visit(doc, field) != nil {
			break
		}
	}
	return docs
}

// decode reads an edit's fields and reports the first problem by field name.
func decode[F any](raw json.RawMessage, action string) (F, error) {
	var out F
	given := map[string]json.RawMessage{}
	if len(raw) > 0 && json.Unmarshal(raw, &given) != nil {
		return out, service.NewInputError("fields must be an object")
	}
	var problem error
	fail := func(format string, args ...any) error {
		problem = service.NewInputError(format, args...)
		return problem
	}
	docs := each(&out, func(doc FieldDoc, field settable) error {
		value, ok := given[doc.Name]
		delete(given, doc.Name)
		switch {
		case !ok && action == "create" && doc.Required:
			return fail("%s is required: %s", doc.Name, doc.Value)
		case !ok:
			return nil
		case !slices.Contains(doc.Use, action):
			return fail("%s cannot be used with %s", doc.Name, action)
		case string(value) == "null" && !doc.Null:
			return fail("%s cannot be null", doc.Name)
		}
		if field.set(value) != nil {
			return fail("%s must be %s", doc.Name, doc.Value)
		}
		return nil
	})
	if problem != nil {
		return out, problem
	}
	for name := range given {
		names := make([]string, 0, len(docs))
		for _, doc := range docs {
			if slices.Contains(doc.Use, action) {
				names = append(names, doc.Name)
			}
		}
		return out, service.NewInputError("unknown field %s; %s accepts: %s", name, action, strings.Join(names, ", "))
	}
	return out, nil
}

func strict(raw json.RawMessage, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}
