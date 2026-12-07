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

func TestExtractJSONPayload(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain_json",
			in:   `  {"status":"ok","count":2}  `,
			want: `{"status":"ok","count":2}`,
		},
		{
			name: "plain_json_with_inner_triple_backticks_preserved",
			in:   "{\"snippet\":\"```go\\nfmt.Println(\\\"hi\\\")\\n```\",\"ok\":true}",
			want: "{\"snippet\":\"```go\\nfmt.Println(\\\"hi\\\")\\n```\",\"ok\":true}",
		},
		{
			name: "lowercase_json_fence",
			in:   "```json\n{\"status\":\"ok\"}\n```",
			want: `{"status":"ok"}`,
		},
		{
			name: "uppercase_JSON_fence",
			in:   "```JSON\n{\"status\":\"ok\"}\n```",
			want: `{"status":"ok"}`,
		},
		{
			name: "untagged_fence",
			in:   "```\n{\"status\":\"ok\"}\n```",
			want: `{"status":"ok"}`,
		},
		{
			name: "crlf_fence",
			in:   "```json\r\n{\"status\":\"ok\"}\r\n```\r\n",
			want: `{"status":"ok"}`,
		},
		{
			name: "prose_around_single_fenced_json",
			in:   "Here is the structured output:\n\n```json\n{\"status\":\"ok\",\"items\":[1,2]}\n```\n\nLet me know if you need more details.",
			want: `{"status":"ok","items":[1,2]}`,
		},
		{
			name: "invalid_text_fallback",
			in:   "  not valid json at all  ",
			want: "not valid json at all",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(ExtractJSONPayload(tc.in))
			if got != tc.want {
				t.Fatalf("ExtractJSONPayload(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}
