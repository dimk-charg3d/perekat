package swarm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/settings"
)

// Namespace is the settings namespace device names live in.
const Namespace = "devices"

const (
	aliasesKey = "aliases"
	tagsKey    = "tags"
)

// namePattern is what an alias or a tag may look like: a short token a person
// can type, never something adb would read as an option.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidateName checks an alias or tag name.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("swarm: %q is not a valid name (letters, digits, dot, dash, underscore; at most 64)", name)
	}
	return nil
}

// Registry keeps device aliases and tags in a settings file. Names are
// matched without case, so "Home" and "home" are one name.
type Registry struct {
	store *settings.Store
}

// OpenRegistry reads the names at path; a missing file is an empty registry.
func OpenRegistry(path string) (*Registry, error) {
	store, err := settings.Open(path)
	if err != nil {
		return nil, err
	}
	if err := store.Register(Namespace, map[string]any{
		aliasesKey: map[string]string{},
		tagsKey:    map[string][]string{},
	}); err != nil {
		return nil, err
	}
	return &Registry{store: store}, nil
}

// normalizeName trims and lowercases a name, as the adb manager does.
func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Aliases returns every alias, name to serial.
func (r *Registry) Aliases() (map[string]string, error) {
	out := map[string]string{}
	if _, err := r.store.Get(Namespace, aliasesKey, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Tags returns every tag with the devices it names.
func (r *Registry) Tags() (map[string][]string, error) {
	out := map[string][]string{}
	if _, err := r.store.Get(Namespace, tagsKey, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetAlias makes name mean serial.
func (r *Registry) SetAlias(name, serial string) error {
	name = normalizeName(name)
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := CheckSerial(strings.TrimSpace(serial)); err != nil {
		return err
	}
	aliases, err := r.Aliases()
	if err != nil {
		return err
	}
	aliases[name] = strings.TrimSpace(serial)
	return r.store.Set(Namespace, aliasesKey, aliases)
}

// RemoveAlias forgets a name. Removing an unknown name is not an error.
func (r *Registry) RemoveAlias(name string) error {
	aliases, err := r.Aliases()
	if err != nil {
		return err
	}
	delete(aliases, normalizeName(name))
	return r.store.Set(Namespace, aliasesKey, aliases)
}

// SetTag makes tag name a list of devices, each an alias, serial, serial
// prefix or model, exactly as -d accepts them.
func (r *Registry) SetTag(tag string, devices []string) error {
	tag = normalizeName(tag)
	if err := ValidateName(tag); err != nil {
		return err
	}
	if len(devices) == 0 {
		return fmt.Errorf("swarm: tag %q needs at least one device", tag)
	}
	clean := make([]string, 0, len(devices))
	for _, d := range devices {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if strings.HasPrefix(d, "-") || strings.ContainsAny(d, "\x00\n\r") || len(d) > 128 {
			return fmt.Errorf("swarm: %q is not a device name", d)
		}
		clean = append(clean, d)
	}
	if len(clean) == 0 {
		return fmt.Errorf("swarm: tag %q needs at least one device", tag)
	}
	tags, err := r.Tags()
	if err != nil {
		return err
	}
	tags[tag] = clean
	return r.store.Set(Namespace, tagsKey, tags)
}

// RemoveTag forgets a tag.
func (r *Registry) RemoveTag(tag string) error {
	tags, err := r.Tags()
	if err != nil {
		return err
	}
	delete(tags, normalizeName(tag))
	return r.store.Set(Namespace, tagsKey, tags)
}

// AliasFor returns the first alias of a serial, sorted, or "".
func (r *Registry) AliasFor(serial string) string {
	aliases, err := r.Aliases()
	if err != nil {
		return ""
	}
	var names []string
	for name, s := range aliases {
		if s == serial {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// TagsFor returns the tags a serial is part of, sorted. A tag member may be a
// serial or an alias of it; a model name is not resolved here.
func (r *Registry) TagsFor(serial string) []string {
	aliases, err := r.Aliases()
	if err != nil {
		return nil
	}
	tags, err := r.Tags()
	if err != nil {
		return nil
	}
	var out []string
	for tag, members := range tags {
		for _, member := range members {
			if member == serial {
				out = append(out, tag)
				break
			}
			if s, ok := aliases[normalizeName(member)]; ok && s == serial {
				out = append(out, tag)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// Selection is what the command line asked for.
type Selection struct {
	// All means every usable device, even when Devices is set.
	All bool
	// Devices are names: an alias, a tag, a serial, a serial prefix or a
	// model. A tag is expanded when the name is not also a device alias.
	Devices []string
	// Tags are tag names, always expanded.
	Tags []string
}

// Select turns a selection into the devices to run on. With no selection it
// picks every usable device, which is what "on all devices" means.
func (r *Registry) Select(ctx context.Context, m *adb.Manager, sel Selection) ([]adb.Device, error) {
	aliases, err := r.Aliases()
	if err != nil {
		return nil, err
	}
	for name, serial := range aliases {
		if err := m.SetAlias(name, serial); err != nil {
			return nil, fmt.Errorf("swarm: alias %q: %w", name, err)
		}
	}
	tags, err := r.Tags()
	if err != nil {
		return nil, err
	}

	var queries []string
	for _, q := range sel.Devices {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		if members, isTag := tags[normalizeName(q)]; isTag {
			// A device that answers to the name wins over a tag of the
			// same name; only an unknown name is expanded as a tag.
			if _, err := m.Choose(ctx, q); err != nil && errors.Is(err, adb.ErrUnknownDevice) {
				queries = append(queries, members...)
				continue
			}
		}
		queries = append(queries, q)
	}
	for _, tag := range sel.Tags {
		members, ok := tags[normalizeName(tag)]
		if !ok {
			return nil, fmt.Errorf("swarm: unknown tag %q", tag)
		}
		queries = append(queries, members...)
	}

	if sel.All || len(queries) == 0 {
		devices, err := m.Devices(ctx)
		if err != nil {
			return nil, err
		}
		var usable []adb.Device
		for _, d := range devices {
			if d.Usable() {
				usable = append(usable, d)
			}
		}
		if len(usable) == 0 {
			if len(devices) > 0 {
				return nil, fmt.Errorf("swarm: no usable device: %s is %s", devices[0].Serial, devices[0].State)
			}
			return nil, adb.ErrNoDevices
		}
		sort.Slice(usable, func(i, j int) bool { return usable[i].Serial < usable[j].Serial })
		return usable, nil
	}

	seen := make(map[string]bool)
	var out []adb.Device
	for _, q := range queries {
		d, err := m.Choose(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("swarm: %w", err)
		}
		if seen[d.Serial] {
			continue
		}
		seen[d.Serial] = true
		out = append(out, d)
	}
	return out, nil
}
