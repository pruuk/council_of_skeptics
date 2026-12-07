package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ExtractJSONPayload extracts a JSON payload from raw model text.
// If the trimmed text is already valid JSON, it is returned untouched so JSON
// string values containing inner triple backticks are never corrupted.
// Otherwise it attempts to unwrap a single markdown code fence (```json,
// ```JSON, or untagged ```, handling LF and CRLF and optional leading/trailing
// prose) and falls back to the trimmed text if no valid fenced JSON is found.
func ExtractJSONPayload(text string) []byte {
	trimmed := bytes.TrimSpace([]byte(text))
	if len(trimmed) == 0 || json.Valid(trimmed) {
		return trimmed
	}

	normalized := strings.ReplaceAll(string(trimmed), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	start := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "```") {
			continue
		}
		tag := strings.TrimSpace(t[3:])
		if tag == "" || strings.EqualFold(tag, "json") {
			start = i
			break
		}
	}
	if start < 0 {
		return trimmed
	}

	end := -1
	for i := len(lines) - 1; i > start; i-- {
		if strings.TrimSpace(lines[i]) == "```" {
			end = i
			break
		}
	}
	if end < 0 {
		return trimmed
	}

	candidate := bytes.TrimSpace([]byte(strings.Join(lines[start+1:end], "\n")))
	if len(candidate) > 0 && json.Valid(candidate) {
		return candidate
	}
	return trimmed
}

// ValidateJSON validates payload against schemaBytes using JSON Schema (v6).
// An invalid schema returns secerr.ErrValidation. Invalid JSON or a schema
// violation in payload returns *SchemaValidationError (matching
// errors.Is(err, ErrSchemaValidation)) carrying the full RawOutput.
func ValidateJSON(schemaBytes, payload []byte) error {
	schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaBytes))
	if err != nil {
		return fmt.Errorf("%w: invalid JSON schema: %v", secerr.ErrValidation, err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("schema.json", schemaDoc); err != nil {
		return fmt.Errorf("%w: invalid JSON schema resource: %v", secerr.ErrValidation, err)
	}
	sch, err := compiler.Compile("schema.json")
	if err != nil {
		return fmt.Errorf("%w: compile JSON schema: %v", secerr.ErrValidation, err)
	}

	raw := string(payload)
	if !json.Valid(payload) {
		return &SchemaValidationError{
			RawOutput: raw,
			Cause:     fmt.Errorf("payload is not valid JSON"),
		}
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return &SchemaValidationError{
			RawOutput: raw,
			Cause:     fmt.Errorf("decode payload JSON: %w", err),
		}
	}
	if err := sch.Validate(doc); err != nil {
		return &SchemaValidationError{
			RawOutput: raw,
			Cause:     err,
		}
	}
	return nil
}
