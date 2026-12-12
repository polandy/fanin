package review

import (
	"bytes"
	_ "embed"
	"errors"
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

// errNotJSON is block text that is no JSON at all; the caller words that itself.
var errNotJSON = errors.New("review: block is not JSON")

// checkSchema validates the JSON text of a fenced block against def. Text that is no JSON is errNotJSON; a violation
// is an unreadableError naming the block and the schema path.
func checkSchema(def, fence, text string) error {
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return fmt.Errorf("%w: %w", errNotJSON, err)
	}
	c, err := reviewCompiler()
	if err != nil {
		return err
	}
	sch, err := c.Compile(def)
	if err != nil {
		return fmt.Errorf("review: embedded schema %s: %w", def, err)
	}
	if err := sch.Validate(inst); err != nil {
		return unreadableError{reason: "has a ```" + fence + " block that breaks the review schema: " +
			strings.ReplaceAll(fmt.Sprintf("%v", err), "\n", "; ")}
	}
	return nil
}
