package uir

import (
	"fmt"
	"sort"
	"strings"

	"github.com/flanksource/repomap/deps"
)

// documents builds one document per manifest, ordered by path. A located symbol or relationship whose
// file is not a manifest is an error: uir needs the verified source behind every position.
func (b *builder) documents(manifests []deps.FactManifest, sources map[string][]byte) ([]PublishedDocument, error) {
	known := map[string]bool{}
	for _, manifest := range manifests {
		known[manifest.Path] = true
	}
	byFile := map[string][]*symbol{}
	for _, s := range b.symbols {
		if s.loc == nil {
			continue
		}
		if !known[s.loc.File] {
			return nil, fmt.Errorf("%s %q is located in %s, which is not a manifest of the facts", s.identity.Kind, s.identity.Name, s.loc.File)
		}
		byFile[s.loc.File] = append(byFile[s.loc.File], s)
	}
	paths := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		paths = append(paths, manifest.Path)
	}
	sort.Strings(paths)
	documents := make([]PublishedDocument, 0, len(paths))
	for _, file := range paths {
		document, err := b.document(file, sources[file], byFile[file])
		if err != nil {
			return nil, err
		}
		documents = append(documents, document)
	}
	return documents, nil
}

func (b *builder) document(file string, source []byte, symbols []*symbol) (PublishedDocument, error) {
	starts := lineStarts(source)
	declared := make(map[string]DocumentSymbol, len(symbols))
	for _, s := range symbols {
		declaration, err := declaration(s, source, starts)
		if err != nil {
			return PublishedDocument{}, err
		}
		declared[s.id] = declaration
	}
	ordered := orderDeclarations(symbols, declared)
	relationships := b.relationships(file, declared)
	return PublishedDocument{
		PathKey: file, PackagePath: packageOf(file), ContentHash: hashHex(source), Source: string(source),
		Content: DocumentContent{
			Version: DocumentFormatVersion, PackagePath: packageOf(file), Symbols: ordered, Relationships: relationships,
			Occurrences: []struct{}{}, Diagnostics: []struct{}{},
		},
	}, nil
}

// orderDeclarations sorts by extent start, outer extents first, then canonical key, and numbers them.
func orderDeclarations(symbols []*symbol, declared map[string]DocumentSymbol) []DocumentSymbol {
	ordered := make([]DocumentSymbol, 0, len(symbols))
	for _, s := range symbols {
		ordered = append(ordered, declared[s.id])
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, c := ordered[i], ordered[j]
		if a.ExtentBytes[0] != c.ExtentBytes[0] {
			return a.ExtentBytes[0] < c.ExtentBytes[0]
		}
		if a.ExtentBytes[1] != c.ExtentBytes[1] {
			return a.ExtentBytes[1] > c.ExtentBytes[1]
		}
		return a.Key < c.Key
	})
	for i := range ordered {
		ordered[i].Ordinal = i
	}
	return ordered
}

func declaration(s *symbol, source []byte, starts []int) (DocumentSymbol, error) {
	extent, bytes, err := span(*s.loc, source, starts)
	if err != nil {
		return DocumentSymbol{}, fmt.Errorf("%s %q: %w", s.identity.Kind, s.identity.Name, err)
	}
	id := s.id
	shape := s.identity.Kind + " " + s.identity.Name
	if s.label != "" {
		shape += " " + s.label
	}
	identifier := Identifier{
		Module: s.identity.ModuleKey, Package: s.identity.PackagePath, Type: s.identity.Kind, Method: s.identity.Name,
		Signature: s.identity.Discriminator, NodeType: nodeTypeFunction,
	}
	return DocumentSymbol{
		ID: &id, Key: identifier.IdentityKey(), Kind: s.identity.Kind, Visibility: "exported",
		Shape: shape, PublicShape: shape, PublicHash: hashHex([]byte("public " + shape)), PrivateHash: hashHex([]byte("private " + shape)),
		ContentHash: hashHex(source[bytes[0]:bytes[1]]),
		Name:        extent, NameBytes: bytes, Extent: extent, ExtentBytes: bytes,
		Identifier: identifier, Props: s.props, Measures: s.measures,
	}, nil
}

// relationships are the relations hosted by symbols declared in file, ordered by kind, source, target.
func (b *builder) relationships(file string, declared map[string]DocumentSymbol) []DocumentRelationship {
	var hosted []relation
	for _, r := range b.relations {
		if r.host.loc.File == file {
			hosted = append(hosted, r)
		}
	}
	sort.SliceStable(hosted, func(i, j int) bool { return hosted[i].sortKey() < hosted[j].sortKey() })
	var result []DocumentRelationship
	for _, r := range hosted {
		host := declared[r.host.id]
		relationship := DocumentRelationship{
			Source: r.source.id, Targets: []string{}, Reference: r.reference, Kind: r.kind, Props: r.props, Resolution: r.resolution,
			Evidence: RelationshipEvidence{Range: host.Name, Bytes: host.NameBytes, Text: r.host.identity.Name},
		}
		if r.target != nil {
			relationship.Targets = []string{r.target.id}
		}
		result = append(result, relationship)
	}
	return result
}

func (r relation) sortKey() string {
	key := []string{r.kind, r.source.identity.Name, r.source.identity.Discriminator, r.reference, fmt.Sprint(r.props)}
	if r.target != nil {
		key = append(key, r.target.identity.Name, r.target.identity.Discriminator)
	}
	return strings.Join(key, "\x00")
}
