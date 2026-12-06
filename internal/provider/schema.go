package provider

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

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
