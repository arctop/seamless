package warrant

import (
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/arctop/seamless/jcs"
)

// ErrCatalog is a catalog document this package will not use. A catalog is
// the executor's own configuration, so a bad one is the executor's error to
// fix, not a warrant to refuse.
var ErrCatalog = errors.New("warrant: invalid catalog")

// Limits of a catalog document.
const (
	// MaxCatalogBytes bounds a catalog document's canonical form.
	MaxCatalogBytes = 256 << 10
	// MaxStringLength is the largest maxLength a string parameter may
	// declare.
	MaxStringLength = 4096
	// MaxArrayItems is the largest maxItems an array parameter may declare.
	MaxArrayItems = 1024
	// maxSchemaDepth bounds how deeply parameter schemas nest.
	maxSchemaDepth = 8
	// maxTitleRunes and maxDescriptionRunes bound a catalog's texts.
	maxTitleRunes       = 200
	maxDescriptionRunes = 2000
)

// Catalog is an executor's catalog document (seamless.warrant-catalog/1):
// the actions it carries out, each with its parameter schema, its target
// and object keys, its preconditions and the ways it may be approved.
type Catalog struct {
	Name        string
	Executor    string
	Description string
	Actions     []*Action

	canonical []byte
	hash      [32]byte
}

// Action is one action of a catalog.
type Action struct {
	Name          string
	Kind          string // KindAction or KindScope
	Title         string
	Description   string
	Params        *Schema // always of type object
	Target        []string
	Objects       []string
	Preconditions []Precondition
	// Tiers are the ways the executor accepts the action: TierAutomatic
	// and the proof kinds ProofPasskey and ProofSSHSIG.
	Tiers     []string
	Batchable bool
	// MaxTTLSeconds is the longest life a warrant for it may have.
	MaxTTLSeconds int64
	// RenewalGraceSeconds is a scope action's grace (renewal_grace_s,
	// optional, scope actions only; 0 when absent): a scope warrant lives its
	// scope's renewal_period_s plus this, from the moment its bytes are made
	// for the owner to sign, so a renewal that comes a little late still
	// overlaps the warrant it renews. Verify refuses a scope warrant that
	// claims a longer life (CodeExpired).
	RenewalGraceSeconds int64
}

// Precondition is a check the executor makes against the live target
// immediately before acting.
type Precondition struct {
	ID          string
	Description string
}

// Schema is a parameter schema in the closed JSON Schema subset catalogs
// use: type object (properties, required, additionalProperties false),
// string (maxLength, optional pattern and enum), integer (optional minimum
// and maximum), boolean, or array (items, maxItems). Anything else is
// refused when the catalog is parsed.
type Schema struct {
	Type string
	// object
	Properties map[string]*Schema
	Required   []string
	// string
	MaxLength int64
	Pattern   *regexp.Regexp
	Enum      []string
	// integer
	Minimum, Maximum *int64
	// array
	Items    *Schema
	MaxItems int64
}

var (
	catalogFields = map[string]bool{"type": true, "name": true, "executor": true, "description": true, "actions": true}
	actionFields  = map[string]bool{
		"name": true, "kind": true, "title": true, "description": true, "params": true, "target": true,
		"objects": true, "preconditions": true, "tiers": true, "batchable": true, "max_ttl_s": true,
		"renewal_grace_s": false,
	}
	preconditionFields = map[string]bool{"id": true, "description": true}
	keyNameRE          = actionNameRE
	acceptedTiers      = []string{TierAutomatic, ProofPasskey, ProofSSHSIG}
)

// ParseCatalog parses a catalog document strictly. The input need not be
// canonical (an executor's file may be indented); its hash is over the
// canonical form, which Hash returns. Every name, schema and limit is
// checked; anything this package does not know is refused, wrapping
// ErrCatalog.
func ParseCatalog(data []byte) (*Catalog, error) {
	canonical, err := jcs.Canonicalize(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
	}
	if len(canonical) > MaxCatalogBytes {
		return nil, fmt.Errorf("%w: %d bytes in canonical form, over %d", ErrCatalog, len(canonical), MaxCatalogBytes)
	}
	v, err := jcs.Parse(canonical)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
	}
	if err := integersOnly(v, ""); err != nil {
		return nil, fmt.Errorf("%w: the catalog %w", ErrCatalog, err)
	}
	if err := catalogTextRules(v, ""); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
	}
	c, err := catalogFrom(v)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
	}
	c.canonical = canonical
	c.hash = Hash(canonical)
	return c, nil
}

// Canonical is the catalog's canonical form, the bytes its hash is over.
func (c *Catalog) Canonical() []byte { return slices.Clone(c.canonical) }

// Hash is the catalog's hash: SHA-256 of its canonical form, the value a
// warrant's catalog_hash carries.
func (c *Catalog) Hash() [32]byte { return c.hash }

// HashHex is Hash in lowercase hex.
func (c *Catalog) HashHex() string { return hex.EncodeToString(c.hash[:]) }

// Action returns the action named name.
func (c *Catalog) Action(name string) (*Action, bool) {
	for _, a := range c.Actions {
		if a.Name == name {
			return a, true
		}
	}
	return nil, false
}

// Accepts reports whether the action lists tier (TierAutomatic, ProofPasskey
// or ProofSSHSIG) among the ways it may be approved.
func (a *Action) Accepts(tier string) bool { return slices.Contains(a.Tiers, tier) }

// PreconditionIDs are the action's precondition ids, in catalog order: the
// list a warrant's preconditions must equal.
func (a *Action) PreconditionIDs() []string {
	ids := make([]string, len(a.Preconditions))
	for i, p := range a.Preconditions {
		ids[i] = p.ID
	}
	return ids
}

// ValidateParams checks params (a parsed JSON object) against the action's
// parameter schema.
func (a *Action) ValidateParams(params map[string]any) error {
	return a.Params.validate(params, "params")
}

// catalogTextRules holds a catalog's names to printable ASCII and its strings
// to the warrant rules, with "\n" allowed in descriptions.
func catalogTextRules(v any, path string) error {
	switch x := v.(type) {
	case string:
		for i, r := range x {
			if r == '\n' && (pathEnds(path, "/description")) {
				continue
			}
			if forbiddenRune(r) {
				return fmt.Errorf("the string at %s holds %U at byte %d: controls and bidi overrides are not allowed", pathOr(path), r, i)
			}
		}
	case []any:
		for i, e := range x {
			if err := catalogTextRules(e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if !printableASCII(k) {
				return fmt.Errorf("the member name %q at %s is not printable ASCII", k, pathOr(path))
			}
			if err := catalogTextRules(x[k], path+"/"+k); err != nil {
				return err
			}
		}
	}
	return nil
}

func pathEnds(path, suffix string) bool {
	return len(path) >= len(suffix) && path[len(path)-len(suffix):] == suffix
}

func catalogFrom(v any) (*Catalog, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the catalog is %s, not an object", jsonKind(v))
	}
	if t, _ := m["type"].(string); t != TypeCatalog {
		return nil, fmt.Errorf("type is %s, not %q", describe(m["type"]), TypeCatalog)
	}
	o := openObj(m, "catalog", CodeBadType, catalogFields)
	c := &Catalog{
		Name:        o.matching("name", executorNameRE, "a catalog name ([a-z][a-z0-9-]{0,63})"),
		Executor:    o.matching("executor", executorNameRE, "an executor name ([a-z][a-z0-9-]{0,63})"),
		Description: o.runes("description", 0, maxDescriptionRunes),
	}
	if o.err != nil {
		return nil, errors.New(o.err.Detail)
	}
	arr, ok := m["actions"].([]any)
	if !ok || len(arr) == 0 {
		return nil, fmt.Errorf("actions is %s; it is a non-empty array", describe(m["actions"]))
	}
	for i, e := range arr {
		a, err := actionFrom(e, fmt.Sprintf("actions[%d]", i))
		if err != nil {
			return nil, err
		}
		if _, dup := c.Action(a.Name); dup {
			return nil, fmt.Errorf("two actions are named %q", a.Name)
		}
		c.Actions = append(c.Actions, a)
	}
	return c, nil
}

func actionFrom(v any, path string) (*Action, error) {
	o := openObj(v, path, CodeBadType, actionFields)
	a := &Action{
		Name:          o.matching("name", actionNameRE, "an action name ([a-z][a-z0-9_]{0,63})"),
		Kind:          o.oneOf("kind", KindAction, KindScope),
		Title:         o.runes("title", 1, maxTitleRunes),
		Description:   o.runes("description", 0, maxDescriptionRunes),
		Target:        o.strings("target"),
		Objects:       o.strings("objects"),
		Tiers:         o.strings("tiers"),
		Batchable:     o.boolean("batchable"),
		MaxTTLSeconds: o.integer("max_ttl_s", 1, int64(MaxTTL.Seconds())),
	}
	if o.has("renewal_grace_s") {
		a.RenewalGraceSeconds = o.integer("renewal_grace_s", 0, int64(MaxTTL.Seconds()))
		if o.err == nil && a.Kind != KindScope {
			return nil, fmt.Errorf("%s.renewal_grace_s is only for a scope action, and this one's kind is %s", path, a.Kind)
		}
	}
	if o.err != nil {
		return nil, errors.New(o.err.Detail)
	}
	if err := distinctNames(a.Target, path+".target"); err != nil {
		return nil, err
	}
	if err := distinctNames(a.Objects, path+".objects"); err != nil {
		return nil, err
	}
	if len(a.Tiers) == 0 {
		return nil, fmt.Errorf("%s.tiers is empty: list automatic, passkey or sshsig", path)
	}
	for _, t := range a.Tiers {
		if !slices.Contains(acceptedTiers, t) {
			return nil, fmt.Errorf("%s.tiers lists %q, not one of automatic, passkey, sshsig", path, t)
		}
	}
	if err := distinctNames(a.Tiers, path+".tiers"); err != nil {
		return nil, err
	}
	pre, ok := o.m["preconditions"].([]any)
	if !ok {
		return nil, fmt.Errorf("%s.preconditions is %s, not an array", path, describe(o.m["preconditions"]))
	}
	for i, e := range pre {
		p := openObj(e, fmt.Sprintf("%s.preconditions[%d]", path, i), CodeBadType, preconditionFields)
		pc := Precondition{ID: p.matching("id", keyNameRE, "a precondition id ([a-z][a-z0-9_]{0,63})"), Description: p.runes("description", 0, maxDescriptionRunes)}
		if p.err != nil {
			return nil, errors.New(p.err.Detail)
		}
		a.Preconditions = append(a.Preconditions, pc)
	}
	if err := distinctNames(a.PreconditionIDs(), path+".preconditions"); err != nil {
		return nil, err
	}
	schema, err := schemaFrom(o.m["params"], path+".params", 0)
	if err != nil {
		return nil, err
	}
	if schema.Type != "object" {
		return nil, fmt.Errorf("%s.params is a schema of type %q; an action's params are an object", path, schema.Type)
	}
	a.Params = schema
	return a, nil
}

// distinctNames requires names to be key names ([a-z][a-z0-9_]{0,63}, or
// for tiers the tier words) with no repeats.
func distinctNames(names []string, path string) error {
	seen := map[string]bool{}
	for _, n := range names {
		if !keyNameRE.MatchString(n) {
			return fmt.Errorf("%s lists %q, not a name ([a-z][a-z0-9_]{0,63})", path, n)
		}
		if seen[n] {
			return fmt.Errorf("%s lists %q twice", path, n)
		}
		seen[n] = true
	}
	return nil
}

// The fields each schema type may carry, beyond type.
var schemaFields = map[string]map[string]bool{
	"object":  {"type": true, "properties": true, "required": false, "additionalProperties": true},
	"string":  {"type": true, "maxLength": true, "pattern": false, "enum": false},
	"integer": {"type": true, "minimum": false, "maximum": false},
	"boolean": {"type": true},
	"array":   {"type": true, "items": true, "maxItems": true},
}

func schemaFrom(v any, path string, depth int) (*Schema, error) {
	if depth >= maxSchemaDepth {
		return nil, fmt.Errorf("%s nests deeper than %d schemas", path, maxSchemaDepth)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is %s, not a schema object", path, jsonKind(v))
	}
	typ, _ := m["type"].(string)
	spec, ok := schemaFields[typ]
	if !ok {
		return nil, fmt.Errorf("%s.type is %s, not one of object, string, integer, boolean, array", path, describe(m["type"]))
	}
	o := openObj(m, path, CodeBadType, spec)
	if o.err != nil {
		return nil, errors.New(o.err.Detail)
	}
	s := &Schema{Type: typ}
	switch typ {
	case "object":
		if ap, ok := m["additionalProperties"].(bool); !ok || ap {
			return nil, fmt.Errorf("%s.additionalProperties must be false", path)
		}
		props, ok := m["properties"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s.properties is %s, not an object", path, describe(m["properties"]))
		}
		s.Properties = make(map[string]*Schema, len(props))
		for _, name := range sortedKeys(props) {
			if !keyNameRE.MatchString(name) {
				return nil, fmt.Errorf("%s.properties names %q, not a name ([a-z][a-z0-9_]{0,63})", path, name)
			}
			sub, err := schemaFrom(props[name], path+".properties."+name, depth+1)
			if err != nil {
				return nil, err
			}
			s.Properties[name] = sub
		}
		if o.has("required") {
			s.Required = o.strings("required")
			if o.err != nil {
				return nil, errors.New(o.err.Detail)
			}
			seen := map[string]bool{}
			for _, r := range s.Required {
				if _, ok := s.Properties[r]; !ok {
					return nil, fmt.Errorf("%s.required names %q, which is not among its properties", path, r)
				}
				if seen[r] {
					return nil, fmt.Errorf("%s.required names %q twice", path, r)
				}
				seen[r] = true
			}
		}
	case "string":
		s.MaxLength = o.integer("maxLength", 1, MaxStringLength)
		if o.has("pattern") {
			src := o.str("pattern")
			if o.err == nil {
				re, err := regexp.Compile(src)
				if err != nil {
					return nil, fmt.Errorf("%s.pattern %q is not an RE2 expression: %w", path, src, err)
				}
				s.Pattern = re
			}
		}
		if o.has("enum") {
			s.Enum = o.strings("enum")
			if o.err == nil && len(s.Enum) == 0 {
				return nil, fmt.Errorf("%s.enum is empty", path)
			}
			if o.err == nil && len(slices.Compact(slices.Sorted(slices.Values(s.Enum)))) != len(s.Enum) {
				return nil, fmt.Errorf("%s.enum lists a value twice", path)
			}
		}
	case "integer":
		if o.has("minimum") {
			lo := o.integer("minimum", -MaxSafeInteger, MaxSafeInteger)
			s.Minimum = &lo
		}
		if o.has("maximum") {
			hi := o.integer("maximum", -MaxSafeInteger, MaxSafeInteger)
			s.Maximum = &hi
		}
		if s.Minimum != nil && s.Maximum != nil && *s.Minimum > *s.Maximum {
			return nil, fmt.Errorf("%s.minimum %d is above maximum %d", path, *s.Minimum, *s.Maximum)
		}
	case "array":
		s.MaxItems = o.integer("maxItems", 0, MaxArrayItems)
		if o.err == nil {
			items, err := schemaFrom(m["items"], path+".items", depth+1)
			if err != nil {
				return nil, err
			}
			s.Items = items
		}
	}
	if o.err != nil {
		return nil, errors.New(o.err.Detail)
	}
	return s, nil
}

// validate checks a parsed JSON value against the schema.
func (s *Schema) validate(v any, path string) error {
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is %s, not an object", path, jsonKind(v))
		}
		for _, k := range sortedKeys(m) {
			sub, ok := s.Properties[k]
			if !ok {
				return fmt.Errorf("%s has %q, which the schema does not declare", path, k)
			}
			if err := sub.validate(m[k], path+"."+k); err != nil {
				return err
			}
		}
		for _, r := range s.Required {
			if _, ok := m[r]; !ok {
				return fmt.Errorf("%s lacks the required %q", path, r)
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s is %s, not a string", path, jsonKind(v))
		}
		if n := utf8.RuneCountInString(str); int64(n) > s.MaxLength {
			return fmt.Errorf("%s is %d characters, over its maxLength %d", path, n, s.MaxLength)
		}
		if s.Pattern != nil && !s.Pattern.MatchString(str) {
			return fmt.Errorf("%s %q does not match its pattern %q", path, str, s.Pattern.String())
		}
		if s.Enum != nil && !slices.Contains(s.Enum, str) {
			return fmt.Errorf("%s %q is not one of its enum values", path, str)
		}
	case "integer":
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			return fmt.Errorf("%s is %s, not an integer", path, jsonKind(v))
		}
		n := int64(f)
		if s.Minimum != nil && n < *s.Minimum {
			return fmt.Errorf("%s is %d, under its minimum %d", path, n, *s.Minimum)
		}
		if s.Maximum != nil && n > *s.Maximum {
			return fmt.Errorf("%s is %d, over its maximum %d", path, n, *s.Maximum)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s is %s, not true or false", path, jsonKind(v))
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s is %s, not an array", path, jsonKind(v))
		}
		if int64(len(arr)) > s.MaxItems {
			return fmt.Errorf("%s has %d items, over its maxItems %d", path, len(arr), s.MaxItems)
		}
		for i, e := range arr {
			if err := s.Items.validate(e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}
