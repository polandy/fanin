package review

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed review.schema.json
var reviewSchema []byte

// The definitions of review.schema.json a review's fenced blocks are checked against.
const (
	schemaID       = "https://fanin.invalid/schema/review.schema.json"
	schemaFindings = schemaID + "#/$defs/findings"
	schemaBlockers = schemaID + "#/$defs/blockers"
)

var reviewCompiler = sync.OnceValues(func() (*jsonschema.Compiler, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(reviewSchema))
	if err != nil {
		return nil, fmt.Errorf("review: embedded schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaID, doc); err != nil {
		return nil, fmt.Errorf("review: embedded schema: %w", err)
	}
	return c, nil
})

// checkSchema validates the JSON text of a fenced block against def; ok is false when text is not JSON at all,
// which the caller words itself. A violation is an unreadableError naming the block and the schema path.
func checkSchema(def, fence, text string) (ok bool, err error) {
	inst, jerr := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if jerr != nil {
		return false, nil
	}
	c, cerr := reviewCompiler()
	if cerr != nil {
		return true, cerr
	}
	sch, cerr := c.Compile(def)
	if cerr != nil {
		return true, fmt.Errorf("review: embedded schema %s: %w", def, cerr)
	}
	if verr := sch.Validate(inst); verr != nil {
		return true, unreadableError{reason: "has a ```" + fence + " block that breaks the review schema: " +
			strings.ReplaceAll(fmt.Sprintf("%v", verr), "\n", "; ")}
	}
	return true, nil
}
