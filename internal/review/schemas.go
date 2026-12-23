package review

import (
	"bytes"
	"encoding/json"
)

var (
	stage2SchemaMinified []byte
	stage3SchemaMinified []byte
	stage4SchemaMinified []byte
)

func init() {
	stage2SchemaMinified = mustCompactSchema(rawStage2Schema)
	stage3SchemaMinified = mustCompactSchema(rawStage3Schema)
	stage4SchemaMinified = mustCompactSchema(rawStage4Schema)
}

func mustCompactSchema(raw string) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(raw)); err != nil {
		panic("review: invalid embedded JSON schema: " + err.Error())
	}
	return buf.Bytes()
}

// Stage2Schema returns the minified portable JSON Schema for Stage 2 reviewer output.
// no_findings_rationale intentionally omits minLength so no_findings: false with ""
// passes schema validation; ValidateStage2 enforces non-empty rationale when no_findings is true.
func Stage2Schema() []byte {
	return append([]byte(nil), stage2SchemaMinified...)
}

// Stage3Schema returns the minified portable JSON Schema for Stage 3 challenge output.
// challenges is validated strictly; new_findings is intentionally permissive and optional
// so ValidateStage3 owns partial-failure-safe per-item filtering and capping without
// discarding valid challenges.
func Stage3Schema() []byte {
	return append([]byte(nil), stage3SchemaMinified...)
}

// Stage4Schema returns the minified portable JSON Schema for Stage 4 adjudicator output.
// observations uses a distinct item schema omitting minLength on failure_scenario so
// informational design observations may leave failure_scenario empty ("").
func Stage4Schema() []byte {
	return append([]byte(nil), stage4SchemaMinified...)
}

const rawStage2Schema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["no_findings", "no_findings_rationale", "findings"],
  "properties": {
    "no_findings": {"type": "boolean"},
    "no_findings_rationale": {"type": "string"},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "finding",
          "location",
          "severity",
          "category",
          "evidence",
          "failure_scenario",
          "impact",
          "recommendation",
          "confidence",
          "evidence_basis",
          "verification_hint"
        ],
        "properties": {
          "finding": {"type": "string", "minLength": 1},
          "location": {"type": "string", "minLength": 1},
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"]},
          "category": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "failure_scenario": {"type": "string", "minLength": 1},
          "impact": {"type": "string", "minLength": 1},
          "recommendation": {"type": "string", "minLength": 1},
          "confidence": {"type": "string", "enum": ["high", "medium", "low"]},
          "evidence_basis": {"type": "string", "enum": ["verified_source", "target_text_only"]},
          "verification_hint": {"type": "string", "minLength": 1}
        }
      }
    },
    "task_question_checks": {
      "type": "array",
      "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["question", "status", "note"],
        "properties": {
          "question": {"type": "string", "minLength": 1, "maxLength": 500},
          "status": {"type": "string", "enum": ["defect_found", "verified_clean", "blocked_unstaged"]},
          "note": {"type": "string", "minLength": 1, "maxLength": 500}
        }
      }
    }
  }
}`

const rawStage3Schema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["challenges"],
  "properties": {
    "challenges": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "target_finding_id",
          "stance",
          "argument",
          "evidence",
          "related_finding_ids"
        ],
        "properties": {
          "target_finding_id": {"type": "string", "minLength": 1},
          "stance": {"type": "string", "enum": ["support", "challenge", "extend", "shared_root_cause"]},
          "argument": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "related_finding_ids": {
            "type": "array",
            "items": {"type": "string", "minLength": 1}
          }
        }
      }
    },
    "new_findings": {
      "type": "array",
      "items": {"type": "object"}
    }
  }
}`

const rawStage4Schema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["findings", "concerns", "observations", "dismissed", "coverage_audit"],
  "properties": {
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "title",
          "finding",
          "location",
          "severity",
          "category",
          "evidence",
          "failure_scenario",
          "impact",
          "recommendation",
          "confidence",
          "evidence_basis",
          "verification_hint",
          "source_finding_ids",
          "adjudication_rationale"
        ],
        "properties": {
          "title": {"type": "string", "minLength": 1},
          "finding": {"type": "string", "minLength": 1},
          "location": {"type": "string", "minLength": 1},
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"]},
          "category": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "failure_scenario": {"type": "string", "minLength": 1},
          "impact": {"type": "string", "minLength": 1},
          "recommendation": {"type": "string", "minLength": 1},
          "confidence": {"type": "string", "enum": ["high", "medium", "low"]},
          "evidence_basis": {"type": "string", "enum": ["verified_source", "target_text_only"]},
          "verification_hint": {"type": "string", "minLength": 1},
          "source_finding_ids": {
            "type": "array",
            "items": {"type": "string", "minLength": 1}
          },
          "adjudication_rationale": {"type": "string", "minLength": 1}
        }
      }
    },
    "concerns": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "title",
          "finding",
          "location",
          "severity",
          "category",
          "evidence",
          "failure_scenario",
          "impact",
          "recommendation",
          "confidence",
          "evidence_basis",
          "verification_hint",
          "source_finding_ids",
          "adjudication_rationale"
        ],
        "properties": {
          "title": {"type": "string", "minLength": 1},
          "finding": {"type": "string", "minLength": 1},
          "location": {"type": "string", "minLength": 1},
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"]},
          "category": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "failure_scenario": {"type": "string", "minLength": 1},
          "impact": {"type": "string", "minLength": 1},
          "recommendation": {"type": "string", "minLength": 1},
          "confidence": {"type": "string", "enum": ["high", "medium", "low"]},
          "evidence_basis": {"type": "string", "enum": ["verified_source", "target_text_only"]},
          "verification_hint": {"type": "string", "minLength": 1},
          "source_finding_ids": {
            "type": "array",
            "items": {"type": "string", "minLength": 1}
          },
          "adjudication_rationale": {"type": "string", "minLength": 1}
        }
      }
    },
    "observations": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "title",
          "finding",
          "location",
          "severity",
          "category",
          "evidence",
          "failure_scenario",
          "impact",
          "recommendation",
          "confidence",
          "evidence_basis",
          "verification_hint",
          "source_finding_ids",
          "adjudication_rationale"
        ],
        "properties": {
          "title": {"type": "string", "minLength": 1},
          "finding": {"type": "string", "minLength": 1},
          "location": {"type": "string", "minLength": 1},
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"]},
          "category": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "failure_scenario": {"type": "string"},
          "impact": {"type": "string", "minLength": 1},
          "recommendation": {"type": "string", "minLength": 1},
          "confidence": {"type": "string", "enum": ["high", "medium", "low"]},
          "evidence_basis": {"type": "string", "enum": ["verified_source", "target_text_only"]},
          "verification_hint": {"type": "string", "minLength": 1},
          "source_finding_ids": {
            "type": "array",
            "items": {"type": "string", "minLength": 1}
          },
          "adjudication_rationale": {"type": "string", "minLength": 1}
        }
      }
    },
    "dismissed": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["source_finding_ids", "reason"],
        "properties": {
          "source_finding_ids": {
            "type": "array",
            "items": {"type": "string", "minLength": 1}
          },
          "reason": {"type": "string", "minLength": 1}
        }
      }
    },
    "coverage_audit": {
      "type": "object",
      "additionalProperties": false,
      "required": ["overall_assessment", "charter_coverage", "blind_spots", "recommended_followups"],
      "properties": {
        "overall_assessment": {"type": "string", "minLength": 1},
        "charter_coverage": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["charter_id", "status", "notes"],
            "properties": {
              "charter_id": {"type": "string", "minLength": 1},
              "status": {"type": "string", "enum": ["covered", "partial", "gap", "unrepairable"]},
              "notes": {"type": "string", "minLength": 1}
            }
          }
        },
        "blind_spots": {
          "type": "array",
          "items": {"type": "string", "minLength": 1}
        },
        "recommended_followups": {
          "type": "array",
          "items": {"type": "string", "minLength": 1}
        },
        "unanswered_task_questions": {
          "type": "array",
          "maxItems": 20,
          "items": {"type": "string", "minLength": 1, "maxLength": 500}
        }
      }
    }
  }
}`
