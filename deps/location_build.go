package deps

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// pomDependencyLocations returns, in document order, the span of every
// <project><dependencies><dependency> element (not dependencyManagement or
// plugin dependencies).
func pomDependencyLocations(file string, data []byte) ([]*Location, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	var locations []*Location
	for {
		offset := int(dec.InputOffset())
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return locations, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			if _, isEnd := tok.(xml.EndElement); isEnd {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if len(stack) == 2 && stack[0] == "project" && stack[1] == "dependencies" && start.Name.Local == "dependency" {
			if err := dec.Skip(); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			locations = append(locations, spanLocation(file, data, offset, int(dec.InputOffset())))
			continue
		}
		stack = append(stack, start.Name.Local)
	}
}

// chartSubchartLocation finds `name: <name>` inside the dependencies list of a
// Chart.yaml; nil when it cannot be found.
func chartSubchartLocation(file string, data []byte, name string) *Location {
	deps := regexp.MustCompile(`(?m)^dependencies:`).FindIndex(data)
	if deps == nil {
		return nil
	}
	entry := regexp.MustCompile(`(?m)^\s*-?\s*name:\s*["']?(` + regexp.QuoteMeta(name) + `)["']?\s*$`)
	match := entry.FindSubmatchIndex(data[deps[1]:])
	if match == nil {
		return nil
	}
	return spanLocation(file, data, deps[1]+match[2], deps[1]+match[3])
}

// chartImageLocation finds an image reference in values.yaml or a template. The
// structured repository/tag form has no contiguous "repo:tag" text, so it falls
// back to the name and then its last path segment; nil when nothing matches.
func chartImageLocation(file string, data []byte, ref string) *Location {
	name, _ := splitImageRef(ref)
	last := name[strings.LastIndex(name, "/")+1:]
	for _, needle := range []string{ref, name, last} {
		if loc, err := textLocation(file, data, needle); err == nil {
			return loc
		}
	}
	return nil
}

// annotateDeclaredLocations copies Location onto the direct children of a
// resolved tree from the same-named children of the offline-parsed manifest.
func annotateDeclaredLocations(root, declared *Node) {
	byName := map[string]*Location{}
	for _, child := range declared.Children {
		if _, seen := byName[child.Name]; !seen {
			byName[child.Name] = child.Location
		}
	}
	for _, child := range root.Children {
		if child.Direct {
			child.Location = byName[child.Name]
		}
	}
}
