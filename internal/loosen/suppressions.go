package loosen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// suppressionsSuffix ends the base name of a lint suppression list, such as eslint-suppressions.json.
	suppressionsSuffix = "suppressions.json"
	// countField is the only field of a suppression entry.
	countField = "count"
)

// suppression is one entry of a suppression list: rule is allowed count times in file.
type suppression struct {
	file, rule string
	count      int
}

// IsSuppressions reports whether file is a lint suppression list, which Suppressions judges by its content.
func IsSuppressions(file string) bool { return strings.HasSuffix(path.Base(file), suppressionsSuffix) }

// Suppressions returns the loosening findings between two contents of the suppression list file: one per rule that is
// new or whose count went up, in the order of after. An empty before is a new list, a nil after a deleted one. A list
// it cannot read exactly is one ambiguous finding (SCENARIOS QL-6).
func Suppressions(file string, before, after []byte) []Finding {
	if after == nil {
		return nil
	}
	ambiguous := func(side string, err error) []Finding {
		return []Finding{{File: file, Kind: Ambiguous, Line: fmt.Sprintf("suppression list at the %s: %v", side, err)}}
	}
	type key struct{ file, rule string }
	old := map[key]int{}
	if len(before) > 0 {
		entries, err := parseSuppressions(before)
		if err != nil {
			return ambiguous("merge base", err)
		}
		for _, e := range entries {
			old[key{e.file, e.rule}] = e.count
		}
	}
	entries, err := parseSuppressions(after)
	if err != nil {
		return ambiguous("head", err)
	}
	var out []Finding
	for _, e := range entries {
		was, known := old[key{e.file, e.rule}]
		if known && e.count <= was {
			continue
		}
		kind := BaselineUp
		if !known {
			kind = ExceptionAdded
		}
		out = append(out, Finding{File: file, Kind: kind,
			Line: fmt.Sprintf("%q %q: count %d -> %d", e.file, e.rule, was, e.count)})
	}
	return out
}

// parseSuppressions reads an object file -> rule -> {"count": n} and refuses everything else.
func parseSuppressions(body []byte) ([]suppression, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var out []suppression
	err := object(dec, "the list", func(file string) error {
		return object(dec, fmt.Sprintf("file %q", file), func(rule string) error {
			where := fmt.Sprintf("file %q rule %q", file, rule)
			count, found := 0, false
			err := object(dec, where, func(field string) error {
				if field != countField {
					return fmt.Errorf("%s has the unknown field %q", where, field)
				}
				found = true
				var err error
				count, err = wholeCount(dec, where)
				return err
			})
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("%s has no %s", where, countField)
			}
			out = append(out, suppression{file: file, rule: rule, count: count})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the list")
	}
	return out, nil
}

// object reads one JSON object and calls value for each key, which must read the key's value from dec.
func object(dec *json.Decoder, what string, value func(key string) error) error {
	tok, err := token(dec)
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("%s is not an object", what)
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := token(dec)
		if err != nil {
			return err
		}
		key := fmt.Sprint(tok)
		switch {
		case strings.ContainsRune(key, utf8.RuneError):
			return fmt.Errorf("%s has the key %q, which is not valid Unicode", what, key)
		case seen[key]:
			return fmt.Errorf("%s has the key %q twice", what, key)
		}
		seen[key] = true
		if err := value(key); err != nil {
			return err
		}
	}
	_, err = token(dec)
	return err
}

func token(dec *json.Decoder) (json.Token, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	return tok, nil
}

// wholeCount reads a count: a whole number of zero or more.
func wholeCount(dec *json.Decoder, where string) (int, error) {
	tok, err := token(dec)
	if err != nil {
		return 0, err
	}
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s has a %s that is not a number", where, countField)
	}
	n, err := strconv.Atoi(num.String())
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s has the %s %s; it must be a whole number of 0 or more", where, countField, num)
	}
	return n, nil
}
