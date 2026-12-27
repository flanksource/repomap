package uir

import (
	"encoding/json"

	"github.com/flanksource/repomap/deps"
	"github.com/flanksource/repomap/flux"
)

const (
	KindPackage   = "dep.package"
	KindImage     = "dep.image"
	KindChart     = "dep.chart"
	KindAction    = "dep.action"
	KindResource  = "k8s.resource"
	KindContainer = "k8s.container"
	KindAdvisory  = "security.advisory"

	RelRequires   = "dep.requires"
	RelProvides   = "dep.provides"
	RelAffects    = "security.affects"
	RelContains   = "k8s.contains"
	RelUsesImage  = "k8s.uses_image"
	RelRoutesTo   = flux.RefRoutesTo
	RelSelects    = flux.RefSelects
	RelUsesConfig = flux.RefUsesConfig
	RelDependsOn  = flux.RefDependsOn
	RelUsesSource = flux.RefUsesSource
	MetricAdvisor = "open_advisories"

	categoryMember = "member"
	categoryType   = "type"
)

const (
	str      = `{"type":"string"}`
	boolean  = `{"type":"boolean"}`
	chainsSc = `{"type":"array","items":{"type":"array","items":{"type":"string"}}}`
)

func objectSchema(properties string) json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` + properties + `},"additionalProperties":false}`)
}

func referenceSchema() json.RawMessage {
	return objectSchema(`"cluster":` + str + `,"to":` + str)
}

func declaredKinds() []KindDeclaration {
	locator := `"manager":` + str + `,"version":` + str + `,"scope":` + str + `,"project":` + str
	return []KindDeclaration{
		{Name: KindPackage, Category: categoryMember, Schema: objectSchema(locator + `,"direct":` + boolean + `,"dev":` + boolean),
			Metrics: map[string]MetricSpec{MetricAdvisor: {Description: "Open security advisories affecting this dependency"}}},
		{Name: KindImage, Category: categoryMember, Schema: objectSchema(locator)},
		{Name: KindChart, Category: categoryMember, Schema: objectSchema(locator)},
		{Name: KindAction, Category: categoryMember, Schema: objectSchema(locator)},
		{Name: KindResource, Category: categoryType, Schema: objectSchema(`"api_version":` + str + `,"kind":` + str + `,"namespace":` + str + `,"name":` + str)},
		{Name: KindContainer, Category: categoryMember},
		{Name: KindAdvisory, Category: categoryMember, Schema: objectSchema(
			`"ghsa":` + str + `,"cve":` + str + `,"severity":` + str + `,"summary":` + str + `,"url":` + str +
				`,"vulnerable_range":` + str + `,"current_version":` + str + `,"target_version":` + str +
				`,"indirect":` + boolean + `,"import_chains":` + chainsSc)},
	}
}

func declaredRelationships() []RelationshipKind {
	return []RelationshipKind{
		{Name: RelRequires, Type: "import"},
		{Name: RelAffects, Type: "reference"},
		{Name: RelContains, Type: "includes"},
		{Name: RelUsesImage, Type: "reference"},
		{Name: RelProvides, Type: "reference"},
		{Name: RelRoutesTo, Type: "reference", Schema: referenceSchema()},
		{Name: RelSelects, Type: "reference", Schema: referenceSchema()},
		{Name: RelUsesConfig, Type: "reference", Schema: referenceSchema()},
		{Name: RelDependsOn, Type: "reference", Schema: referenceSchema()},
		{Name: RelUsesSource, Type: "reference", Schema: referenceSchema()},
	}
}

// dependencyKind maps a manager to its symbol kind; every package manager shares dep.package.
func dependencyKind(manager deps.Manager) string {
	switch manager {
	case deps.ManagerImage:
		return KindImage
	case deps.ManagerHelm:
		return KindChart
	case deps.ManagerActions:
		return KindAction
	default:
		return KindPackage
	}
}
