package deps

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// packageJSONDeclarations holds the positions of every dependency key in a
// package.json, by section (dependencies, devDependencies, ...), plus the
// top-level "name" entry.
type packageJSONDeclarations struct {
	Sections map[string]map[string]*Location
	Name     *Location
}

var packageJSONDependencySections = []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}

// scanPackageJSONDeclarations walks the JSON token stream so each dependency
// key/value pair gets an exact byte span, which spanLocation turns into a line
// and UTF-16 column range.
func scanPackageJSONDeclarations(file string, data []byte) (*packageJSONDeclarations, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := expectDelim(dec, '{'); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	out := &packageJSONDeclarations{Sections: map[string]map[string]*Location{}}
	for dec.More() {
		key, span, err := readKeyedValue(dec, data, func(key string) bool { return key == "name" || isDependencySection(key) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		switch {
		case key == "name":
			out.Name = spanLocation(file, data, span.start, span.end)
		case isDependencySection(key):
			section, err := scanDependencySection(file, data, span)
			if err != nil {
				return nil, err
			}
			out.Sections[key] = section
		}
	}
	return out, nil
}

type byteSpan struct{ start, end int }

// readKeyedValue reads one `"key": value` member. The value is consumed raw; its
// span is returned only when keep(key) is true so large values are not re-read.
func readKeyedValue(dec *json.Decoder, data []byte, keep func(string) bool) (string, byteSpan, error) {
	start := skipJSONSeparators(data, int(dec.InputOffset()))
	tok, err := dec.Token()
	if err != nil {
		return "", byteSpan{}, err
	}
	key, ok := tok.(string)
	if !ok {
		return "", byteSpan{}, fmt.Errorf("expected object key, got %v", tok)
	}
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return "", byteSpan{}, err
	}
	end := int(dec.InputOffset())
	if !keep(key) {
		return key, byteSpan{}, nil
	}
	return key, byteSpan{start: start, end: end}, nil
}

func scanDependencySection(file string, data []byte, span byteSpan) (map[string]*Location, error) {
	body := data[span.start:span.end]
	colon := bytes.IndexByte(body, ':')
	if colon < 0 {
		return nil, fmt.Errorf("%s: malformed dependency section", file)
	}
	valueStart := span.start + colon + 1
	dec := json.NewDecoder(bytes.NewReader(data[valueStart:span.end]))
	if err := expectDelim(dec, '{'); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	section := map[string]*Location{}
	shifted := data[valueStart:span.end]
	for dec.More() {
		key, entry, err := readKeyedValue(dec, shifted, func(string) bool { return true })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		section[key] = spanLocation(file, data, valueStart+entry.start, valueStart+entry.end)
	}
	return section, nil
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != want {
		return fmt.Errorf("expected %q, got %v", want, tok)
	}
	return nil
}

func skipJSONSeparators(data []byte, offset int) int {
	for offset < len(data) && bytes.IndexByte([]byte(" \t\r\n,"), data[offset]) >= 0 {
		offset++
	}
	return offset
}

// lookup returns the location of name in the first of sections that declares
// it; with no sections given every dependency section is searched.
func (d *packageJSONDeclarations) lookup(name string, sections ...string) *Location {
	if len(sections) == 0 {
		sections = packageJSONDependencySections
	}
	for _, section := range sections {
		if loc := d.Sections[section][name]; loc != nil {
			return loc
		}
	}
	return nil
}

func isDependencySection(key string) bool {
	for _, section := range packageJSONDependencySections {
		if section == key {
			return true
		}
	}
	return false
}
