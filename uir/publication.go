package uir

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flanksource/repomap/deps"
)

// symbol is one published symbol. loc is nil for a dependency without a declaration site (a
// transitive dependency): it is then identity-only, published in Publication.Symbols so that
// relationships can target it, and never declared by a document.
type symbol struct {
	identity   Identity
	id         string
	loc        *deps.Location
	props      map[string]any
	measures   map[string]int64
	label      string
	referenced bool
}

// relation is a native relationship; host is the located symbol whose document carries it and
// whose name range is its evidence.
type relation struct {
	kind       string
	source     *symbol
	target     *symbol
	reference  string
	resolution string
	props      map[string]any
	host       *symbol
}

type builder struct {
	rootKey   string
	symbols   map[string]*symbol
	deps      map[string]*symbol
	resources map[string]*symbol // by file and line
	relations []relation
	advisors  map[string]int64
}

// Publication maps facts onto a uir publication. sources holds the bytes of every manifest in
// facts, keyed by manifest path; each is verified against the manifest hash. The mapping is pure and
// deterministic. A dependency without a declaration site is published as a referenced symbol only
// when a relationship targets it, and a relationship between two such dependencies is omitted
// because uir needs source evidence in a document.
func Publication(facts *deps.FactSet, sources map[string][]byte) (PublicationPayload, error) {
	if facts == nil {
		return PublicationPayload{}, errors.New("facts are required")
	}
	if facts.Version != deps.FactsVersion {
		return PublicationPayload{}, fmt.Errorf("facts version %q, expected %q", facts.Version, deps.FactsVersion)
	}
	gitRevision, err := revision(facts.Root)
	if err != nil {
		return PublicationPayload{}, err
	}
	if err := verifyManifests(facts.Manifests, sources); err != nil {
		return PublicationPayload{}, err
	}
	b := &builder{rootKey: "repomap:" + facts.Root.Dir, symbols: map[string]*symbol{}, deps: map[string]*symbol{}, resources: map[string]*symbol{}, advisors: map[string]int64{}}
	if err := b.collect(facts); err != nil {
		return PublicationPayload{}, err
	}
	documents, err := b.documents(facts.Manifests, sources)
	if err != nil {
		return PublicationPayload{}, err
	}
	return PublicationPayload{
		RootKey: b.rootKey, Name: filepath.Base(facts.Root.Dir), Revision: gitRevision,
		Location:      ExternalLocation{URI: facts.Root.Dir, RepositoryURI: facts.Root.Remote},
		Kinds:         declaredKinds(),
		Relationships: declaredRelationships(),
		Symbols:       b.publishedSymbols(),
		Documents:     documents,
	}, nil
}

func (b *builder) collect(facts *deps.FactSet) error {
	for _, update := range facts.SecurityUpdates {
		b.advisors[update.DependencyID]++
	}
	steps := []func() error{
		func() error { return b.addDependencies(facts.Dependencies) },
		func() error { return b.addSecurity(facts.SecurityUpdates) },
		func() error { return b.addResources(facts.Resources) },
		func() error { return b.addReferences(facts.References) },
		func() error { return b.addEdges(facts.Edges) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// revision follows uir's git revision convention: git-{commit}, or git-{commit}-dirty-{time} for a
// dirty tree, where the time is formatted as 20060102T150405.000000000Z.
func revision(root deps.FactRoot) (string, error) {
	switch {
	case root.Dir == "":
		return "", errors.New("facts root dir is required")
	case root.Commit == "" && root.Dirty:
		return "", errors.New("a dirty worktree needs a commit to build a revision")
	case root.Commit == "":
		return "", nil
	case root.Dirty && root.DirtyTime == "":
		return "", errors.New("a dirty worktree needs dirty_time")
	case root.Dirty:
		return "git-" + root.Commit + "-dirty-" + root.DirtyTime, nil
	}
	return "git-" + root.Commit, nil
}

func (b *builder) add(s *symbol) error {
	s.id = SymbolID(s.identity)
	if existing, found := b.symbols[s.id]; found {
		return fmt.Errorf("%s %q (%s) is published twice; first at %v", s.identity.Kind, s.identity.Name, s.identity.Discriminator, existing.loc)
	}
	b.symbols[s.id] = s
	return nil
}

func (b *builder) identity(kind, name, packagePath, discriminator string) Identity {
	return Identity{ModuleKey: b.rootKey, PackagePath: packagePath, Kind: kind, Name: name, Discriminator: discriminator}
}

func (b *builder) relate(r relation) { b.relations = append(b.relations, r) }

// publishedSymbols lists declared symbols and referenced-only ones, ordered by canonical key.
func (b *builder) publishedSymbols() []PublishedSymbol {
	var published []PublishedSymbol
	for _, s := range b.symbols {
		if s.loc != nil || s.referenced {
			published = append(published, PublishedSymbol{Identity: s.identity, Visibility: "exported"})
		}
	}
	sort.Slice(published, func(i, j int) bool { return published[i].sortKey() < published[j].sortKey() })
	return published
}

func (s PublishedSymbol) sortKey() string {
	return strings.Join([]string{s.PackagePath, s.Kind, s.Name, s.Discriminator}, "\x00")
}

func packageOf(file string) string { return path.Dir(file) }
