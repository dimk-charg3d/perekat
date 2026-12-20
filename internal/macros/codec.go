package macros

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Format is how a macro document is written.
type Format string

// The formats a macro can be exported and imported as.
const (
	FormatJSON Format = "json"
	FormatYAML Format = "yaml"
)

// ParseFormat reads a macro in the named format and validates it.
func ParseFormat(data []byte, format Format) (Macro, error) {
	switch format {
	case FormatJSON:
		var m Macro
		if err := json.Unmarshal(data, &m); err != nil {
			return Macro{}, fmt.Errorf("json: %w", err)
		}
		if err := m.Validate(); err != nil {
			return Macro{}, err
		}
		return m, nil
	case FormatYAML:
		return DecodeYAML(data)
	default:
		return Macro{}, fmt.Errorf("unknown format %q (want json or yaml)", format)
	}
}

// DetectFormat guesses the format from the first meaningful byte: a document
// that starts with "{" is JSON, everything else is read as YAML.
func DetectFormat(data []byte) Format {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return FormatJSON
	}
	return FormatYAML
}

// Parse reads a macro, detecting JSON or YAML.
func Parse(data []byte) (Macro, error) {
	return ParseFormat(data, DetectFormat(data))
}

// Marshal writes a macro in the named format.
func Marshal(m Macro, format Format) ([]byte, error) {
	switch format {
	case FormatJSON:
		if err := m.Validate(); err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(data, '\n'), nil
	case FormatYAML:
		return EncodeYAML(m)
	default:
		return nil, fmt.Errorf("unknown format %q (want json or yaml)", format)
	}
}

// ParseFormatName reads "json", "yaml"/"yml" or "auto" (empty is auto).
func ParseFormatName(name string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "auto":
		return "", nil
	case "json":
		return FormatJSON, nil
	case "yaml", "yml":
		return FormatYAML, nil
	}
	return "", fmt.Errorf("unknown format %q (want json, yaml or auto)", name)
}

// ErrNoMacro says that a name does not resolve to a stored macro.
var ErrNoMacro = errors.New("no such macro")
