package macros

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// TreeContains reports whether a UI tree holds text. The tree is what
// perekat's accessibility service sends (JSON) or what uiautomator dumps
// (XML); the match is a case-insensitive substring over the text the tree
// shows, never over raw markup or attribute names.
func TreeContains(tree []byte, text string) bool {
	needle := strings.ToLower(strings.TrimSpace(text))
	if needle == "" {
		return false
	}
	trimmed := bytes.TrimSpace(tree)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"' {
		var v any
		if err := json.Unmarshal(trimmed, &v); err == nil {
			// An adb device's tree is the XML dump as a JSON string.
			if inner, ok := v.(string); ok {
				return TreeContains([]byte(inner), text)
			}
			return jsonContains(v, needle)
		}
	}
	if trimmed[0] == '<' {
		if found, ok := xmlContains(trimmed, needle); ok {
			return found
		}
	}
	return strings.Contains(strings.ToLower(string(tree)), needle)
}

// jsonContains walks a decoded JSON tree and looks at string values only: a
// key named "text" is structure, the text a person sees is a value.
func jsonContains(v any, needle string) bool {
	switch value := v.(type) {
	case string:
		return strings.Contains(strings.ToLower(value), needle)
	case []any:
		for _, item := range value {
			if jsonContains(item, needle) {
				return true
			}
		}
	case map[string]any:
		for _, item := range value {
			if jsonContains(item, needle) {
				return true
			}
		}
	}
	return false
}

// xmlContains reads an XML tree and matches attribute values and character
// data. ok is false when the input is not well-formed XML.
func xmlContains(tree []byte, needle string) (found, ok bool) {
	dec := xml.NewDecoder(bytes.NewReader(tree))
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return false, true
			}
			return false, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			for _, attr := range t.Attr {
				if strings.Contains(strings.ToLower(attr.Value), needle) {
					return true, true
				}
			}
		case xml.CharData:
			if strings.Contains(strings.ToLower(string(t)), needle) {
				return true, true
			}
		}
	}
}
