// Package changeclass sorts one change (a symbol, a rule, a file) into a
// review category and severity with ordered CEL rules. The built-in rules are
// ordinary rules too, so a project overrides any of them by prepending its own.
package changeclass

import (
	"fmt"
	"slices"

	"github.com/flanksource/repomap"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
)

// Category is what kind of change a reviewer is looking at.
type Category string

const (
	BreakingAPI    Category = "breaking-api"
	APIAddition    Category = "api-addition"
	Behaviour      Category = "behaviour"
	DataSchema     Category = "data-schema"
	Config         Category = "config"
	RuleLogic      Category = "rule-logic"
	RuleConfig     Category = "rule-config"
	RefactorMove   Category = "refactor-move"
	Rename         Category = "rename"
	CosmeticFormat Category = "cosmetic-format"
	Dependency     Category = "dependency"
	Tests          Category = "tests"
	Docs           Category = "docs"
	CI             Category = "ci"
	Generated      Category = "generated"
)

// Categories lists every category in review order: what a reviewer must read
// first comes first.
var Categories = []Category{
	BreakingAPI, DataSchema, RuleLogic, Behaviour, APIAddition, RuleConfig, Config,
	Dependency, RefactorMove, Rename, Tests, CI, Docs, CosmeticFormat, Generated,
}

// Valid reports whether c is one of Categories.
func (c Category) Valid() bool { return slices.Contains(Categories, c) }

// Input is one change as the rules see it, under the CEL variable `change`.
type Input struct {
	// Source is "code" or "oipa".
	Source string `json:"source"`
	Path   string `json:"path"`
	Symbol string `json:"symbol,omitempty"`
	// Kind is the symbol or entity kind: func, method, type, or an OIPA entity kind (businessRule, transaction, segment, script).
	Kind string `json:"kind,omitempty"`
	// Class is the diff class: added, removed, signature, structure, body,
	// format, moved, renamed, import.
	Class string `json:"class"`
	// Public is an exported symbol outside an internal package.
	Public         bool     `json:"public,omitempty"`
	Scopes         []string `json:"scopes,omitempty"`
	WhitespaceOnly bool     `json:"whitespace_only,omitempty"`
	// BodyChanged is a rule whose logic (math, SQL, XSLT) changed, not only its fields.
	BodyChanged    bool     `json:"body_changed,omitempty"`
	EffectsAdded   []string `json:"effects_added,omitempty"`
	EffectsRemoved []string `json:"effects_removed,omitempty"`
}

func (in Input) activation() map[string]any {
	return map[string]any{"change": map[string]any{
		"source": in.Source, "path": in.Path, "symbol": in.Symbol, "kind": in.Kind, "class": in.Class,
		"public": in.Public, "scopes": nonNil(in.Scopes), "whitespace_only": in.WhitespaceOnly,
		"body_changed": in.BodyChanged, "effects_added": nonNil(in.EffectsAdded), "effects_removed": nonNil(in.EffectsRemoved),
	}}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// Rule assigns Category and Severity to the changes When matches.
type Rule struct {
	ID       string           `json:"id" yaml:"id"`
	When     string           `json:"when" yaml:"when"`
	Category Category         `json:"category" yaml:"category"`
	Severity repomap.Severity `json:"severity" yaml:"severity"`
}

// Rules are evaluated in order; the first match gives the category.
type Rules []Rule

// Result is how one change was classified. Rule is the ID of the rule that
// chose the category; Tags are the other categories that also matched, and
// Severity is the highest severity of every matching rule.
type Result struct {
	Category Category         `json:"category"`
	Severity repomap.Severity `json:"severity"`
	Rule     string           `json:"rule"`
	Tags     []Category       `json:"tags,omitempty"`
}

// Classifier holds compiled rules.
type Classifier struct {
	rules    Rules
	programs []cel.Program
}

// New compiles project rules ahead of the defaults, so they win.
func New(project Rules) (*Classifier, error) {
	env, err := cel.NewEnv(cel.Variable("change", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		return nil, fmt.Errorf("create change classification CEL environment: %w", err)
	}
	rules := append(slices.Clone(project), DefaultRules...)
	c := &Classifier{rules: rules}
	for _, rule := range rules {
		if err := rule.validate(); err != nil {
			return nil, err
		}
		ast, issues := env.Compile(rule.When)
		if issues != nil && issues.Err() != nil {
			return nil, fmt.Errorf("change rule %s: compile %q: %w", rule.ID, rule.When, issues.Err())
		}
		program, err := env.Program(ast)
		if err != nil {
			return nil, fmt.Errorf("change rule %s: %w", rule.ID, err)
		}
		c.programs = append(c.programs, program)
	}
	return c, nil
}

func (r Rule) validate() error {
	switch {
	case r.ID == "":
		return fmt.Errorf("change rule %q has no id", r.When)
	case r.When == "":
		return fmt.Errorf("change rule %s has no when expression", r.ID)
	case !r.Category.Valid():
		return fmt.Errorf("change rule %s: unknown category %q (want one of %v)", r.ID, r.Category, Categories)
	case r.Severity.Value() == 0:
		return fmt.Errorf("change rule %s: unknown severity %q", r.ID, r.Severity)
	}
	return nil
}

// Classify evaluates every rule against in. A change no rule matches returns
// the zero Result: the caller reports it as unclassified. A rule that fails to
// evaluate is an error, never a silent miss.
func (c *Classifier) Classify(in Input) (Result, error) {
	var result Result
	activation := in.activation()
	for i, program := range c.programs {
		value, _, err := program.Eval(activation)
		if err != nil {
			return Result{}, fmt.Errorf("change rule %s on %s %s: %w", c.rules[i].ID, in.Path, in.Symbol, err)
		}
		if value != types.True {
			continue
		}
		rule := c.rules[i]
		if result.Category == "" {
			result = Result{Category: rule.Category, Severity: rule.Severity, Rule: rule.ID}
			continue
		}
		result.Severity = repomap.MaxSeverity(result.Severity, rule.Severity)
		if rule.Category != result.Category && !slices.Contains(result.Tags, rule.Category) {
			result.Tags = append(result.Tags, rule.Category)
		}
	}
	return result, nil
}
