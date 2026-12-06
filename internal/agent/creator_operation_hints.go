package agent

import (
	"regexp"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

type operationHint struct {
	reason string
	field  string
}

var (
	operationFieldPrefix = regexp.MustCompile(`^field "([a-zA-Z]+)": `)
	operationRequired    = regexp.MustCompile(`(?:^|: )field "([a-zA-Z]+)" is required$`)
	operationNull        = regexp.MustCompile(`(?:^|: )field "([a-zA-Z]+)" must not be null$`)
	operationDisallowed  = regexp.MustCompile(`^field "([a-zA-Z]+)" is not allowed for [a-z_]+$`)
	operationLogHint     = regexp.MustCompile(` invalid_input at operations\[([0-9]{1,2})\](?:\.[a-zA-Z.]+)? \(reason=([a-z_]+),field=([a-zA-Z]+)\);`)
)

// safeOperationHint classifies decoder messages without forwarding them.
// The only field names it can return are fixed words of the work schema.
func safeOperationHint(detail work.FieldError) operationHint {
	if detail.Code != work.CodeInvalidInput {
		return operationHint{}
	}
	message := detail.Message
	field := "none"
	if prefix := operationFieldPrefix.FindStringSubmatch(message); len(prefix) != 0 {
		field = knownOperationField(prefix[1])
	}
	switch {
	case operationRequired.MatchString(message):
		return operationHint{"missing_field", knownOperationField(operationRequired.FindStringSubmatch(message)[1])}
	case operationNull.MatchString(message):
		return operationHint{"null_field", knownOperationField(operationNull.FindStringSubmatch(message)[1])}
	case operationDisallowed.MatchString(message):
		return operationHint{"disallowed_field", knownOperationField(operationDisallowed.FindStringSubmatch(message)[1])}
	case strings.HasPrefix(message, "unknown field ") || strings.Contains(message, ": unknown field "):
		return operationHint{"unknown_field", field}
	case strings.HasPrefix(message, "unknown operation "):
		return operationHint{"unknown_operation", "op"}
	case strings.Contains(message, " is not a valid ID:"):
		_, tail, _ := strings.Cut(detail.Path, ".")
		return operationHint{"invalid_id", knownOperationField(tail)}
	case strings.Contains(message, "cannot unmarshal"):
		return operationHint{"wrong_type", field}
	case strings.HasSuffix(message, "value must be a JSON object"):
		return operationHint{"expected_object", field}
	default:
		return operationHint{}
	}
}

func knownOperationField(field string) string {
	switch field {
	case "id", "op", "pageId", "elementId", "characterId", "actionId", "assetId", "title",
		"character", "name", "persona", "avatarAssetId", "opening", "layout", "page", "element",
		"action", "effects", "kind", "label", "text", "rect", "variable", "value", "entry",
		"asset", "catalogId", "aspectRatio", "enabled", "keywords", "conditions", "backgroundAssetId":
		return field
	default:
		return "none"
	}
}

func operationDiagnosticSuffix(message string) string {
	var suffix strings.Builder
	for _, match := range operationLogHint.FindAllStringSubmatch(message, 3) {
		switch match[2] {
		case "missing_field", "null_field", "disallowed_field", "unknown_field", "unknown_operation", "invalid_id", "wrong_type", "expected_object":
			suffix.WriteString(":op")
			suffix.WriteString(match[1])
			suffix.WriteByte('.')
			suffix.WriteString(match[2])
			suffix.WriteByte('.')
			suffix.WriteString(knownOperationField(match[3]))
		}
	}
	return suffix.String()
}
