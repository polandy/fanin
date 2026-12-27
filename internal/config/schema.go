package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/polandy/fanin/config/schema"
)

// The schema of each config file, as embedded from config/schema.
const (
	schemaFanin       = "fanin.schema.json"
	schemaHosts       = "hosts.schema.json"
	schemaForges      = "forges.schema.json"
	schemaWorkerKinds = "worker-kinds.schema.json"
	schemaTriggers    = "triggers.schema.json"
	schemaProject     = "project.schema.json"
	schemaSettings    = "settings.schema.json"
	schemaSecret      = "secret.schema.json"
	// schemaName checks a project name taken from its file name.
	schemaName = schemaSettings + "#/$defs/name"
	// settingsPointer locates the overridable project settings inside schemaSettings.
	settingsPointer = "/$defs/settings"
	// reviewChecksPointer locates one review_checks entry inside schemaProject.
	reviewChecksPointer = "/properties/review_checks/items"
	// verifyRunPointer locates the verify_run block inside schemaProject.
	verifyRunPointer = "/properties/verify_run"
	// formalVerifyPointer locates the formal_verify block inside schemaProject.
	formalVerifyPointer = "/properties/formal_verify"
	// explorePointer locates the explore block inside schemaProject.
	explorePointer = "/properties/explore"
	// qualityPointer locates the quality block inside schemaProject.
	qualityPointer = "/properties/quality"
	// schemaBase makes schema locations absolute so they never resolve against the working directory.
	schemaBase = "https://fanin.invalid/schema/"
)

var compiler = sync.OnceValues(func() (*jsonschema.Compiler, error) {
	c := jsonschema.NewCompiler()
	files, err := fs.Glob(schema.FS, "*.schema.json")
	if err != nil {
		return nil, fmt.Errorf("config: embedded schemas: %w", err)
	}
	for _, name := range files {
		raw, err := schema.FS.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("config: embedded schema %s: %w", name, err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("config: embedded schema %s: %w", name, err)
		}
		if err := c.AddResource(schemaBase+name, doc); err != nil {
			return nil, fmt.Errorf("config: embedded schema %s: %w", name, err)
		}
	}
	return c, nil
})

var (
	compiledMu sync.Mutex
	compiled   = map[string]*jsonschema.Schema{}
)

// compile returns the compiled schema for a location such as fanin.schema.json.
func compile(loc string) (*jsonschema.Schema, error) {
	compiledMu.Lock()
	defer compiledMu.Unlock()
	if s, ok := compiled[loc]; ok {
		return s, nil
	}
	c, err := compiler()
	if err != nil {
		return nil, err
	}
	s, err := c.Compile(schemaBase + loc)
	if err != nil {
		return nil, fmt.Errorf("config: embedded schema %s: %w", loc, err)
	}
	compiled[loc] = s
	return s, nil
}

// validateDoc checks one decoded YAML document against the schema at schemaLoc; the error lists each broken rule.
func validateDoc(schemaLoc string, doc any) error {
	sch, err := compile(schemaLoc)
	if err != nil {
		return err
	}
	js, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("%w; use string keys only", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(js))
	if err != nil {
		return err
	}
	err = sch.Validate(inst)
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err
	}
	var msgs []string
	for _, u := range leaves(*ve.DetailedOutput()) {
		msgs = append(msgs, brokenRule(schemaLoc, u, inst))
	}
	if len(msgs) == 0 {
		return ve
	}
	return errors.New(strings.Join(msgs, "; "))
}

// brokenRule words one failed unit; inst is the document, for the value where it may be repeated.
func brokenRule(schemaLoc string, u jsonschema.OutputUnit, inst any) string {
	loc := u.InstanceLocation
	if loc == "" {
		loc = "/"
	}
	detail := fmt.Sprint(u.Error)
	if schemaLoc == schemaWorkerKinds {
		detail = unquotedDetail(u)
	}
	msg := fmt.Sprintf("at %s: %s (rule %s)", loc, detail, u.KeywordLocation)
	switch {
	case strings.Contains(u.AbsoluteKeywordLocation, schemaSecret):
		msg = fmt.Sprintf("at %s: must name an environment variable such as GH_TOKEN, never hold the secret "+
			"(rule %s); move the value into the environment", loc, u.KeywordLocation)
	case isUnknownKey(u.KeywordLocation):
		msg = fmt.Sprintf("at %s: unknown key (rule %s: %s); remove it or fix its spelling", loc,
			u.KeywordLocation, detail)
	case strings.HasSuffix(loc, "/endpoint/base_url"):
		msg = fmt.Sprintf("at %s: must be https, or http to a loopback address, without user info, query or fragment "+
			"(rule %s); the value is not repeated", loc, u.KeywordLocation)
	case loc == "/notify/signal_number":
		msg = fmt.Sprintf("at %s: must be the own number as +<digits> (rule %s); the value is not repeated", loc,
			u.KeywordLocation)
	case loc == "/notify/webhook_url" || loc == "/notify/ntfy_url":
		msg = fmt.Sprintf("at %s: must be an http:// or https:// URL (rule %s); the value is not repeated", loc,
			u.KeywordLocation)
	// worker-kinds.yaml can hold a key or a password in the wrong place, so no value of it is repeated.
	case schemaLoc != schemaWorkerKinds && loc != "/" && !strings.HasPrefix(loc, "/notify"):
		if v, ok := lookup(inst, u.InstanceLocation); ok {
			if js, err := json.Marshal(v); err == nil {
				msg += "; got " + string(js)
			}
		}
	}
	return msg
}

// plainKeyRe is a key name that is safe to repeat: a value glued to its key has other characters.
var plainKeyRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// unquotedDetail is the text of a broken rule without the failing value, which the library's text often quotes.
func unquotedDetail(u jsonschema.OutputUnit) string {
	const omitted = "the value breaks this rule and is not repeated"
	switch k := u.Error.Kind.(type) {
	case *kind.Required, *kind.Type, *kind.Enum:
		return u.Error.String()
	case *kind.AdditionalProperties:
		if !slices.ContainsFunc(k.Properties, func(p string) bool { return !plainKeyRe.MatchString(p) }) {
			return u.Error.String()
		}
	}
	return omitted
}

// leaves returns the innermost failed units of an output tree; they carry the specific message.
func leaves(u jsonschema.OutputUnit) []jsonschema.OutputUnit {
	if len(u.Errors) == 0 {
		if u.Error == nil {
			return nil
		}
		return []jsonschema.OutputUnit{u}
	}
	var out []jsonschema.OutputUnit
	for _, c := range u.Errors {
		out = append(out, leaves(c)...)
	}
	return out
}

// isUnknownKey tells whether a failed keyword is the closed-object rule that refuses a key.
func isUnknownKey(keywordLocation string) bool {
	return strings.HasSuffix(keywordLocation, "/additionalProperties") ||
		strings.HasSuffix(keywordLocation, "/unevaluatedProperties")
}

// lookup returns the value at a JSON pointer such as /hosts/host-a/address.
func lookup(doc any, pointer string) (any, bool) {
	if pointer == "" {
		return doc, true
	}
	cur := doc
	for _, tok := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		tok = strings.NewReplacer("~1", "/", "~0", "~").Replace(tok)
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[tok]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}
