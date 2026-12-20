package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Masked is what a masked export puts in place of a secret value. Import
// treats it as "keep what is already there", so a masked file never wipes a
// real secret.
const Masked = "[redacted]"

// Config is one JSON configuration file as a tree of values. It is the raw
// counterpart of Store: no namespace has to be registered to read, compare,
// export or import a file, and a value this build does not know is kept as it
// is.
type Config map[string]any

// ParseConfig decodes data, which must be a JSON object. Numbers keep their
// original text, so a large id does not lose digits through float64.
func ParseConfig(data []byte) (Config, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	var extra any
	switch err := dec.Decode(&extra); {
	case err == nil:
		return nil, errors.New("not valid JSON: more than one value")
	case !errors.Is(err, io.EOF):
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the document must be a JSON object, got %s", TypeOf(raw))
	}
	return Config(obj), nil
}

// LoadConfig reads a configuration file. A missing file is an empty
// configuration, the same way Open treats it.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Marshal renders the configuration as indented JSON with a final newline.
func (c Config) Marshal() ([]byte, error) {
	data, err := json.MarshalIndent(map[string]any(c), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Save writes the configuration atomically with 0600, like the settings
// store does.
func (c Config) Save(path string) error {
	data, err := c.Marshal()
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

// Clone returns a deep copy that shares nothing with c.
func (c Config) Clone() Config {
	return Config(cloneValue(map[string]any(c)).(map[string]any))
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneValue(val)
		}
		return out
	default:
		return v
	}
}

// secretWords are the parts of a key that make its value a secret. Keys are
// compared after removing separators and lowering, so "api_key", "apiKey" and
// "API-KEY" are one word.
var secretWords = []string{
	"password", "passwd", "secret", "token", "apikey", "authorization",
	"credential", "privatekey", "bearer", "cookie", "sessionkey",
}

// notSecretEndings keep counters and limits that merely mention a secret word
// from being masked: "tokenCount" is a number, not a token.
var notSecretEndings = []string{"count", "limit", "seconds", "enabled", "expiresat", "expiry"}

// IsSecretKey reports whether a key's value should be masked in an export.
func IsSecretKey(key string) bool {
	k := strings.ToLower(key)
	k = strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(k)
	for _, end := range notSecretEndings {
		if strings.HasSuffix(k, end) {
			return false
		}
	}
	for _, word := range secretWords {
		if strings.Contains(k, word) {
			return true
		}
	}
	return false
}

// Masked returns a copy with every value under a secret-looking key replaced
// by Masked. Structure and non-secret values are unchanged.
func (c Config) Masked() Config {
	return Config(maskValue(map[string]any(c)).(map[string]any))
}

func maskValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if IsSecretKey(k) {
				out[k] = Masked
				continue
			}
			out[k] = maskValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = maskValue(val)
		}
		return out
	default:
		return v
	}
}

// MergeReport says what an import did: the paths it set, the masked paths it
// left alone because the file already had a value there, and the masked paths
// it did not write because there was nothing to keep.
type MergeReport struct {
	Set     []string `json:"set,omitempty"`
	Kept    []string `json:"kept,omitempty"`
	Dropped []string `json:"dropped,omitempty"`
}

// Merge copies src into c, keeping every key src does not mention. Maps are
// merged key by key and other values replace. A Masked value is never written
// over a real one.
func (c Config) Merge(src Config) MergeReport {
	return c.merge(src, true)
}

// merge is Merge with control over masked values: keepMasked false writes the
// placeholder over the target.
func (c Config) merge(src Config, keepMasked bool) MergeReport {
	var report MergeReport
	mergeMap(map[string]any(c), map[string]any(src), "", keepMasked, &report)
	sort.Strings(report.Set)
	sort.Strings(report.Kept)
	sort.Strings(report.Dropped)
	return report
}

func mergeMap(dst, src map[string]any, prefix string, keepMasked bool, report *MergeReport) {
	for k, sv := range src {
		path := joinPath(prefix, k)
		if sv == Masked {
			if !keepMasked {
				dst[k] = Masked
				report.Set = append(report.Set, path)
				continue
			}
			if _, ok := dst[k]; ok {
				report.Kept = append(report.Kept, path)
			} else {
				report.Dropped = append(report.Dropped, path)
			}
			continue
		}
		if sm, ok := sv.(map[string]any); ok {
			dm, ok := dst[k].(map[string]any)
			if !ok {
				dm = map[string]any{}
				dst[k] = dm
			}
			mergeMap(dm, sm, path, keepMasked, report)
			continue
		}
		dst[k] = cloneValue(sv)
		report.Set = append(report.Set, path)
	}
}

// ImportOptions decides how Import treats the target.
type ImportOptions struct {
	// Replace drops every target key the imported file does not mention.
	// Masked imported values still keep the target's real value.
	Replace bool
	// DropMasked writes Masked over the target instead of keeping its value.
	DropMasked bool
}

// Import merges src into c according to opts and returns the result and what
// happened.
func (c Config) Import(src Config, opts ImportOptions) (Config, MergeReport) {
	if !opts.Replace {
		target := c.Clone()
		return target, target.merge(src, !opts.DropMasked)
	}
	result := src.Clone()
	var report MergeReport
	if !opts.DropMasked {
		restoreMasked(map[string]any(result), map[string]any(c), "", &report)
	}
	report.Set = sortedLeafPaths(result)
	return result, report
}

// restoreMasked copies a target value into every place the import masked.
func restoreMasked(dst, old map[string]any, prefix string, report *MergeReport) {
	for k, dv := range dst {
		path := joinPath(prefix, k)
		if dv == Masked {
			if ov, ok := old[k]; ok {
				dst[k] = cloneValue(ov)
				report.Kept = append(report.Kept, path)
				continue
			}
			delete(dst, k)
			report.Dropped = append(report.Dropped, path)
			continue
		}
		dm, ok := dv.(map[string]any)
		if !ok {
			continue
		}
		om, _ := old[k].(map[string]any)
		restoreMasked(dm, om, path, report)
	}
	sort.Strings(report.Kept)
	sort.Strings(report.Dropped)
}

// Change is one difference between two configurations.
type Change struct {
	Path string `json:"path"`
	// Kind is "added", "removed" or "changed".
	Kind string `json:"kind"`
	Old  any    `json:"old,omitempty"`
	New  any    `json:"new,omitempty"`
}

// Diff compares two configurations leaf by leaf. Maps are walked, arrays and
// scalar values are compared as a whole.
func (c Config) Diff(other Config) []Change {
	old := map[string]any{}
	new := map[string]any{}
	flatten("", map[string]any(c), old)
	flatten("", map[string]any(other), new)
	paths := make([]string, 0, len(old)+len(new))
	seen := map[string]bool{}
	for path := range old {
		paths = append(paths, path)
		seen[path] = true
	}
	for path := range new {
		if !seen[path] {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)

	changes := make([]Change, 0, len(paths))
	for _, path := range paths {
		ov, okOld := old[path]
		nv, okNew := new[path]
		switch {
		case !okOld:
			changes = append(changes, Change{Path: path, Kind: "added", New: nv})
		case !okNew:
			changes = append(changes, Change{Path: path, Kind: "removed", Old: ov})
		case canonical(ov) != canonical(nv):
			changes = append(changes, Change{Path: path, Kind: "changed", Old: ov, New: nv})
		}
	}
	return changes
}

// MaskedDiff is Diff with secret values hidden.
func (c Config) MaskedDiff(other Config) []Change {
	changes := c.Diff(other)
	out := make([]Change, len(changes))
	for i, ch := range changes {
		if IsSecretKey(lastSegment(ch.Path)) {
			ch.Old, ch.New = maskSecret(ch.Old), maskSecret(ch.New)
		}
		out[i] = ch
	}
	return out
}

func maskSecret(v any) any {
	if v == nil {
		return nil
	}
	return Masked
}

// flatten turns nested maps into path to value pairs. An empty map is a leaf.
func flatten(prefix string, m map[string]any, out map[string]any) {
	if len(m) == 0 && prefix != "" {
		out[prefix] = map[string]any{}
		return
	}
	for k, v := range m {
		path := joinPath(prefix, k)
		if child, ok := v.(map[string]any); ok && len(child) > 0 {
			flatten(path, child, out)
			continue
		}
		out[path] = v
	}
}

// sortedLeafPaths lists every leaf path of a configuration, sorted.
func sortedLeafPaths(c Config) []string {
	leaves := map[string]any{}
	flatten("", map[string]any(c), leaves)
	paths := make([]string, 0, len(leaves))
	for path := range leaves {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func canonical(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(data)
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func lastSegment(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// ValueType is the JSON type of a setting.
type ValueType string

const (
	TypeAny    ValueType = ""
	TypeBool   ValueType = "bool"
	TypeString ValueType = "string"
	TypeNumber ValueType = "number"
	TypeObject ValueType = "object"
	TypeArray  ValueType = "array"
	TypeNull   ValueType = "null"
)

// TypeOf names the JSON type of v.
func TypeOf(v any) ValueType {
	switch v.(type) {
	case nil:
		return TypeNull
	case bool:
		return TypeBool
	case string:
		return TypeString
	case json.Number, float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return TypeNumber
	case map[string]any:
		return TypeObject
	case []any:
		return TypeArray
	default:
		return ValueType(fmt.Sprintf("%T", v))
	}
}

// Schema is what Validate checks beyond plain JSON. The zero value checks the
// settings file's own shape: a version this build reads and namespaces that
// look like namespaceRE.
type Schema struct {
	// Settings requires "version" and "modules" and rejects any other
	// top-level key. It is on for modules.json, off for other files.
	Settings bool
	// Namespaces, when not nil, type-checks registered keys. A namespace or
	// key that is not in the map is allowed unless Strict is set.
	Namespaces map[string]map[string]ValueType
	// Strict rejects namespaces and keys outside Namespaces.
	Strict bool
}

// Validate checks a configuration against the settings format and an
// optional registered schema. Errors name the exact path.
func (c Config) Validate(schema Schema) error {
	if c == nil {
		return errors.New("the document is empty")
	}
	for key := range c {
		if key != "version" && key != "modules" && schema.Settings {
			return fmt.Errorf("unknown top-level key %q (want version and modules)", key)
		}
	}
	if raw, ok := c["version"]; ok {
		n, err := integerValue(raw)
		if err != nil {
			return fmt.Errorf("version: %w", err)
		}
		if n < 1 {
			return fmt.Errorf("version: %d is not a valid version", n)
		}
		if n > int64(Version) {
			return fmt.Errorf("version: %d is newer than %d, this build cannot read it", n, Version)
		}
	} else if schema.Settings {
		return errors.New("version: missing")
	}

	rawModules, ok := c["modules"]
	if !ok {
		if schema.Settings {
			return errors.New("modules: missing")
		}
		return nil
	}
	modules, ok := rawModules.(map[string]any)
	if !ok {
		return fmt.Errorf("modules: must be an object, got %s", TypeOf(rawModules))
	}
	for ns, rawModule := range modules {
		if !namespaceRE.MatchString(ns) {
			return fmt.Errorf("modules.%s: %q is not a valid namespace (lowercase letters, digits and dashes, starting with a letter, at most 32)", ns, ns)
		}
		module, ok := rawModule.(map[string]any)
		if !ok {
			return fmt.Errorf("modules.%s: must be an object, got %s", ns, TypeOf(rawModule))
		}
		want, knownNS := schema.Namespaces[ns]
		if schema.Namespaces != nil && !knownNS && schema.Strict {
			return fmt.Errorf("modules.%s: unknown namespace", ns)
		}
		for key, value := range module {
			if key == "" {
				return fmt.Errorf("modules.%s: empty key", ns)
			}
			if schema.Namespaces != nil && !knownNS {
				continue
			}
			wantType, knownKey := want[key]
			if !knownKey {
				if schema.Strict {
					return fmt.Errorf("modules.%s.%s: unknown key", ns, key)
				}
				continue
			}
			if wantType == TypeAny {
				continue
			}
			if got := TypeOf(value); got != wantType {
				return fmt.Errorf("modules.%s.%s: want %s, got %s", ns, key, wantType, got)
			}
		}
	}
	return nil
}

// integerValue reads a whole number from any JSON decoder's representation.
func integerValue(v any) (int64, error) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s is not a whole number", n)
		}
		return i, nil
	case float64:
		if n != float64(int64(n)) {
			return 0, fmt.Errorf("%v is not a whole number", n)
		}
		return int64(n), nil
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	default:
		return 0, fmt.Errorf("want a number, got %s", TypeOf(v))
	}
}

// Schema returns the registered namespaces and key types of the store, for
// Validate of a settings file this daemon knows.
func (s *Store) Schema() Schema {
	s.mu.Lock()
	defer s.mu.Unlock()
	namespaces := make(map[string]map[string]ValueType, len(s.schema))
	for ns, keys := range s.schema {
		types := make(map[string]ValueType, len(keys))
		for key, def := range keys {
			types[key] = TypeOf(def)
		}
		namespaces[ns] = types
	}
	return Schema{Settings: true, Namespaces: namespaces}
}
