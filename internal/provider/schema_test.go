package provider

import (
	"errors"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestValidateJSON_Valid(t *testing.T) {
	schema := []byte(`{
		"type": "object",
		"properties": {
			"status": {"type": "string"},
			"count": {"type": "integer"}
		},
		"required": ["status", "count"],
		"additionalProperties": false
	}`)

	if err := ValidateJSON(schema, []byte(`{"status":"ok","count":3}`)); err != nil {
		t.Fatalf("expected valid payload to pass, got: %v", err)
	}
}

func TestValidateJSON_MissingRequiredField(t *testing.T) {
	schema := []byte(`{
		"type": "object",
		"properties": {
			"status": {"type": "string"},
			"token": {"type": "string"}
		},
		"required": ["status", "token"]
	}`)
	raw := `{"status":"ok"}`

	err := ValidateJSON(schema, []byte(raw))
	if err == nil {
		t.Fatal("expected schema validation error, got nil")
	}
	if !errors.Is(err, ErrSchemaValidation) {
		t.Fatalf("expected errors.Is(err, ErrSchemaValidation), got: %v", err)
	}
	var sve *SchemaValidationError
	if !errors.As(err, &sve) {
		t.Fatalf("expected *SchemaValidationError, got %T", err)
	}
	if sve.RawOutput != raw {
		t.Fatalf("RawOutput = %q, want %q", sve.RawOutput, raw)
	}
	if sve.Cause == nil {
		t.Fatal("expected non-nil Cause")
	}
}

func TestValidateJSON_WrongType(t *testing.T) {
	schema := []byte(`{
		"type": "object",
		"properties": {
			"count": {"type": "integer"}
		},
		"required": ["count"]
	}`)
	raw := `{"count":"not-an-int"}`

	err := ValidateJSON(schema, []byte(raw))
	if !errors.Is(err, ErrSchemaValidation) {
		t.Fatalf("expected ErrSchemaValidation, got: %v", err)
	}
	var sve *SchemaValidationError
	if !errors.As(err, &sve) || sve.RawOutput != raw {
		t.Fatalf("expected *SchemaValidationError with RawOutput %q, got %#v", raw, sve)
	}
}

func TestValidateJSON_InvalidJSON(t *testing.T) {
	schema := []byte(`{"type":"object"}`)
	raw := `{"unterminated":`

	err := ValidateJSON(schema, []byte(raw))
	if !errors.Is(err, ErrSchemaValidation) {
		t.Fatalf("expected ErrSchemaValidation, got: %v", err)
	}
	var sve *SchemaValidationError
	if !errors.As(err, &sve) || sve.RawOutput != raw {
		t.Fatalf("expected *SchemaValidationError with RawOutput %q, got %#v", raw, sve)
	}
}

func TestValidateJSON_InvalidSchema(t *testing.T) {
	err := ValidateJSON([]byte(`{not valid json`), []byte(`{}`))
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected secerr.ErrValidation for invalid schema, got: %v", err)
	}
}
