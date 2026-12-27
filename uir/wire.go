// Package uir maps repomap dependency facts onto the UIR producer publication
// format and serves it over a stdio JSON-RPC endpoint.
//
// The types here mirror the subset of github.com/flanksource/uir's publication
// JSON that repomap emits (indexer.Publication, storage.DocumentContent). They
// are redeclared rather than imported to avoid a module cycle and uir's
// storage stack; drift is caught by uir's producer contract test.
package uir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

// DocumentFormatVersion is uir's storage.DocumentFormatVersion this mapping targets.
// Format 10 or newer is required for symbol measures.
const DocumentFormatVersion = 11

const (
	symbolIdentityDomain  = "uir-symbol"
	symbolIdentityVersion = 2
	nodeTypeFunction      = "function"
)

// PublicationPayload is uir's indexer.Publication. It is not named Publication because that is the
// mapping function.
type PublicationPayload struct {
	RootKey       string              `json:"root_key"`
	Name          string              `json:"name"`
	Location      ExternalLocation    `json:"location"`
	Revision      string              `json:"revision"`
	Kinds         []KindDeclaration   `json:"kinds"`
	Relationships []RelationshipKind  `json:"relationships,omitempty"`
	Symbols       []PublishedSymbol   `json:"symbols"`
	Documents     []PublishedDocument `json:"documents"`
}

type ExternalLocation struct {
	URI           string `json:"uri"`
	RepositoryURI string `json:"repository_uri,omitempty"`
}

type MetricSpec struct {
	Description string `json:"description"`
}

type KindDeclaration struct {
	Schema   json.RawMessage       `json:"schema,omitempty"`
	Metrics  map[string]MetricSpec `json:"metrics,omitempty"`
	Name     string                `json:"name"`
	Category string                `json:"category"`
}

type RelationshipKind struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

type PublishedSymbol struct {
	Identity
	Visibility string `json:"visibility"`
}

type PublishedDocument struct {
	PathKey     string          `json:"path_key"`
	PackagePath string          `json:"package_path"`
	ContentHash string          `json:"content_hash"`
	Source      string          `json:"source"`
	Content     DocumentContent `json:"content"`
}

type DocumentContent struct {
	Relationships []DocumentRelationship `json:"relationships,omitempty"`
	Version       int                    `json:"version"`
	PackagePath   string                 `json:"package_path"`
	Symbols       []DocumentSymbol       `json:"symbols"`
	Occurrences   []struct{}             `json:"occurrences"`
	Diagnostics   []struct{}             `json:"diagnostics"`
}

// Range is [start_line, start_utf16_column, end_line, end_utf16_column], one-based, end exclusive.
type Range [4]int

// ByteSpan is [start, end) in zero-based byte offsets.
type ByteSpan [2]int

type DocumentSymbol struct {
	Measures    map[string]int64 `json:"measures,omitempty"`
	Props       map[string]any   `json:"props,omitempty"`
	ID          *string          `json:"id"`
	Key         string           `json:"key"`
	Kind        string           `json:"kind"`
	Visibility  string           `json:"visibility"`
	Shape       string           `json:"shape"`
	PublicShape string           `json:"public_shape,omitempty"`
	PublicHash  string           `json:"public_hash,omitempty"`
	PrivateHash string           `json:"private_hash,omitempty"`
	ContentHash string           `json:"content_hash"`
	Name        Range            `json:"name"`
	NameBytes   ByteSpan         `json:"name_bytes"`
	Extent      Range            `json:"extent"`
	ExtentBytes ByteSpan         `json:"extent_bytes"`
	Identifier  Identifier       `json:"identifier"`
	Ordinal     int              `json:"ordinal"`
}

type DocumentRelationship struct {
	Source     string               `json:"source"`
	Targets    []string             `json:"targets"`
	Reference  string               `json:"reference,omitempty"`
	Kind       string               `json:"kind"`
	Props      map[string]any       `json:"props,omitempty"`
	Resolution string               `json:"resolution"`
	Evidence   RelationshipEvidence `json:"evidence"`
}

type RelationshipEvidence struct {
	Range Range    `json:"range"`
	Bytes ByteSpan `json:"bytes"`
	Text  string   `json:"text"`
}

// Identifier mirrors uir.Identifier (without the optional id/field members).
type Identifier struct {
	Module    string `json:"module,omitempty"`
	Package   string `json:"package,omitempty"`
	Type      string `json:"type,omitempty"`
	Method    string `json:"method,omitempty"`
	Signature string `json:"signature,omitempty"`
	NodeType  string `json:"node_type,omitempty"`
}

// IdentityKey is uir.Identifier.IdentityKey: the lossless persistence key a document symbol's key must equal.
func (id Identifier) IdentityKey() string {
	components := [7]string{id.NodeType, id.Module, id.Package, id.Type, id.Method, "", id.Signature}
	var key strings.Builder
	key.WriteString("v1:[")
	for index, component := range components {
		if index > 0 {
			key.WriteByte(',')
		}
		key.WriteString(strconv.Quote(component))
	}
	key.WriteByte(']')
	return key.String()
}

// Identity mirrors uir's indexer.Identity.
type Identity struct {
	ModuleKey      string   `json:"module_key"`
	PackagePath    string   `json:"package_path"`
	Kind           string   `json:"kind"`
	OwnerID        string   `json:"owner_id,omitempty"`
	Name           string   `json:"name"`
	ParameterTypes []string `json:"parameter_types,omitempty"`
	ResultTypes    []string `json:"result_types,omitempty"`
	Discriminator  string   `json:"discriminator,omitempty"`
}

// CanonicalKey is indexer.Identity.CanonicalKey: every field as <byte length>:<bytes>,.
func (identity Identity) CanonicalKey() string {
	var key strings.Builder
	field := func(value string) {
		key.WriteString(strconv.Itoa(len(value)))
		key.WriteByte(':')
		key.WriteString(value)
		key.WriteByte(',')
	}
	field(symbolIdentityDomain)
	field(strconv.Itoa(symbolIdentityVersion))
	field(identity.ModuleKey)
	field(identity.PackagePath)
	field(identity.Kind)
	field(identity.OwnerID)
	field(identity.Name)
	for _, list := range [][]string{identity.ParameterTypes, identity.ResultTypes} {
		field(strconv.Itoa(len(list)))
		for _, value := range list {
			field(value)
		}
	}
	field(identity.Discriminator)
	return key.String()
}

// SymbolID is indexer.SymbolID: the hex SHA-256 of the canonical key.
func SymbolID(identity Identity) string { return hashHex([]byte(identity.CanonicalKey())) }

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
