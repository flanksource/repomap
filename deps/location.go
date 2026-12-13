package deps

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
)

// Locations are produced by the resolvers with an absolute slash File (the same
// form as Node.Path). Scan rewrites them relative to its scan root with
// relativizeLocations, and Facts rebases them onto the git repository root.

// spanLocation converts the byte range [start, end) of data into a Location
// with 1-based lines and 1-based UTF-16 columns.
func spanLocation(file string, data []byte, start, end int) *Location {
	startLine, startColumn := lineColumn(data, start)
	endLine, endColumn := lineColumn(data, end)
	return &Location{
		File:        filepath.ToSlash(file),
		StartLine:   startLine,
		StartColumn: startColumn,
		EndLine:     endLine,
		EndColumn:   endColumn,
	}
}

func lineColumn(data []byte, offset int) (int, int) {
	prefix := data[:offset]
	line := 1 + bytes.Count(prefix, []byte{'\n'})
	lineStart := bytes.LastIndexByte(prefix, '\n') + 1
	column := 1
	for _, r := range string(prefix[lineStart:]) {
		column++
		if r >= 0x10000 {
			column++
		}
	}
	return line, column
}

// lineNeedleLocation locates needle on the 1-based line of data. It fails when
// the line does not exist or does not contain needle.
func lineNeedleLocation(file string, data []byte, line int, needle string) (*Location, error) {
	lines := bytes.SplitAfter(data, []byte{'\n'})
	if line < 1 || line > len(lines) {
		return nil, fmt.Errorf("%s: line %d is out of range", file, line)
	}
	offset := 0
	for _, previous := range lines[:line-1] {
		offset += len(previous)
	}
	idx := bytes.Index(lines[line-1], []byte(needle))
	if needle == "" || idx < 0 {
		return nil, fmt.Errorf("%s:%d: %q not found on line", file, line, needle)
	}
	return spanLocation(file, data, offset+idx, offset+idx+len(needle)), nil
}

// textLocation locates the first occurrence of needle in data.
func textLocation(file string, data []byte, needle string) (*Location, error) {
	idx := bytes.Index(data, []byte(needle))
	if needle == "" || idx < 0 {
		return nil, fmt.Errorf("%s: %q not found", file, needle)
	}
	return spanLocation(file, data, idx, idx+len(needle)), nil
}

// relativizeLocations rewrites every absolute Location.File under roots to be
// relative to base (a directory). A location outside base is an error.
func relativizeLocations(roots []*Node, base string) error {
	seen := map[*Node]bool{}
	var walk func(*Node) error
	walk = func(n *Node) error {
		if n == nil || seen[n] {
			return nil
		}
		seen[n] = true
		if n.Location != nil && filepath.IsAbs(filepath.FromSlash(n.Location.File)) {
			rel, err := filepath.Rel(base, filepath.FromSlash(n.Location.File))
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("location %s of %s is outside scan root %s", n.Location.File, n.ID, base)
			}
			loc := *n.Location
			loc.File = filepath.ToSlash(rel)
			n.Location = &loc
		}
		for _, child := range n.Children {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range roots {
		if err := walk(root); err != nil {
			return err
		}
	}
	return nil
}
